package ui

import (
	"context"
	"testing"

	"github.com/progrium/darwinkit/macos/appkit"
	"github.com/progrium/darwinkit/macos/foundation"
	"github.com/progrium/darwinkit/objc"
)

func TestReturnCannotActivateAllow(t *testing.T) {
	objc.WithAutoreleasePool(func() {
		for _, tc := range []struct {
			key  string
			code int
			want bool
		}{{"\r", 36, false}, {"\x03", 76, false}, {"\x1b", 53, false}, {" ", 49, true}} {
			for _, kind := range []appkit.EventType{appkit.EventTypeKeyDown, appkit.EventTypeKeyUp} {
				event := appkit.Event_KeyEventWithTypeLocationModifierFlagsTimestampWindowNumberContextCharactersCharactersIgnoringModifiersIsARepeatKeyCode(
					kind, foundation.Point{}, 0, 0, 0, nil, tc.key, tc.key, false, tc.code)
				if event.IsNil() {
					t.Errorf("no native event for key %d", tc.code)
					continue
				}
				if got := permitsButtonActivation(event); got != tc.want {
					t.Errorf("key %q, event %d: activation = %t, want %t", tc.key, kind, got, tc.want)
				}
			}
		}
	})
}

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
