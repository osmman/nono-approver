package ui

import (
	"context"
	"strings"

	"github.com/progrium/darwinkit/dispatch"
	"github.com/progrium/darwinkit/helper/action"
	"github.com/progrium/darwinkit/macos/appkit"
	"github.com/progrium/darwinkit/macos/foundation"
	"github.com/progrium/darwinkit/objc"
)

var ui = &presenter{ready: make(chan struct{}), stopped: make(chan struct{})}
var reviewSlot = make(chan struct{}, 1) // Shared by nono webhook and Git signing requests.

type presenter struct {
	ready, stopped chan struct{}
	// The current request and its window are owned by the AppKit thread.
	current *review
	window  appkit.Window
}

// Run runs the app once. The caller must lock the initial OS thread in main's init.
func Run() {
	objc.WithAutoreleasePool(func() {
		defer ui.shutdown()
		app := appkit.Application_SharedApplication()
		app.SetActivationPolicy(appkit.ApplicationActivationPolicyAccessory)
		quit := func(objc.Object) {
			ui.shutdown()
			app.Stop(nil)
			// Wake AppKit if Stop was called during menu tracking.
			event := appkit.Event_OtherEventWithTypeLocationModifierFlagsTimestampWindowNumberContextSubtypeData1Data2(
				appkit.EventTypeApplicationDefined, foundation.Point{}, 0, 0, 0, nil, 0, 0, 0)
			app.PostEventAtStart(event, false)
		}

		bar := appkit.StatusBar_SystemStatusBar()
		item := bar.StatusItemWithLength(appkit.VariableStatusItemLength)
		item.Button().SetTitle("nono")
		statusMenu := appkit.NewMenu()
		statusMenu.AddItem(appkit.NewMenuItemWithAction("Quit nono-approver", "", quit))
		item.SetMenu(statusMenu)
		defer bar.RemoveStatusItem(item)

		menu, appMenu, editMenu := appkit.NewMenu(), appkit.NewMenu(), appkit.NewMenu()
		appMenu.SetTitle("nono-approver")
		appMenu.AddItem(appkit.NewMenuItemWithAction("Quit nono-approver", "q", quit))
		editMenu.SetTitle("Edit")
		editMenu.AddItemWithTitleActionKeyEquivalent("Copy", objc.Sel("copy:"), "c")
		editMenu.AddItemWithTitleActionKeyEquivalent("Select All", objc.Sel("selectAll:"), "a")
		menu.AddItem(appkit.NewSubMenuItem(appMenu))
		menu.AddItem(appkit.NewSubMenuItem(editMenu))
		app.SetMainMenu(menu)

		close(ui.ready)
		app.Run()
	})
}

// Review prompts for a single live request. It must be called off the AppKit thread.
func Review(ctx context.Context, title, details string) bool {
	select {
	case reviewSlot <- struct{}{}:
		defer func() { <-reviewSlot }()
	case <-ctx.Done():
		return false
	case <-ui.stopped:
		return false
	}
	select {
	case <-ui.ready:
	case <-ctx.Done():
		return false
	case <-ui.stopped:
		return false
	}
	r := &review{ctx: ctx, title: title, details: details, result: make(chan bool, 1)}
	if !r.approved(true, ui.stopped) {
		return false
	}
	queue := dispatch.MainQueue()
	queue.DispatchAsync(func() {
		objc.WithAutoreleasePool(func() { ui.show(r) })
	})
	allow := r.wait(ui.stopped)
	if !r.live() && !closed(ui.stopped) {
		queue.DispatchAsync(func() {
			objc.WithAutoreleasePool(func() { ui.finish(r, false) })
		})
	}
	return allow
}

func (p *presenter) show(r *review) {
	if !r.approved(true, p.stopped) {
		return
	}
	if p.current != nil {
		if p.current.live() {
			r.result <- false
			return
		}
		p.finish(p.current, false)
	}

	const width, height = 640, 400
	const style = appkit.WindowStyleMaskTitled | appkit.WindowStyleMaskClosable | appkit.WindowStyleMaskResizable
	window := appkit.NewWindowWithSizeAndStyle(width, height, style)
	window.Retain()
	window.SetReleasedWhenClosed(false)
	window.SetRestorable(false)
	window.SetTitle(displayText(r.title))
	window.SetContentMinSize(foundation.Size{Width: 340, Height: 200})
	content := window.ContentView()

	scroll := appkit.NewScrollableTextView()
	scroll.SetTranslatesAutoresizingMaskIntoConstraints(true)
	scroll.SetFrame(rect(16, 58, width-32, height-74))
	scroll.SetAutoresizingMask(appkit.ViewWidthSizable | appkit.ViewHeightSizable)
	scroll.SetHasVerticalScroller(true)
	text := scroll.ContentTextView()
	text.SetEditable(false)
	text.SetSelectable(true)
	text.SetRichText(false)
	text.SetAllowsUndo(false)
	text.SetAutomaticLinkDetectionEnabled(false)
	text.SetAutomaticDataDetectionEnabled(false)
	text.SetFont(appkit.Font_MonospacedSystemFontOfSizeWeight(13, appkit.FontWeightRegular))
	text.SetString(displayText(r.details))
	content.AddSubview(scroll)

	deny := appkit.NewButtonWithTitle("Deny")
	deny.SetFrame(rect(width-222, 15, 90, 30))
	deny.SetAutoresizingMask(appkit.ViewMinXMargin)
	deny.SetKeyEquivalent("\x1b") // Escape uses the same native action as clicking Deny.
	deny.SetKeyEquivalentModifierMask(0)
	action.Set(deny, func(objc.Object) { p.finish(r, false) })
	content.AddSubview(deny)

	allow := appkit.NewButtonWithTitle("Allow once")
	allow.SetFrame(rect(width-124, 15, 108, 30))
	allow.SetAutoresizingMask(appkit.ViewMinXMargin)
	allow.SetKeyEquivalent("")
	action.Set(allow, func(objc.Object) {
		if permitsButtonActivation(appkit.Application_SharedApplication().CurrentEvent()) {
			p.finish(r, true)
		}
	})
	content.AddSubview(allow)
	window.SetDefaultButtonCell(nil)
	text.SetNextKeyView(deny)
	deny.SetNextKeyView(allow)
	allow.SetNextKeyView(text)
	window.SetInitialFirstResponder(text)

	delegate := &appkit.WindowDelegate{}
	delegate.SetWindowShouldClose(func(appkit.Window) bool {
		// Close bypasses this hook; the native close button always denies.
		p.finish(r, false)
		return false
	})
	window.SetDelegate(delegate)
	p.current, p.window = r, window
	if !r.approved(true, p.stopped) {
		p.finish(r, false)
		return
	}
	window.Center()
	window.MakeKeyAndOrderFront(nil)
	appkit.Application_SharedApplication().ActivateIgnoringOtherApps(true)
}

func (p *presenter) finish(r *review, allow bool) {
	if p.current != r {
		return
	}
	window := p.window
	p.current, p.window = nil, appkit.Window{}
	window.Close()
	window.Autorelease() // Keep the sender and its Go action alive until AppKit unwinds.
	r.result <- r.approved(allow, p.stopped)
}

func (p *presenter) shutdown() {
	if !closed(p.stopped) {
		close(p.stopped)
	}
	if p.current != nil {
		p.finish(p.current, false)
	}
}

func rect(x, y, width, height float64) foundation.Rect {
	return foundation.Rect{Origin: foundation.Point{X: x, Y: y}, Size: foundation.Size{Width: width, Height: height}}
}

// Only Space intentionally activates a focused Allow button from the keyboard.
func permitsButtonActivation(event appkit.Event) bool {
	if !event.IsNil() {
		switch event.Type() {
		case appkit.EventTypeKeyDown, appkit.EventTypeKeyUp:
			return event.CharactersIgnoringModifiers() == " "
		}
	}
	return true
}

func displayText(s string) string {
	// DarwinKit's NSString bridge uses C strings; don't truncate at an embedded NUL.
	return strings.ReplaceAll(s, "\x00", `\x00`)
}
