package basi

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ScenarioMode is the execution mode of a multi-actor scenario.
type ScenarioMode string

const (
	// ModeSequential executes the scenario as a single timeline in file order.
	// As selects which actor's page receives the next actions. Signal records
	// the value and Await fails immediately if the signal was not already sent.
	ModeSequential ScenarioMode = "sequential"
	// ModeConcurrent runs each actor's program in its own goroutine. Ordering
	// between actors is only what Signal/Await and Barrier enforce.
	ModeConcurrent ScenarioMode = "concurrent"
)

// DefaultScenarioTimeout is the default timeout (in seconds) for Await and
// Barrier when the frontmatter Timeout field is not set.
const DefaultScenarioTimeout = 30

// TaggedAction is one action of a scenario timeline, bound to the actor that
// owns it. For single-actor files the Actor is the empty string.
type TaggedAction struct {
	Actor  string
	Action *Action
}

// Scenario is the compiled form of a parsed .basi file: frontmatter metadata
// plus a flat timeline of actor-tagged actions in file order.
type Scenario struct {
	// MultiActor reports whether the file declared Actors in its frontmatter
	// or contained at least one As action. Single-actor files keep their
	// current behaviour: one implicit actor, the whole file as one timeline.
	MultiActor bool
	// Actors holds the declared actor names in declaration order.
	Actors []string
	// Mode is the execution mode; defaults to ModeSequential.
	Mode ScenarioMode
	// Timeout is the default timeout for Await and Barrier.
	Timeout time.Duration
	// Timeline holds every action in file order, tagged with its actor.
	// As actions themselves are consumed at compile time and never appear.
	Timeline []TaggedAction
}

// Programs returns the per-actor action lists in actor declaration order,
// preserving file order within each actor. The key for single-actor scenarios
// is the empty string.
func (s *Scenario) Programs() map[string][]*Action {
	programs := make(map[string][]*Action, len(s.Actors))
	for _, actor := range s.Actors {
		programs[actor] = nil
	}
	if !s.MultiActor {
		programs[""] = nil
	}
	for _, ta := range s.Timeline {
		programs[ta.Actor] = append(programs[ta.Actor], ta.Action)
	}
	return programs
}

// actorOf reports the actor a tagged action belongs to.
func actorNameOf(action *Action) string {
	if action.Selector == nil {
		return ""
	}
	return action.Selector.Selector
}

// CompileScenario validates and compiles a parsed .basi file into a Scenario.
//
// A file is multi-actor if it declares Actors in its frontmatter or contains
// at least one As action. Files with neither compile to a single implicit
// actor whose timeline is the whole file.
//
// Validation (spec section 9):
//  1. Duplicate actor names in Actors.
//  2. As naming an undeclared actor.
//  3. Actions before the first As in a multi-actor file.
//  4. Await for a signal name that no actor ever Signals.
//  5. Barrier names not reached by every actor.
//  6. An unknown Mode value.
func CompileScenario(parsed *PlaywrightAction) (*Scenario, error) {
	if parsed == nil {
		return nil, fmt.Errorf("nil parsed document")
	}

	scenario := &Scenario{Mode: ModeSequential, Timeout: DefaultScenarioTimeout * time.Second}

	// Mode frontmatter.
	if modeStr := parsed.GetMetaFieldString("Mode"); modeStr != "" {
		switch ScenarioMode(modeStr) {
		case ModeSequential:
			scenario.Mode = ModeSequential
		case ModeConcurrent:
			scenario.Mode = ModeConcurrent
		default:
			return nil, fmt.Errorf("unknown Mode %q: valid values are %q and %q", modeStr, ModeSequential, ModeConcurrent)
		}
	}

	// Timeout frontmatter: integer seconds.
	if timeoutStr := parsed.GetMetaFieldString("Timeout"); timeoutStr != "" {
		seconds, err := strconv.Atoi(strings.TrimSpace(timeoutStr))
		if err != nil || seconds <= 0 {
			return nil, fmt.Errorf("invalid Timeout %q: must be a positive number of seconds", timeoutStr)
		}
		scenario.Timeout = time.Duration(seconds) * time.Second
	}

	// Actors frontmatter.
	actorsStr := parsed.GetMetaFieldString("Actors")
	hasActors := actorsStr != ""
	for _, action := range parsed.Actions {
		if action.Action == "As" {
			hasActors = true
			break
		}
	}
	if hasActors {
		seen := map[string]bool{}
		for _, name := range strings.Split(actorsStr, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if seen[name] {
				return nil, fmt.Errorf("duplicate actor name %q in Actors", name)
			}
			seen[name] = true
			scenario.Actors = append(scenario.Actors, name)
		}
		if len(scenario.Actors) == 0 {
			return nil, fmt.Errorf("Actors field declares no actor names")
		}
		scenario.MultiActor = true
	}

	if !scenario.MultiActor {
		// Single implicit actor: the whole file is its timeline.
		for _, action := range parsed.Actions {
			scenario.Timeline = append(scenario.Timeline, TaggedAction{Action: action})
		}
		return scenario, nil
	}

	// Multi-actor: split the timeline at each As.
	current := ""
	sawAs := false
	for _, action := range parsed.Actions {
		if action.Action == "As" {
			name := actorNameOf(action)
			if name == "" {
				return nil, fmt.Errorf("line %d: As requires an actor name", action.Pos.Line)
			}
			if !slices.Contains(scenario.Actors, name) {
				return nil, fmt.Errorf("line %d: As references undeclared actor %q", action.Pos.Line, name)
			}
			current = name
			sawAs = true
			continue
		}
		if !sawAs {
			return nil, fmt.Errorf("line %d: actions before the first As are not allowed in a multi-actor file", action.Pos.Line)
		}
		scenario.Timeline = append(scenario.Timeline, TaggedAction{Actor: current, Action: action})
	}

	if err := scenario.validateSignals(); err != nil {
		return nil, err
	}
	return scenario, nil
}

// validateSignals performs the static signal and barrier checks (spec rules 4
// and 5) over the compiled timeline.
func (s *Scenario) validateSignals() error {
	signalled := map[string]bool{}
	for _, ta := range s.Timeline {
		if ta.Action.Action == "Signal" {
			signalled[actorNameOf(ta.Action)] = true
		}
	}

	for _, ta := range s.Timeline {
		switch ta.Action.Action {
		case "Await":
			name := actorNameOf(ta.Action)
			if !signalled[name] {
				return fmt.Errorf("line %d: Await references signal %q which is never signalled", ta.Action.Pos.Line, name)
			}
		case "Barrier":
			name := actorNameOf(ta.Action)
			// Every declared actor must reach a Barrier with this name.
			reached := map[string]bool{}
			for _, other := range s.Timeline {
				if other.Action.Action == "Barrier" && actorNameOf(other.Action) == name {
					reached[other.Actor] = true
				}
			}
			for _, actor := range s.Actors {
				if !reached[actor] {
					return fmt.Errorf("line %d: Barrier %q is not reached by actor %q", ta.Action.Pos.Line, name, actor)
				}
			}
		}
	}
	return nil
}
