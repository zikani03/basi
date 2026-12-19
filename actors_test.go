package basi

import (
	"strings"
	"testing"
	"time"
)

func compile(t *testing.T, content string) *Scenario {
	t.Helper()
	parsed, err := Parse("test.basi", strings.NewReader(content))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	scenario, err := CompileScenario(parsed)
	if err != nil {
		t.Fatalf("compile failed: %v", err)
	}
	return scenario
}

func compileErr(t *testing.T, content, wantSubstr string) {
	t.Helper()
	parsed, err := Parse("test.basi", strings.NewReader(content))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	_, err = CompileScenario(parsed)
	if err == nil {
		t.Fatalf("expected compile error containing %q, got none", wantSubstr)
	}
	if !strings.Contains(err.Error(), wantSubstr) {
		t.Errorf("expected error containing %q, got: %v", wantSubstr, err)
	}
}

const multiActorDoc = `
Actors : "alice,bob"
Mode   : "sequential"
Timeout: "45"
---
As "alice"
Goto "/login"
Signal "ready"

As "bob"
Await "ready"
Goto "/home"
`

func TestCompileSingleActor(t *testing.T) {
	scenario := compile(t, "Goto \"https://example.com\"\nClick \"#x\"\n")
	if scenario.MultiActor {
		t.Error("expected single-actor scenario")
	}
	if len(scenario.Timeline) != 2 {
		t.Fatalf("expected 2 timeline actions, got %d", len(scenario.Timeline))
	}
	for _, ta := range scenario.Timeline {
		if ta.Actor != "" {
			t.Errorf("expected empty actor tag, got %q", ta.Actor)
		}
	}
	if scenario.Mode != ModeSequential {
		t.Errorf("expected default mode sequential, got %q", scenario.Mode)
	}
	if scenario.Timeout != 30*time.Second {
		t.Errorf("expected default timeout 30s, got %v", scenario.Timeout)
	}
}

func TestCompileMultiActor(t *testing.T) {
	scenario := compile(t, multiActorDoc)
	if !scenario.MultiActor {
		t.Fatal("expected multi-actor scenario")
	}
	if len(scenario.Actors) != 2 || scenario.Actors[0] != "alice" || scenario.Actors[1] != "bob" {
		t.Errorf("unexpected actors: %v", scenario.Actors)
	}
	if scenario.Mode != ModeSequential {
		t.Errorf("expected sequential mode, got %q", scenario.Mode)
	}
	if scenario.Timeout != 45*time.Second {
		t.Errorf("expected 45s timeout, got %v", scenario.Timeout)
	}
	// As actions are consumed; the timeline holds the rest in file order.
	if len(scenario.Timeline) != 4 {
		t.Fatalf("expected 4 timeline actions, got %d", len(scenario.Timeline))
	}
	want := []struct {
		actor, action string
	}{
		{"alice", "Goto"},
		{"alice", "Signal"},
		{"bob", "Await"},
		{"bob", "Goto"},
	}
	for i, w := range want {
		if scenario.Timeline[i].Actor != w.actor || scenario.Timeline[i].Action.Action != w.action {
			t.Errorf("timeline[%d] = (%q, %q), want (%q, %q)", i, scenario.Timeline[i].Actor, scenario.Timeline[i].Action.Action, w.actor, w.action)
		}
	}

	programs := scenario.Programs()
	if len(programs["alice"]) != 2 || len(programs["bob"]) != 2 {
		t.Errorf("unexpected program sizes: alice=%d bob=%d", len(programs["alice"]), len(programs["bob"]))
	}
}

func TestCompileActorsOnlyNoAs(t *testing.T) {
	// Actors declared but no As: actions before the first As are an error.
	compileErr(t, "Actors : \"alice\"\n---\nGoto \"/x\"\n", "before the first As")
}

func TestCompileDuplicateActors(t *testing.T) {
	compileErr(t, "Actors : \"alice,alice\"\n---\nAs \"alice\"\nGoto \"/x\"\n", "duplicate actor")
}

func TestCompileUndeclaredActor(t *testing.T) {
	compileErr(t, "Actors : \"alice\"\n---\nAs \"bob\"\nGoto \"/x\"\n", "undeclared actor")
}

func TestCompileAwaitUnknownSignal(t *testing.T) {
	compileErr(t, "Actors : \"alice,bob\"\n---\nAs \"alice\"\nSignal \"ready\"\n\nAs \"bob\"\nAwait \"nope\"\n", "never signalled")
}

func TestCompileBarrierNotReachedByEveryActor(t *testing.T) {
	// bob reaches Barrier "ready", alice does not.
	compileErr(t, "Actors : \"alice,bob\"\n---\nAs \"alice\"\nGoto \"/x\"\n\nAs \"bob\"\nBarrier \"ready\"\n", "not reached by actor")
}

func TestCompileBarrierReachedByEveryActor(t *testing.T) {
	compile(t, "Actors : \"alice,bob\"\n---\nAs \"alice\"\nBarrier \"ready\"\n\nAs \"bob\"\nBarrier \"ready\"\n")
}

func TestCompileUnknownMode(t *testing.T) {
	compileErr(t, "Actors : \"alice\"\nMode : \"parallel\"\n---\nAs \"alice\"\nGoto \"/x\"\n", "unknown Mode")
}

func TestCompileInvalidTimeout(t *testing.T) {
	compileErr(t, "Actors : \"alice\"\nTimeout : \"soon\"\n---\nAs \"alice\"\nGoto \"/x\"\n", "invalid Timeout")
}

func TestCompileRepeatedAsSegments(t *testing.T) {
	scenario := compile(t, "Actors : \"alice,bob\"\n---\nAs \"alice\"\nGoto \"/a\"\n\nAs \"bob\"\nGoto \"/b\"\n\nAs \"alice\"\nClick \"#c\"\n")
	if len(scenario.Timeline) != 3 {
		t.Fatalf("expected 3 timeline actions, got %d", len(scenario.Timeline))
	}
	programs := scenario.Programs()
	if len(programs["alice"]) != 2 {
		t.Errorf("expected alice program to concatenate both segments, got %d actions", len(programs["alice"]))
	}
}
