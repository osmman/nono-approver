package ui

import (
	"context"
	"testing"
	"time"
)

func TestReviewResultFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		allow, cancelled, quit bool
		want                   bool
	}{
		{name: "allow", allow: true, want: true},
		{name: "deny"},
		{name: "queued allow after cancellation", allow: true, cancelled: true},
		{name: "queued allow after quit", allow: true, quit: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			stopped := make(chan struct{})
			r := &review{ctx: ctx, result: make(chan bool, 1)}
			r.result <- tc.allow
			if tc.cancelled {
				cancel()
			}
			if tc.quit {
				close(stopped)
			}
			if got := r.wait(stopped); got != tc.want {
				t.Fatalf("allow = %v, want %v", got, tc.want)
			}
		})
	}
}

type pastDeadline struct{ context.Context }

func (pastDeadline) Deadline() (time.Time, bool) { return time.Unix(0, 0), true }

func TestReviewDeadlineBeforeTimerDelivery(t *testing.T) {
	r := &review{ctx: pastDeadline{context.Background()}}
	if r.approved(true, make(chan struct{})) {
		t.Fatal("approval granted after deadline before cancellation was delivered")
	}
}
