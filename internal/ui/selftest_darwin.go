//go:build uitest

package ui

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"time"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
	un "github.com/tmc/apple/usernotifications"
)

// Use the application's own event queue. The test needs no global event tap,
// Accessibility permission, notification authorization, or running nono session.
func (p *presenter) selfTest() {
	go func() {
		if err := p.testPackagedReview(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("PASS packaged AppKit review")
		dispatch.MainQueue().Async(p.quit)
	}()
}

func onMain[T any](fn func() T) T {
	var result T
	dispatch.MainQueue().Sync(func() { result = fn() })
	return result
}

func waitFor(check func() bool) bool {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if onMain(check) {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

func (p *presenter) keysDrained() bool {
	event := p.app.NextEventMatchingMaskUntilDateInModeDequeue(
		appkit.NSEventMaskKeyDown|appkit.NSEventMaskKeyUp,
		foundation.GetNSDateClass().DistantPast(), "kCFRunLoopDefaultMode", false)
	return event.GetID() == 0
}

func (p *presenter) testPackagedReview() error {
	settings := make(chan notificationAlertStatus, 1)
	dispatch.MainQueue().Async(func() {
		p.notifications.readSettings(func(status notificationAlertStatus) { settings <- status })
	})
	select {
	case status := <-settings:
		if status == notificationAlertsUnknown {
			return fmt.Errorf("Notification Center did not return settings for the test bundle")
		}
		fmt.Println("PASS Notification Center settings:", status)
	case <-time.After(3 * time.Second):
		return fmt.Errorf("Notification Center settings timed out")
	}
	staleCtx, cancelStale := context.WithCancel(context.Background())
	defer cancelStale()
	activeCtx, cancelActive := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancelActive()
	stale := &review{ctx: staleCtx, prompt: samples[0], id: rand.Text(), result: make(chan approval.Decision, 1)}
	active := &review{ctx: activeCtx, prompt: samples[1], id: rand.Text(), result: make(chan approval.Decision, 1)}
	err := onMain(func() error {
		if id := foundation.GetBundleClass().MainBundle().BundleIdentifier(); id != "io.github.osmman.nono-approver.uitest" {
			return fmt.Errorf("unexpected application bundle %q", id)
		}
		if p.item.Button().GetID() == 0 {
			return fmt.Errorf("missing menu bar button")
		}
		// Use the windowless presenter state without requesting OS authorization.
		if !p.accept(stale) {
			return fmt.Errorf("presentation refused a live review")
		}
		cancelStale()
		p.finish(stale, approval.AllowForRun)
		if !hasDecision(stale.result, approval.Deny) {
			return fmt.Errorf("canceled request accepted a late decision")
		}
		if !p.accept(active) {
			return fmt.Errorf("presentation refused the next live review")
		}
		if err := p.notifications.injectResponseForTest(notificationDefaultActionIdentifier(), stale.id); err != nil {
			return err
		}
		return p.notifications.injectResponseForTest(un.UNNotificationDismissActionIdentifier, active.id)
	})
	if err != nil {
		return err
	}
	err = onMain(func() error {
		if p.current != active || p.window != nil || len(active.result) != 0 {
			return fmt.Errorf("an expired or dismissed notification affected the next review")
		}
		return p.notifications.injectResponseForTest(notificationDefaultActionIdentifier(), active.id)
	})
	if err != nil {
		return err
	}
	if !waitFor(func() bool { return p.window != nil && p.window.window.IsKeyWindow() }) {
		return onMain(func() error {
			if p.window == nil {
				return fmt.Errorf("live notification did not create a window (default action %q)", notificationDefaultActionIdentifier())
			}
			return fmt.Errorf("live review window is visible=%t key=%t, app active=%t",
				p.window.window.IsVisible(), p.window.window.IsKeyWindow(), p.app.IsActive())
		})
	}
	fmt.Println("PASS native notification response, dismiss, expiry, session isolation")
	if !onMain(func() bool {
		text := appkit.NSTextViewFromID(p.window.window.InitialFirstResponder().GetID())
		want, _ := reviewDetails(active.prompt)
		return p.window.allowForRun.ID == 0 && p.window.denyForRun.ID == 0 && text.IsSelectable() && !text.IsEditable() && text.AttributedString().String() == want
	}) {
		return fmt.Errorf("command review did not present the complete selectable request with only single approval")
	}
	if err := p.checkApprovalKeys(active); err != nil {
		return err
	}
	if !onMain(func() bool { return p.window.sendEscape() }) ||
		!waitFor(func() bool { return p.current == nil && hasDecision(active.result, approval.Deny) }) {
		return fmt.Errorf("Escape did not deny the active review")
	}
	fmt.Println("PASS Return and keypad Enter on Allow once, Escape denies")

	// Exercise the public entry point with the real AppKit presenter.
	onMain(func() bool {
		p.useAlerts = false
		p.updateMenu()
		return true
	})
	for _, action := range []struct {
		name   string
		sample int
		want   approval.Decision
		send   func(*reviewWindow) bool
	}{
		{"close", 2, approval.Deny, func(w *reviewWindow) bool {
			w.window.PerformClose(nil)
			return true
		}},
		{"Allow once", 3, approval.AllowOnce, func(w *reviewWindow) bool { return w.sendSpace(w.allow) }},
		{"Allow for This Run", 0, approval.AllowForRun, func(w *reviewWindow) bool { return w.sendSpace(w.allowForRun) }},
		{"Deny for This Run", 0, approval.DenyForRun, func(w *reviewWindow) bool { return w.sendSpace(w.denyForRun) }},
		{"Escape", 4, approval.Deny, func(w *reviewWindow) bool { return w.sendEscape() }},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		result := make(chan approval.Decision, 1)
		prompt := samples[action.sample]
		go func() { result <- Review(ctx, prompt) }()
		if !waitFor(func() bool { return p.window != nil && p.window.window.IsKeyWindow() }) ||
			!onMain(func() bool {
				if p.window == nil || p.window.window.Title() != string(prompt.Kind) {
					return false
				}
				text := appkit.NSTextViewFromID(p.window.window.InitialFirstResponder().GetID())
				want, _ := reviewDetails(prompt)
				return text.AttributedString().String() == want &&
					(p.window.allowForRun.ID != 0) == (prompt.Kind == approval.Network) &&
					(p.window.denyForRun.ID != 0) == (prompt.Kind == approval.Network) &&
					(p.window.openViewer.ID != 0) == (len(prompt.DiffViewer.Command) != 0)
			}) {
			cancel()
			return fmt.Errorf("could not exercise %s on a review window", action.name)
		}
		if prompt.Kind == approval.Network {
			if !onMain(func() bool {
				w := p.window
				if w == nil {
					return false
				}
				w.window.SetContentSize(w.window.ContentMinSize())
				w.window.ContentView().LayoutSubtreeIfNeeded()
				if w.allowForRun.Title() != "Allow for This Run" || w.denyForRun.Title() != "Deny for This Run" {
					return false
				}
				for _, button := range []appkit.NSButton{w.allowForRun, w.denyForRun} {
					frame := button.Frame()
					if frame.Size.Width+1 < button.IntrinsicContentSize().Width ||
						frame.Origin.X+frame.Size.Width >= w.allow.Frame().Origin.X {
						return false
					}
				}
				return true
			}) {
				cancel()
				return fmt.Errorf("network approval actions do not fit at minimum window size")
			}
			if err := p.checkApprovalKeys(onMain(func() *review { return p.current })); err != nil {
				cancel()
				return err
			}
		}
		if !onMain(func() bool { return p.window != nil && action.send(p.window) }) {
			cancel()
			return fmt.Errorf("could not activate %s on a review window", action.name)
		}
		select {
		case choice := <-result:
			if choice != action.want {
				cancel()
				return fmt.Errorf("%s returned decision %d, want %d", action.name, choice, action.want)
			}
		case <-ctx.Done():
			cancel()
			return fmt.Errorf("%s never returned a decision", action.name)
		}
		cancel()
		if !onMain(func() bool { return p.current == nil && p.window == nil }) {
			return fmt.Errorf("%s did not clear the review", action.name)
		}
	}
	fmt.Println("PASS close denies, deliberate Space allows or denies once or for this run, and run answers are network-only")

	// The external diff viewer button launches a tool but never decides the review.
	{
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		result := make(chan approval.Decision, 1)
		prompt := samples[2]
		go func() { result <- Review(ctx, prompt) }()
		if !waitFor(func() bool { return p.window != nil && p.window.window.IsKeyWindow() }) ||
			!onMain(func() bool {
				return p.window != nil && p.window.openViewer.ID != 0 && p.window.openViewer.Title() == "Open in Test"
			}) {
			return fmt.Errorf("commit review did not offer the configured diff viewer")
		}
		if !onMain(func() bool { return p.window.sendSpace(p.window.openViewer) }) {
			return fmt.Errorf("could not activate the diff viewer button")
		}
		if !waitFor(p.keysDrained) || !onMain(func() bool { return p.current != nil && len(p.current.result) == 0 }) {
			return fmt.Errorf("the diff viewer button resolved the review")
		}
		if !onMain(func() bool { return p.window.sendEscape() }) ||
			!waitFor(func() bool { return p.current == nil && hasDecision(result, approval.Deny) }) {
			return fmt.Errorf("Escape did not deny after opening the diff viewer")
		}
	}
	fmt.Println("PASS the diff viewer button launches without deciding; Escape still denies")
	return nil
}

func (p *presenter) checkApprovalKeys(active *review) error {
	for _, key := range []struct {
		name string
		send func(*reviewWindow, appkit.NSButton) bool
	}{{"Return", (*reviewWindow).sendReturn}, {"keypad Enter", (*reviewWindow).sendKeypadEnter}} {
		if !onMain(func() bool {
			if active == nil || p.current != active || p.window == nil {
				return false
			}
			button := p.window.allow
			if active.prompt.Kind == approval.Network {
				button = p.window.allowForRun
			}
			return key.send(p.window, button)
		}) || !waitFor(p.keysDrained) || !onMain(func() bool { return p.current == active && len(active.result) == 0 }) {
			return fmt.Errorf("%s resolved a review with an Allow button focused or could not be tested", key.name)
		}
	}
	return nil
}

func hasDecision(result <-chan approval.Decision, want approval.Decision) bool {
	select {
	case choice := <-result:
		return choice == want
	default:
		return false
	}
}
