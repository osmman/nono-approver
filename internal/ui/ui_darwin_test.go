package ui

import (
	"context"
	"testing"
	"time"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/objc"
)

func TestActivityBoundedAndExpired(t *testing.T) {
	p := &presenter{}
	r := &review{ctx: context.Background(), prompt: approval.Prompt{Kind: approval.Network, Summary: "private"}}
	for range 101 {
		p.record(r, approval.AllowForRun)
	}
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	r.ctx = expired
	p.record(r, approval.Deny)
	if len(p.history) != 100 || p.history[0].outcome != "Allowed for run" || p.history[99].outcome != "Timed out" {
		t.Fatal("unexpected activity history")
	}
}

func TestReturnCannotActivateAllow(t *testing.T) {
	objc.AutoreleasePool(func() {
		keyEvent := appkit.GetNSEventClass().KeyEventWithTypeLocationModifierFlagsTimestampWindowNumberContextCharactersCharactersIgnoringModifiersIsARepeatKeyCode
		for _, tc := range []struct {
			key  string
			code uint16
			want bool
		}{{"\r", 36, false}, {"\x03", 76, false}, {"\x1b", 53, false}, {" ", 49, true}} {
			for _, kind := range []appkit.NSEventType{appkit.NSEventTypeKeyDown, appkit.NSEventTypeKeyUp} {
				event := keyEvent(kind, corefoundation.CGPoint{}, 0, 0, 0, nil, tc.key, tc.key, false, tc.code)
				if event.ID == 0 {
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
	current := &review{ctx: context.Background(), result: make(chan approval.Decision, 1)}
	stale := &review{ctx: context.Background(), result: make(chan approval.Decision, 1)}
	window := &reviewWindow{}
	p := &presenter{current: current, window: window, stopped: make(chan struct{})}
	p.finish(stale, approval.AllowForRun)
	if p.current != current || p.window != window || len(current.result) != 0 || len(stale.result) != 0 {
		t.Fatal("stale callback resolved a review")
	}
}

func TestCancelledReviewDoesNotPresent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &presenter{stopped: make(chan struct{})}
	p.present(&review{ctx: ctx})
	if p.current != nil || p.window != nil {
		t.Fatal("cancelled review opened a window")
	}
}

func TestReviewDisplayTextPreservesBytes(t *testing.T) {
	const input = "first line\n\x00\xff\xfe so is café �\nlast line"
	const want = "first line\n\\x00\\xff\\xfe so is café �\nlast line"
	if got := reviewDisplayText(input); got != want {
		t.Fatalf("display text = %q, want %q", got, want)
	}
}
