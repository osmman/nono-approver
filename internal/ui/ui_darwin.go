package ui

import (
	"context"
	"crypto/rand"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
)

var ui = &presenter{ready: make(chan struct{}), stopped: make(chan struct{})}
var reviewSlot = make(chan struct{}, 1) // Shared by webhook and Git signing requests.

type presenter struct {
	ready, stopped chan struct{}
	// Everything below belongs to the AppKit thread.
	app            appkit.NSApplication
	name           string
	current        *review
	waiting        []*review
	history        []activity
	activityWindow appkit.NSWindow
	activityText   appkit.NSTextView
	aboutWindow    appkit.NSWindow
	window         *reviewWindow
	item           appkit.NSStatusItem
	reviewItem     appkit.NSMenuItem
	alertItem      appkit.NSMenuItem
	useAlerts      bool
	alertStatus    notificationAlertStatus
	notifications  *notificationPresenter
}

// Run runs the menu bar app on the initial OS thread.
func Run() { ui.run("Nono Approver", nil) }

func (p *presenter) run(name string, extraMenuItems func(appkit.NSMenu)) {
	objc.AutoreleasePool(func() {
		p.name = name
		p.app = appkit.GetNSApplicationClass().SharedApplication()
		p.app.SetActivationPolicy(appkit.NSApplicationActivationPolicyAccessory)
		p.useAlerts = foundation.GetUserDefaultsClass().StandardUserDefaults().BoolForKey(useNotificationsKey)
		p.notifications = newNotificationPresenter(p.reveal, func(status notificationAlertStatus) {
			p.alertStatus = status
			p.updateMenu()
			if p.useAlerts && status != notificationAlertsAvailable && p.current != nil && p.window == nil {
				p.reveal(p.current.id)
			}
		})
		delegate := appkit.NewNSApplicationDelegate(appkit.NSApplicationDelegateConfig{
			DidFinishLaunching: func(foundation.NSNotification) {
				p.installMenu(extraMenuItems)
				close(p.ready)
			},
			DidBecomeActive: func(foundation.NSNotification) {
				if p.useAlerts {
					p.notifications.refreshSettings()
				}
			},
			WillTerminate: func(foundation.NSNotification) { p.shutdown() },
		})
		p.app.SetDelegate(delegate)
		defer func() {
			p.shutdown()
			p.app.SetDelegate(nil)
			objc.Send[struct{}](delegate.GetID(), objc.Sel("release"))
			if p.item.ID != 0 {
				appkit.GetNSStatusBarClass().SystemStatusBar().RemoveStatusItem(p.item)
				p.item.Release()
			}
		}()
		p.app.Run()
	})
}

// Review prompts for one live request. Call it off the AppKit thread.
func Review(ctx context.Context, prompt approval.Prompt) approval.Decision {
	select {
	case reviewSlot <- struct{}{}:
	default:
		// A Git review may already hold the shared presentation slot.
		untrack := Track(ctx, prompt)
		acquired := false
		select {
		case reviewSlot <- struct{}{}:
			acquired = true
		case <-ctx.Done():
		case <-ui.stopped:
		}
		untrack()
		if !acquired {
			return approval.Deny
		}
	}
	defer func() { <-reviewSlot }()
	select {
	case <-ui.ready:
	case <-ctx.Done():
		return approval.Deny
	case <-ui.stopped:
		return approval.Deny
	}
	r := &review{ctx: ctx, prompt: prompt, id: rand.Text(), result: make(chan approval.Decision, 1)}
	queue := dispatch.MainQueue()
	queue.Async(func() { ui.present(r) })
	choice := r.wait(ui.stopped)
	if !r.live() && !closed(ui.stopped) {
		queue.Async(func() { ui.finish(r, approval.Deny) })
	}
	return choice
}

func (p *presenter) accept(r *review) bool {
	if !r.canDecide(p.stopped) {
		return false
	}
	if p.current != nil {
		if p.current.live() {
			r.result <- approval.Deny
			return false
		}
		p.finish(p.current, approval.Deny)
	}
	p.current = r
	p.updateMenu()
	return true
}

func (p *presenter) present(r *review) {
	if !p.accept(r) {
		return
	}
	if p.useAlerts {
		p.notifications.deliver(r.id)
	} else {
		p.reveal(r.id)
	}
}

func (p *presenter) reveal(id string) {
	r := p.current
	if r == nil || r.id != id {
		return
	}
	if !r.canDecide(p.stopped) {
		p.finish(r, approval.Deny)
		return
	}
	if p.window == nil {
		p.notifications.withdraw(r.id)
		p.window = newReviewWindow(p, r.prompt, func(choice approval.Decision) { p.finish(r, choice) })
		p.refreshQueue()
		p.tick(r)
	} else if p.window.preview != nil {
		p.window.display(r, nil)
	}
	p.window.show()
	appkit.GetNSRunningApplicationClass().CurrentApplication().ActivateWithOptions(appkit.NSApplicationActivateIgnoringOtherApps)
}

func (p *presenter) finish(r *review, choice approval.Decision) {
	if p.current != r {
		return
	}
	p.current = nil
	p.notifications.withdraw(r.id)
	if p.window != nil {
		p.window.close()
		p.window = nil
	}
	p.updateMenu()
	answer := r.decision(choice, p.stopped)
	p.record(r, answer)
	r.result <- answer
}

func (p *presenter) shutdown() {
	if closed(p.stopped) {
		return
	}
	close(p.stopped)
	if p.current != nil {
		p.finish(p.current, approval.Deny)
	}
	p.notifications.close()
}

func (p *presenter) quit() {
	p.shutdown()
	p.app.Stop(nil)
	// Wake AppKit even if Stop ran inside a tracking menu.
	event := appkit.GetNSEventClass().OtherEventWithTypeLocationModifierFlagsTimestampWindowNumberContextSubtypeData1Data2(
		appkit.NSEventTypeApplicationDefined, corefoundation.CGPoint{}, 0, 0, 0, nil, 0, 0, 0)
	p.app.PostEventAtStart(event, false)
}
