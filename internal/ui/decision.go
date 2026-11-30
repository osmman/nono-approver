package ui

import (
	"context"
	"time"

	approval "github.com/osmman/nono-approver/internal/review"
)

type review struct {
	ctx    context.Context
	prompt approval.Prompt
	id     string
	result chan bool
}

func (r *review) live() bool {
	deadline, hasDeadline := r.ctx.Deadline()
	return r.ctx.Err() == nil && (!hasDeadline || time.Now().Before(deadline))
}

func (r *review) approved(allow bool, stopped <-chan struct{}) bool {
	return allow && r.live() && !closed(stopped)
}

func (r *review) wait(stopped <-chan struct{}) bool {
	select {
	case allow := <-r.result:
		return r.approved(allow, stopped)
	case <-r.ctx.Done():
	case <-stopped:
	}
	return false
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
