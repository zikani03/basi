package playwright

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// SignalBus coordinates named messages between actors. It is defined behind an
// interface so a networked implementation (separate machines) can replace the
// in-process one without changing action code.
//
// Semantics (spec section 5.2):
//   - A signal name may be sent at most once per scenario; a second Send with
//     the same name is an error.
//   - Signals are retained: an Await after a Send returns the value immediately.
//   - Await blocks until the signal arrives, respecting ctx and timeout.
type SignalBus interface {
	// Send delivers a signal, optionally carrying a value. It fails if the
	// name has already been sent.
	Send(name, value string) error
	// Await blocks until the signal is received or timeout/ctx fires. It
	// returns the value carried by the signal (possibly empty).
	Await(ctx context.Context, name string, timeout time.Duration) (string, error)
	// Sent reports whether the signal has already been sent.
	Sent(name string) bool
	// Value returns the value carried by an already-sent signal.
	Value(name string) (string, bool)
}

// memBus is the in-process SignalBus implementation: a mutex-guarded value
// map plus one broadcast channel per signal, so late awaiters still receive
// retained values and concurrent waiters all wake on Send.
type memBus struct {
	mu      sync.Mutex
	values  map[string]string
	waiters map[string][]chan struct{}
}

// NewSignalBus creates an in-process signal bus.
func NewSignalBus() SignalBus {
	return &memBus{
		values:  map[string]string{},
		waiters: map[string][]chan struct{}{},
	}
}

func (b *memBus) Send(name, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.values[name]; ok {
		return fmt.Errorf("signal %q has already been sent", name)
	}
	b.values[name] = value
	for _, ch := range b.waiters[name] {
		close(ch)
	}
	delete(b.waiters, name)
	return nil
}

func (b *memBus) Await(ctx context.Context, name string, timeout time.Duration) (string, error) {
	b.mu.Lock()
	if value, ok := b.values[name]; ok {
		b.mu.Unlock()
		return value, nil
	}
	ch := make(chan struct{})
	b.waiters[name] = append(b.waiters[name], ch)
	b.mu.Unlock()

	var timer *time.Timer
	if timeout > 0 {
		timer = time.NewTimer(timeout)
		defer timer.Stop()
	}

	select {
	case <-ch:
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.values[name], nil
	case <-ctx.Done():
		b.mu.Lock()
		defer b.mu.Unlock()
		b.removeWaiter(name, ch)
		return "", ctx.Err()
	case <-timerC(timer):
		b.mu.Lock()
		defer b.mu.Unlock()
		b.removeWaiter(name, ch)
		return "", fmt.Errorf("timed out after %s waiting for signal %q", timeout, name)
	}
}

func (b *memBus) removeWaiter(name string, ch chan struct{}) {
	waiters := b.waiters[name]
	for i, w := range waiters {
		if w == ch {
			waiters = append(waiters[:i], waiters[i+1:]...)
			break
		}
	}
	if len(waiters) == 0 {
		delete(b.waiters, name)
	} else {
		b.waiters[name] = waiters
	}
}

func (b *memBus) Sent(name string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.values[name]
	return ok
}

func (b *memBus) Value(name string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	value, ok := b.values[name]
	return value, ok
}

// timerC normalises a possibly-nil timer to a channel that never fires.
func timerC(t *time.Timer) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C
}
