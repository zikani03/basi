package playwright

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestBusSendAndAwait(t *testing.T) {
	bus := NewSignalBus()
	if err := bus.Send("ready", "v1"); err != nil {
		t.Fatalf("send failed: %v", err)
	}
	value, err := bus.Await(context.Background(), "ready", time.Second)
	if err != nil {
		t.Fatalf("await failed: %v", err)
	}
	if value != "v1" {
		t.Errorf("expected value v1, got %q", value)
	}
	if !bus.Sent("ready") {
		t.Error("expected signal to be reported as sent")
	}
}

func TestBusDuplicateSend(t *testing.T) {
	bus := NewSignalBus()
	if err := bus.Send("x", ""); err != nil {
		t.Fatalf("first send failed: %v", err)
	}
	if err := bus.Send("x", "again"); err == nil {
		t.Error("expected duplicate send to fail")
	}
}

func TestBusRetainedSignalLateAwait(t *testing.T) {
	// A signal sent before anyone awaits is retained: a late Await returns it
	// immediately even with a zero timeout.
	bus := NewSignalBus()
	if err := bus.Send("late", "payload"); err != nil {
		t.Fatalf("send failed: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		value, err := bus.Await(context.Background(), "late", 0)
		if err != nil || value != "payload" {
			t.Errorf("late await failed: value=%q err=%v", value, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("late Await did not return immediately")
	}
}

func TestBusAwaitBlocksUntilSend(t *testing.T) {
	bus := NewSignalBus()
	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = bus.Send("later", "42")
	}()
	value, err := bus.Await(context.Background(), "later", 2*time.Second)
	if err != nil {
		t.Fatalf("await failed: %v", err)
	}
	if value != "42" {
		t.Errorf("expected 42, got %q", value)
	}
}

func TestBusAwaitTimeout(t *testing.T) {
	bus := NewSignalBus()
	start := time.Now()
	_, err := bus.Await(context.Background(), "never", 50*time.Millisecond)
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("timeout took too long: %v", elapsed)
	}
}

func TestBusAwaitContextCancellation(t *testing.T) {
	bus := NewSignalBus()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	_, err := bus.Await(ctx, "never", 5*time.Second)
	if err == nil {
		t.Fatal("expected context cancellation error")
	}
}

func TestBusConcurrentSendAwait(t *testing.T) {
	// Many concurrent awaiters all wake on a single Send (concurrent mode
	// groundwork).
	bus := NewSignalBus()
	const n = 8
	var wg sync.WaitGroup
	wg.Add(n)
	for range n {
		go func() {
			defer wg.Done()
			if _, err := bus.Await(context.Background(), "broadcast", time.Second); err != nil {
				t.Errorf("await failed: %v", err)
			}
		}()
	}
	// Give waiters a moment to register, then send.
	time.Sleep(50 * time.Millisecond)
	if err := bus.Send("broadcast", "go"); err != nil {
		t.Fatalf("send failed: %v", err)
	}
	waited := make(chan struct{})
	go func() { wg.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(2 * time.Second):
		t.Fatal("not all awaiters woke up")
	}
}
