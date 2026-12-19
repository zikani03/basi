package playwright

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	playwrightgo "github.com/mxschmitt/playwright-go"
	"github.com/zikani03/basi/core"
)

// newMultiActorTestServer serves the local testPage fixture on every path so
// scenarios can use relative navigation without hitting external sites.
func newMultiActorTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, testPage)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func launchChromium(t *testing.T) playwrightgo.Browser {
	t.Helper()
	pw, err := playwrightgo.Run()
	if err != nil {
		t.Fatalf("could not start playwright: %v", err)
	}
	browser, err := pw.Chromium.Launch(playwrightgo.BrowserTypeLaunchOptions{
		Headless: playwrightgo.Bool(true),
	})
	if err != nil {
		t.Fatalf("could not launch chromium: %v", err)
	}
	t.Cleanup(func() {
		_ = browser.Close()
		_ = pw.Stop()
	})
	return browser
}

func TestMultiActorSequentialSignalPassing(t *testing.T) {
	srv := newMultiActorTestServer(t)
	browser := launchChromium(t)

	executor := &Executor{
		URL:         srv.URL,
		Browser:     "chromium",
		Headless:    true,
		ActorNames:  []string{"alice", "bob"},
		Bus:         NewSignalBus(),
		SyncTimeout: 5 * time.Second,
		Emitter:     core.NoopEmitter{},
		Segments: []ActorSegment{
			{Actor: "alice", Actions: []ExecutorAction{
				{Action: "Capture", Selector: "#submit-button", Variable: "$label", Line: 2},
				{Action: "Signal", Selector: "greeting", Variable: "$label", Line: 3},
				{Action: "Barrier", Selector: "ready", Line: 4},
			}},
			{Actor: "bob", Actions: []ExecutorAction{
				{Action: "Barrier", Selector: "ready", Line: 6},
				{Action: "Await", Selector: "greeting", Line: 7},
				{Action: "Fill", Selector: "#firstName", Content: "$greeting", Line: 8},
				// Two-operand form: the first operand satisfies the grammar's
				// operand requirement; the locator comes from the previous
				// action's selector (#firstName), the second from Content.
				{Action: "ExpectValue", Selector: "#firstName", Content: "Submit", Line: 9},
			}},
		},
	}

	raw, err := executor.runMultiActor(context.Background(), browser)
	if err != nil {
		t.Fatalf("multi-actor run failed: %v", err)
	}
	result, ok := raw.(MultiActorResult)
	if !ok {
		t.Fatalf("expected MultiActorResult, got %T", raw)
	}
	if !result.Passed {
		t.Errorf("expected scenario to pass: %+v", result.Actors)
	}
	for _, a := range result.Actors {
		if a.Status != actorStatusPassed {
			t.Errorf("actor %s: expected passed, got %s (%s)", a.Name, a.Status, a.FailMessage)
		}
		if a.StepsDone != a.StepsTotal || a.StepsTotal == 0 {
			t.Errorf("actor %s: expected all steps done, got %d/%d", a.Name, a.StepsDone, a.StepsTotal)
		}
	}
}

func TestMultiActorFailureCancelsLaterActors(t *testing.T) {
	srv := newMultiActorTestServer(t)
	browser := launchChromium(t)

	executor := &Executor{
		URL:         srv.URL,
		Browser:     "chromium",
		Headless:    true,
		ActorNames:  []string{"alice", "bob", "carol"},
		Bus:         NewSignalBus(),
		SyncTimeout: 5 * time.Second,
		Emitter:     core.NoopEmitter{},
		Segments: []ActorSegment{
			{Actor: "alice", Actions: []ExecutorAction{
				{Action: "Signal", Selector: "s1", Line: 2},
			}},
			{Actor: "bob", Actions: []ExecutorAction{
				{Action: "Await", Selector: "s1", Line: 4},
				{Action: "Find", Selector: "definitely-not-here-xyz", Content: "definitely-not-here-xyz", Line: 5},
			}},
			{Actor: "carol", Actions: []ExecutorAction{
				{Action: "Signal", Selector: "s2", Line: 7},
			}},
		},
	}

	raw, err := executor.runMultiActor(context.Background(), browser)
	if err == nil {
		t.Fatal("expected the scenario to fail")
	}
	result, ok := raw.(MultiActorResult)
	if !ok {
		t.Fatalf("expected MultiActorResult, got %T", raw)
	}
	if result.Passed {
		t.Error("expected Passed=false")
	}

	byName := map[string]ActorResult{}
	for _, a := range result.Actors {
		byName[a.Name] = a
	}
	if a := byName["alice"]; a.Status != actorStatusPassed || a.StepsDone != 1 {
		t.Errorf("alice: expected passed 1/1, got %s %d/%d", a.Status, a.StepsDone, a.StepsTotal)
	}
	if a := byName["bob"]; a.Status != actorStatusFailed {
		t.Errorf("bob: expected failed, got %s", a.Status)
	} else {
		if a.StepsDone != 1 || a.StepsTotal != 2 {
			t.Errorf("bob: expected 1/2 steps, got %d/%d", a.StepsDone, a.StepsTotal)
		}
		if a.FailLine != 5 {
			t.Errorf("bob: expected failing line 5, got %d", a.FailLine)
		}
		if !strings.Contains(a.FailingAction, "Find") {
			t.Errorf("bob: expected failing action Find, got %q", a.FailingAction)
		}
	}
	if a := byName["carol"]; a.Status != actorStatusCancelled {
		t.Errorf("carol: expected cancelled, got %s", a.Status)
	}
}

func TestMultiActorAwaitUnsentSignalFails(t *testing.T) {
	srv := newMultiActorTestServer(t)
	browser := launchChromium(t)

	// Sequential mode: Await must fail immediately when the signal was never
	// sent (it never blocks).
	executor := &Executor{
		URL:         srv.URL,
		Browser:     "chromium",
		Headless:    true,
		ActorNames:  []string{"alice"},
		Bus:         NewSignalBus(),
		SyncTimeout: 2 * time.Second,
		Emitter:     core.NoopEmitter{},
		Segments: []ActorSegment{
			{Actor: "alice", Actions: []ExecutorAction{
				{Action: "Await", Selector: "never-sent", Line: 2},
			}},
		},
	}

	start := time.Now()
	_, err := executor.runMultiActor(context.Background(), browser)
	if err == nil {
		t.Fatal("expected Await of an unsent signal to fail")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("sequential Await blocked instead of failing fast: %v", elapsed)
	}
}

func TestMultiActorStrictUnsetVariable(t *testing.T) {
	srv := newMultiActorTestServer(t)
	browser := launchChromium(t)

	executor := &Executor{
		URL:         srv.URL,
		Browser:     "chromium",
		Headless:    true,
		ActorNames:  []string{"alice"},
		Bus:         NewSignalBus(),
		SyncTimeout: 2 * time.Second,
		Emitter:     core.NoopEmitter{},
		Segments: []ActorSegment{
			{Actor: "alice", Actions: []ExecutorAction{
				{Action: "Fill", Selector: "#lastName", Content: "$never-set", Line: 2},
			}},
		},
	}

	_, err := executor.runMultiActor(context.Background(), browser)
	if err == nil {
		t.Fatal("expected referencing an unset variable to fail")
	}
	if !strings.Contains(err.Error(), "not set") {
		t.Errorf("expected 'not set' error, got: %v", err)
	}
}
