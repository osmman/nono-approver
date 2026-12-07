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
	result chan approval.Decision
}

func (r *review) live() bool {
	deadline, hasDeadline := r.ctx.Deadline()
	return r.ctx.Err() == nil && (!hasDeadline || time.Now().Before(deadline))
}

func (r *review) canDecide(stopped <-chan struct{}) bool {
	return r.live() && !closed(stopped)
}

func (r *review) decision(choice approval.Decision, stopped <-chan struct{}) approval.Decision {
	if !r.canDecide(stopped) {
		return approval.Deny
	}
	if choice == approval.AllowOnce ||
		((choice == approval.AllowForRun || choice == approval.DenyForRun) && r.prompt.Kind == approval.Network) {
		return choice
	}
	return approval.Deny
}

func (r *review) wait(stopped <-chan struct{}) approval.Decision {
	select {
	case choice := <-r.result:
		return r.decision(choice, stopped)
	case <-r.ctx.Done():
	case <-stopped:
	}
	return approval.Deny
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
