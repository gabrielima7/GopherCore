package circuitbreaker

import (
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
)

func TestOnStateChangeReentrantNoDeadlock(t *testing.T) {
	defer goleak.VerifyNone(t)
	var cb *Breaker
	var observed State
	cb = New(Config{
		FailureThreshold:    1,
		SuccessThreshold:    1,
		Timeout:             50 * time.Millisecond,
		MaxHalfOpenRequests: 1,
		OnStateChange: func(_, _ State) {
			observed = cb.State()
		},
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = cb.Execute(func() error { return errTest })
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("OnStateChange deadlocked on reentrant State() call")
	}

	if observed != StateOpen {
		t.Fatalf("expected observed StateOpen inside callback, got %v", observed)
	}
}

func TestHalfOpenConcurrentFailureDoesNotUnderflow(t *testing.T) {
	defer goleak.VerifyNone(t)
	cb := New(Config{
		FailureThreshold:    1,
		SuccessThreshold:    2,
		Timeout:             20 * time.Millisecond,
		MaxHalfOpenRequests: 2,
	})

	_ = cb.Execute(func() error { return errTest })
	time.Sleep(30 * time.Millisecond)

	probe2Started := make(chan struct{})
	releaseProbe2 := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = cb.Execute(func() error {
			close(probe2Started)
			<-releaseProbe2
			return nil
		})
	}()

	<-probe2Started
	// Probe 1 fails while Probe 2 is still in-flight, tripping back to Open.
	_ = cb.Execute(func() error { return errTest })
	close(releaseProbe2)
	wg.Wait()

	cb.mu.Lock()
	reqs := cb.halfOpenRequests
	cb.mu.Unlock()
	if reqs != 0 {
		t.Fatalf("expected halfOpenRequests to remain 0, got %d", reqs)
	}
}

func TestInFlightFailureInOpenDoesNotExtendTimeout(t *testing.T) {
	defer goleak.VerifyNone(t)
	cb := New(Config{
		FailureThreshold:    1,
		SuccessThreshold:    1,
		Timeout:             100 * time.Millisecond,
		MaxHalfOpenRequests: 1,
	})

	started := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = cb.Execute(func() error {
			close(started)
			<-release
			return errTest
		})
	}()

	<-started
	// Trip the circuit while the slow request is still in-flight.
	_ = cb.Execute(func() error { return errTest })
	cb.mu.Lock()
	trippedAt := cb.lastFailureTime
	cb.mu.Unlock()

	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	cb.mu.Lock()
	afterLateFailure := cb.lastFailureTime
	cb.mu.Unlock()
	if !afterLateFailure.Equal(trippedAt) {
		t.Fatalf("late in-flight failure extended lastFailureTime from %v to %v", trippedAt, afterLateFailure)
	}
}

func TestTransitionToSameStateReturnsNilCallback(t *testing.T) {
	defer goleak.VerifyNone(t)
	cb := New(Config{
		FailureThreshold:    1,
		SuccessThreshold:    1,
		Timeout:             50 * time.Millisecond,
		MaxHalfOpenRequests: 1,
		OnStateChange: func(_, _ State) {
			t.Fatal("OnStateChange should not be invoked for same-state transition")
		},
	})

	cb.mu.Lock()
	notify := cb.transitionTo(StateClosed)
	cb.mu.Unlock()
	if notify != nil {
		notify()
	}
}
