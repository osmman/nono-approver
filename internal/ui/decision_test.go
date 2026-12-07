package ui

import (
	"context"
	"testing"
	"time"

	approval "github.com/osmman/nono-approver/internal/review"
)

func TestReviewResultFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name            string
		kind            approval.Kind
		choice, want    approval.Decision
		cancelled, quit bool
	}{
		{name: "allow once", kind: approval.Command, choice: approval.AllowOnce, want: approval.AllowOnce},
		{name: "allow for run", kind: approval.Network, choice: approval.AllowForRun, want: approval.AllowForRun},
		{name: "deny for run", kind: approval.Network, choice: approval.DenyForRun, want: approval.DenyForRun},
		{name: "no command grant for run", kind: approval.Command, choice: approval.AllowForRun},
		{name: "no commit grant for run", kind: approval.Commit, choice: approval.AllowForRun},
		{name: "no push grant for run", kind: approval.Push, choice: approval.AllowForRun},
		{name: "no command denial for run", kind: approval.Command, choice: approval.DenyForRun},
		{name: "no commit denial for run", kind: approval.Commit, choice: approval.DenyForRun},
		{name: "no push denial for run", kind: approval.Push, choice: approval.DenyForRun},
		{name: "unknown kind", choice: approval.AllowForRun},
		{name: "unknown choice", kind: approval.Network, choice: approval.Decision(255)},
		{name: "deny"},
		{name: "queued allow after cancellation", kind: approval.Network, choice: approval.AllowForRun, cancelled: true},
		{name: "queued allow after quit", kind: approval.Network, choice: approval.AllowForRun, quit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stopped := make(chan struct{})
			r := &review{ctx: ctx, prompt: approval.Prompt{Kind: tc.kind}, result: make(chan approval.Decision, 1)}
			r.result <- tc.choice
			if tc.cancelled {
				cancel()
			}
			if tc.quit {
				close(stopped)
			}
			if got := r.wait(stopped); got != tc.want {
				t.Fatalf("decision = %v, want %v", got, tc.want)
			}
		})
	}
}

type pastDeadline struct{ context.Context }

func (pastDeadline) Deadline() (time.Time, bool) { return time.Unix(0, 0), true }

func TestReviewDeadlineBeforeTimerDelivery(t *testing.T) {
	r := &review{ctx: pastDeadline{context.Background()}, prompt: approval.Prompt{Kind: approval.Network}}
	if r.decision(approval.AllowForRun, make(chan struct{})) != approval.Deny {
		t.Fatal("approval granted after deadline before cancellation was delivered")
	}
}
