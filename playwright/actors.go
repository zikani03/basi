package playwright

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	playwrightgo "github.com/mxschmitt/playwright-go"
	"github.com/zikani03/basi/core"
)

// ActorSegment is a contiguous run of actions belonging to one actor in the
// scenario timeline. The timeline is split into segments wherever the actor
// changes, so each segment executes against a single page.
type ActorSegment struct {
	Actor   string
	Actions []ExecutorAction
}

// ActorResult is the per-actor outcome of a multi-actor run.
type ActorResult struct {
	Name          string `json:"name"`
	Status        string `json:"status"` // passed, failed, cancelled
	StepsDone     int    `json:"steps_done"`
	StepsTotal    int    `json:"steps_total"`
	FailingAction string `json:"failing_action,omitempty"`
	FailLine      int    `json:"fail_line,omitempty"`
	FailMessage   string `json:"fail_message,omitempty"`
	Screenshot    string `json:"screenshot,omitempty"`
}

// MultiActorResult is the result of a multi-actor scenario run.
type MultiActorResult struct {
	Actors []ActorResult `json:"actors"`
	Passed bool          `json:"passed"`
}

const (
	actorStatusPassed    = "passed"
	actorStatusFailed    = "failed"
	actorStatusCancelled = "cancelled"
)

// actorRuntime is the mutable per-actor execution state.
type actorRuntime struct {
	name        string
	context     playwrightgo.BrowserContext
	page        playwrightgo.Page
	execCtx     *ExecutionContext
	lastLocator playwrightgo.Locator
	stepsDone   int
}

// runMultiActor executes a multi-actor scenario in sequential mode: one
// browser context and page per actor, then a single walk over the timeline
// segments in file order. On failure the scenario stops, the failing actor's
// page is screenshotted (when OutputDir is set), and all contexts are closed.
func (e *Executor) runMultiActor(ctx context.Context, browser playwrightgo.Browser) (interface{}, error) {
	emitter := e.Emitter
	if emitter == nil {
		emitter = core.NoopEmitter{}
	}
	runNumber := e.RunNumber
	if runNumber < 1 {
		runNumber = 1
	}

	// One context and page per declared actor. Isolation comes from separate
	// browser contexts, not separate processes.
	runtimes := make(map[string]*actorRuntime, len(e.ActorNames))
	for _, name := range e.ActorNames {
		browserCtx, err := browser.NewContext()
		if err != nil {
			return nil, fmt.Errorf("could not create context for actor %q: %w", name, err)
		}
		page, err := browserCtx.NewPage()
		if err != nil {
			return nil, fmt.Errorf("could not create page for actor %q: %w", name, err)
		}
		execCtx := NewExecutionContext()
		execCtx.Bus = e.Bus
		execCtx.StrictVars = true
		execCtx.SyncTimeout = e.SyncTimeout
		rt := &actorRuntime{name: name, context: browserCtx, page: page, execCtx: execCtx}
		runtimes[name] = rt

		if e.URL != "" {
			if _, err := page.Goto(e.URL); err != nil {
				return nil, fmt.Errorf("actor %q could not goto %q: %w", name, e.URL, err)
			}
			if currentURL := page.URL(); currentURL != "" {
				if u, err := url.Parse(currentURL); err == nil {
					execCtx.CurrentOrigin = u.Scheme + "://" + u.Host
				}
			}
		}
	}

	// Step totals per actor, for reporting.
	totals := map[string]int{}
	for _, segment := range e.Segments {
		totals[segment.Actor] += len(segment.Actions)
	}

	// A failure cancels the shared context so any future blocking waits stop
	// immediately rather than timing out.
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	failedActor := ""
	var failAction string
	var failLine int
	var failMessage string
	screenshots := map[string]string{}

	for _, segment := range e.Segments {
		rt, ok := runtimes[segment.Actor]
		if !ok {
			cancel()
			return nil, fmt.Errorf("segment references undeclared actor %q", segment.Actor)
		}
		if err := runCtx.Err(); err != nil {
			cancel()
			break
		}
		done, err := e.runActorSegment(runCtx, rt, segment.Actions, emitter, runNumber)
		rt.stepsDone += done
		if err != nil {
			failedActor = rt.name
			failMessage = err.Error()
			if len(segment.Actions) > done {
				failAction = fmt.Sprintf("%s %q", segment.Actions[done].Action, segment.Actions[done].Selector)
				failLine = segment.Actions[done].Line
			}
			screenshots[rt.name] = e.failureScreenshot(rt)
			cancel()
			break
		}
	}

	// Close all actor contexts on every exit path.
	for _, name := range e.ActorNames {
		if rt := runtimes[name]; rt != nil {
			if err := rt.context.Close(); err == nil {
				continue
			} else if failedActor == "" {
				failMessage = fmt.Sprintf("could not close context for actor %q: %v", name, err)
			}
		}
	}

	results := make([]ActorResult, 0, len(e.ActorNames))
	passed := true
	for _, name := range e.ActorNames {
		rt := runtimes[name]
		result := ActorResult{
			Name:       name,
			StepsDone:  rt.stepsDone,
			StepsTotal: totals[name],
			Screenshot: screenshots[name],
		}
		switch {
		case name == failedActor:
			result.Status = actorStatusFailed
			result.FailingAction = failAction
			result.FailLine = failLine
			result.FailMessage = failMessage
		case rt.stepsDone == totals[name]:
			// The actor finished its whole program before the failure (or the
			// scenario succeeded outright).
			result.Status = actorStatusPassed
		default:
			// The timeline stopped before this actor finished.
			result.Status = actorStatusCancelled
		}
		if result.Status != actorStatusPassed {
			passed = false
		}
		results = append(results, result)
	}

	if failedActor != "" {
		return MultiActorResult{Actors: results, Passed: passed}, fmt.Errorf("actor %q failed: %s", failedActor, failMessage)
	}
	return MultiActorResult{Actors: results, Passed: passed}, nil
}

// runActorSegment executes one contiguous segment of actions against the
// actor's page, emitting progress events tagged with the actor name. It
// returns the number of actions completed successfully and the first error.
func (e *Executor) runActorSegment(ctx context.Context, rt *actorRuntime, actions []ExecutorAction, emitter core.Emitter, runNumber int) (int, error) {
	assertions := playwrightgo.NewPlaywrightAssertions()
	for i, action := range actions {
		start := time.Now()
		emitter.Emit(core.ProgressEvent{
			Step:      i + 1,
			Run:       runNumber,
			Actor:     rt.name,
			Action:    action.Action,
			Selector:  action.Selector,
			Status:    core.StepRunning,
			Timestamp: start.Format(time.RFC3339),
		})

		err := dispatchSingleAction(ctx, rt.page, i, &action, actions, &rt.lastLocator, rt.execCtx, assertions)
		elapsed := time.Since(start)

		if err != nil {
			emitter.Emit(core.ProgressEvent{
				Step:       i + 1,
				Run:        runNumber,
				Actor:      rt.name,
				Action:     action.Action,
				Selector:   action.Selector,
				Status:     core.StepFail,
				Message:    err.Error(),
				Timestamp:  time.Now().Format(time.RFC3339),
				DurationMs: elapsed.Milliseconds(),
			})
			return i, err
		}
		emitter.Emit(core.ProgressEvent{
			Step:       i + 1,
			Run:        runNumber,
			Actor:      rt.name,
			Action:     action.Action,
			Selector:   action.Selector,
			Status:     core.StepOK,
			Timestamp:  time.Now().Format(time.RFC3339),
			DurationMs: elapsed.Milliseconds(),
		})
	}
	return len(actions), nil
}

// isMultiActorAction reports whether the action is one of the multi-actor
// coordination actions handled outside the normal dispatch path.
func isMultiActorAction(actionName string) bool {
	switch actionName {
	case "Signal", "Await", "Capture", "Barrier":
		return true
	}
	return false
}

// performMultiActorAction executes a multi-actor coordination action. These
// actions use the Selector slot for names or configuration rather than CSS
// selectors in most cases, which is why they are dispatched before selector
// interpolation.
func performMultiActorAction(ctx context.Context, page playwrightgo.Page, action *ExecutorAction, execCtx *ExecutionContext) error {
	if execCtx == nil || execCtx.Bus == nil {
		return fmt.Errorf("action %s requires a multi-actor scenario", action.Action)
	}

	switch action.Action {
	case "Signal":
		name := action.Selector
		if name == "" {
			return fmt.Errorf("Signal requires a signal name")
		}
		value := ""
		if action.Variable != "" {
			varName := strings.TrimPrefix(action.Variable, "$")
			if execCtx.Variables == nil || execCtx.Variables.Get(varName) == nil {
				return fmt.Errorf("signal %q references unset variable %s", name, action.Variable)
			}
			value = fmt.Sprintf("%v", execCtx.Variables.Get(varName))
		}
		return execCtx.Bus.Send(name, value)

	case "Await":
		name := action.Selector
		if name == "" {
			return fmt.Errorf("Await requires a signal name")
		}
		timeout := execCtx.SyncTimeout
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		if action.Number > 0 {
			timeout = time.Duration(action.Number) * time.Second
		}
		var value string
		if execCtx.BlockingAwait {
			var err error
			value, err = execCtx.Bus.Await(ctx, name, timeout)
			if err != nil {
				return fmt.Errorf("await %q: %w", name, err)
			}
		} else {
			// Sequential mode: the timeline already enforces ordering, so a
			// signal that has not been sent yet is an immediate failure
			// rather than a block (Await never blocks in sequential mode).
			if !execCtx.Bus.Sent(name) {
				return fmt.Errorf("await %q: signal has not been sent yet", name)
			}
			value, _ = execCtx.Bus.Value(name)
		}
		// Bind the received value to $<name> in the awaiting actor's scope.
		if execCtx.Variables != nil {
			execCtx.Variables.Set(name, value)
		}
		return nil

	case "Capture":
		selector := action.Selector
		if selector == "" {
			return fmt.Errorf("Capture requires a selector")
		}
		if action.Variable == "" {
			return fmt.Errorf("Capture requires a target variable")
		}
		resolved, err := execCtx.Resolve(selector)
		if err != nil {
			return err
		}
		locator := page.Locator(resolved)
		var value string
		if action.Content != "" {
			value, err = locator.GetAttribute(action.Content)
		} else {
			value, err = locator.TextContent()
		}
		if err != nil {
			return fmt.Errorf("capture %q: %w", selector, err)
		}
		if execCtx.Variables != nil {
			execCtx.Variables.Set(strings.TrimPrefix(action.Variable, "$"), value)
		}
		return nil

	case "Barrier":
		// Sequential mode: the single timeline already enforces ordering and
		// static validation guarantees every actor reaches every barrier, so
		// this is a no-op at runtime. Concurrent mode will rendezvous here.
		return nil
	}
	return fmt.Errorf("unknown multi-actor action %q", action.Action)
}

// failureScreenshot captures the actor's page into OutputDir, best effort. It
// returns the path on success and an empty string otherwise.
func (e *Executor) failureScreenshot(rt *actorRuntime) string {
	if e.OutputDir == "" || rt.page == nil {
		return ""
	}
	if err := os.MkdirAll(e.OutputDir, 0o755); err != nil {
		return ""
	}
	path := filepath.Join(e.OutputDir, fmt.Sprintf("%s-failure.png", rt.name))
	data, err := rt.page.Screenshot()
	if err != nil {
		return ""
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return ""
	}
	return path
}
