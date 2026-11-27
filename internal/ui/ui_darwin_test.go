package ui

import (
	"context"
	"testing"
)

func TestStaleCallbackCannotResolveCurrentReview(t *testing.T) {
	current := &review{ctx: context.Background(), result: make(chan bool, 1)}
	stale := &review{ctx: context.Background(), result: make(chan bool, 1)}
	p := &presenter{current: current, stopped: make(chan struct{})}
	p.finish(stale, true)
	if p.current != current || len(current.result) != 0 || len(stale.result) != 0 {
		t.Fatal("stale callback resolved a review")
	}
}

func TestCancelledReviewDoesNotPresent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &presenter{stopped: make(chan struct{})}
	p.show(&review{ctx: ctx})
	if p.current != nil || !p.window.IsNil() {
		t.Fatal("cancelled review opened a window")
	}
}
