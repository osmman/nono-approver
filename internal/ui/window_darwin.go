package ui

import (
	"strings"
	"unicode/utf8"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
)

// The window, its delegate, and its decision callback belong to the AppKit thread.
type reviewWindow struct {
	window           appkit.NSWindow
	delegate         appkit.NSWindowDelegateObject
	allow            appkit.NSButton
	deny             appkit.NSButton
	scope            appkit.NSSegmentedControl
	scopeHint        appkit.NSTextField
	back             appkit.NSButton
	details          appkit.NSButton
	expanded         bool
	summary          appkit.NSTextField
	kind             appkit.NSTextField
	timer            appkit.NSTextField
	banner           requestBanner
	disclosureHeight appkit.INSLayoutConstraint
	text             appkit.NSTextView
	icon             appkit.NSImageView
	sidebar          sidebar
	preview          *review
	openViewer       appkit.NSButton
	result           func(approval.Decision)
}

func newReviewWindow(p *presenter, prompt approval.Prompt, result func(approval.Decision)) *reviewWindow {
	const style = appkit.NSWindowStyleMaskTitled | appkit.NSWindowStyleMaskClosable | appkit.NSWindowStyleMaskResizable
	size := corefoundation.CGSize{Width: 640 + sidebarWidth, Height: 518}
	if prompt.Kind == approval.Push || prompt.Kind == approval.Commit {
		size = corefoundation.CGSize{Width: 740 + sidebarWidth, Height: 560}
	}
	window := appkit.NewNSWindowWithContentRectStyleMaskBackingDefer(
		corefoundation.CGRect{Size: size}, style, appkit.NSBackingStoreBuffered, false,
	)
	window.SetReleasedWhenClosed(false)
	window.SetRestorable(false)
	window.SetTitle(string(prompt.Kind))
	window.SetContentMinSize(corefoundation.CGSize{Width: 560 + sidebarWidth, Height: 442})
	content := appkit.NewNSViewWithFrame(rect(sidebarWidth, 0, size.Width-sidebarWidth, size.Height))
	defer content.Release()
	content.SetAutoresizingMask(appkit.NSViewWidthSizable | appkit.NSViewHeightSizable)
	window.ContentView().AddSubview(content)

	colors := appkit.GetNSColorClass()
	background := roundedBackground(content, content.Bounds(), 0, colors.TextBackgroundColor())
	background.SetAutoresizingMask(appkit.NSViewWidthSizable | appkit.NSViewHeightSizable)
	kind := appkit.NewNSTextFieldLabelWithString(string(prompt.Kind))
	kind.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(13, appkit.NSFontWeights.Medium))
	timer := appkit.NewNSTextFieldLabelWithString("")
	timer.SetTextColor(colors.SecondaryLabelColor())
	timer.SetFont(appkit.GetNSFontClass().MonospacedDigitSystemFontOfSizeWeight(12, appkit.NSFontWeights.Regular))
	icon := appkit.NewNSImageViewWithImage(reviewIcon(prompt.Kind))
	icon.SetSymbolConfiguration(appkit.NewNSImageSymbolConfigurationWithPointSizeWeight(16, appkit.NSFontWeights.Medium))
	icon.SetContentTintColor(colors.SystemIndigoColor())
	icon.SetAccessibilityElement(false)
	summary := reviewDisplayText(prompt.Summary)
	label := appkit.NewNSTextFieldWrappingLabelWithString(summary)
	label.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(22, appkit.NSFontWeights.Semibold))
	label.SetTextColor(colors.LabelColor())
	label.SetMaximumNumberOfLines(2)
	label.SetLineBreakMode(appkit.NSLineBreakByTruncatingTail)
	label.SetToolTip(summary)

	scroll := appkit.GetNSTextViewClass().ScrollableTextView()
	scroll.SetBorderType(appkit.NSNoBorder)
	scroll.SetHasVerticalScroller(true)
	scroll.SetAutohidesScrollers(true)
	scroll.SetBackgroundColor(colors.TextBackgroundColor())
	text := appkit.NSTextViewFromID(scroll.DocumentView().GetID())
	text.SetEditable(false)
	text.SetSelectable(true)
	text.SetAutomaticLinkDetectionEnabled(false)
	text.SetAutomaticDataDetectionEnabled(false)
	text.SetTextContainerInset(corefoundation.CGSize{Width: reviewInset - 5, Height: 2})
	text.SetAccessibilityLabel("Review details")
	text.SetBackgroundColor(colors.TextBackgroundColor())
	w := &reviewWindow{window: window, result: result, summary: label, text: text, icon: icon, kind: kind, timer: timer}
	details := appkit.NewNSButtonWithTitleTargetAction("Request details", nil, 0)
	w.details = details
	details.SetBordered(false)
	details.SetContentTintColor(colors.SystemIndigoColor())
	details.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(13, appkit.NSFontWeights.Medium))
	details.SetSymbolConfiguration(appkit.NewNSImageSymbolConfigurationWithPointSizeWeight(11, appkit.NSFontWeights.Semibold))
	details.SetActionHandler(func() {
		if p.window != w {
			return
		}
		w.expanded = !w.expanded
		if w.preview != nil {
			w.render(w.preview.prompt)
		} else {
			w.render(prompt)
		}
	})
	w.installSidebar(p, size.Height)
	deny := appkit.NewNSButtonWithTitleTargetAction("Deny", nil, 0)
	w.deny = deny
	deny.SetKeyEquivalent("\x1b")
	deny.SetKeyEquivalentModifierMask(0)
	deny.SetActionHandler(func() {
		if w.preview != nil {
			return
		}
		current := p.app.CurrentEvent()
		// Escape must never deny future connections.
		if w.forRun() && permitsButtonActivation(appkit.NSEventFromID(current.GetID())) {
			w.finish(approval.DenyForRun)
		} else {
			w.finish(approval.Deny)
		}
	})
	back := appkit.NewNSButtonWithTitleTargetAction("Back to review", nil, 0)
	w.back = back
	back.SetKeyEquivalent("\x1b")
	back.SetKeyEquivalentModifierMask(0)
	back.SetActionHandler(func() {
		if w.preview != nil {
			w.display(p.current, nil)
		}
	})
	back.SetHidden(true)

	allow := w.newAllowButton()
	allow.SetBezelColor(colors.SystemIndigoColor())
	w.allow = allow

	headerRule, footerRule := appkit.NewNSBox(), appkit.NewNSBox()
	defer headerRule.Release()
	defer footerRule.Release()
	headerRule.SetBoxType(appkit.NSBoxSeparator)
	footerRule.SetBoxType(appkit.NSBoxSeparator)
	for _, view := range []appkit.INSView{icon, kind, timer, label, headerRule, scroll, footerRule, deny, allow, back, details} {
		view.SetTranslatesAutoresizingMaskIntoConstraints(false)
		content.AddSubview(view)
	}
	w.banner = newRequestBanner(content, label)
	w.disclosureHeight = scroll.BottomAnchor().ConstraintEqualToAnchor(footerRule.TopAnchor())
	for _, constraint := range []appkit.INSLayoutConstraint{
		icon.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), reviewInset),
		icon.CenterYAnchor().ConstraintEqualToAnchor(kind.CenterYAnchor()),
		icon.WidthAnchor().ConstraintEqualToConstant(18),
		icon.HeightAnchor().ConstraintEqualToConstant(18),
		kind.LeadingAnchor().ConstraintEqualToAnchorConstant(icon.TrailingAnchor(), 8),
		kind.CenterYAnchor().ConstraintEqualToAnchorConstant(content.TopAnchor(), 24),
		timer.CenterYAnchor().ConstraintEqualToAnchor(kind.CenterYAnchor()),
		timer.TrailingAnchor().ConstraintEqualToAnchorConstant(content.TrailingAnchor(), -reviewInset),
		label.TopAnchor().ConstraintEqualToAnchorConstant(headerRule.BottomAnchor(), 21),
		label.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), reviewInset),
		label.TrailingAnchor().ConstraintEqualToAnchorConstant(content.TrailingAnchor(), -reviewInset),
		details.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), reviewInset),
		details.CenterYAnchor().ConstraintEqualToAnchorConstant(footerRule.TopAnchor(), -23),
		headerRule.TopAnchor().ConstraintEqualToAnchorConstant(content.TopAnchor(), 48),
		headerRule.LeadingAnchor().ConstraintEqualToAnchor(content.LeadingAnchor()),
		headerRule.TrailingAnchor().ConstraintEqualToAnchor(content.TrailingAnchor()),
		headerRule.HeightAnchor().ConstraintEqualToConstant(1),
		scroll.TopAnchor().ConstraintEqualToAnchorConstant(w.banner.view.BottomAnchor(), 16),
		scroll.LeadingAnchor().ConstraintEqualToAnchor(content.LeadingAnchor()),
		scroll.TrailingAnchor().ConstraintEqualToAnchor(content.TrailingAnchor()),
		w.disclosureHeight,
		footerRule.LeadingAnchor().ConstraintEqualToAnchor(content.LeadingAnchor()),
		footerRule.TrailingAnchor().ConstraintEqualToAnchor(content.TrailingAnchor()),
		footerRule.HeightAnchor().ConstraintEqualToConstant(1),
		footerRule.BottomAnchor().ConstraintEqualToAnchorConstant(allow.TopAnchor(), -17),
		allow.TrailingAnchor().ConstraintEqualToAnchorConstant(content.TrailingAnchor(), -reviewInset),
		allow.BottomAnchor().ConstraintEqualToAnchorConstant(content.BottomAnchor(), -17),
		allow.WidthAnchor().ConstraintGreaterThanOrEqualToConstant(105),
		deny.WidthAnchor().ConstraintGreaterThanOrEqualToConstant(80),
		deny.TrailingAnchor().ConstraintEqualToAnchorConstant(allow.LeadingAnchor(), -8),
		deny.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()),
		back.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), reviewInset),
		back.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()),
	} {
		constraint.SetActive(true)
	}

	w.render(prompt)
	text.SetNextKeyView(deny)
	deny.SetNextKeyView(allow)
	allow.SetNextKeyView(text)
	if prompt.Kind == approval.Network {
		scope := appkit.NewNSSegmentedControlWithLabelsTrackingModeTargetAction([]string{"Once", "This run"}, appkit.NSSegmentSwitchTrackingSelectOne, nil, 0)
		scope.SetAccessibilityLabel("Decision duration")
		scope.SetSelectedSegment(0)
		w.scope = scope
		scope.SetActionHandler(w.updateScope)
		hint := appkit.NewNSTextFieldLabelWithString("One connection")
		w.scopeHint = hint
		hint.SetFont(appkit.GetNSFontClass().SystemFontOfSize(12))
		hint.SetTextColor(colors.SecondaryLabelColor())
		for _, view := range []appkit.INSView{scope, hint} {
			view.SetTranslatesAutoresizingMaskIntoConstraints(false)
			content.AddSubview(view)
		}
		scope.SetSelectedSegmentBezelColor(colors.SystemIndigoColor())
		scope.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), reviewInset).SetActive(true)
		scope.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()).SetActive(true)
		hint.LeadingAnchor().ConstraintEqualToAnchorConstant(scope.TrailingAnchor(), 8).SetActive(true)
		hint.TrailingAnchor().ConstraintLessThanOrEqualToAnchorConstant(deny.LeadingAnchor(), -8).SetActive(true)
		hint.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()).SetActive(true)
		text.SetNextKeyView(scope)
		scope.SetNextKeyView(deny)
	}
	if prompt.Kind == approval.Commit && len(prompt.DiffViewer.Command) > 0 {
		// Opening the external viewer is never a decision; the review
		// stays open and still fails closed on Escape, close or timeout.
		open := appkit.NewNSButtonWithTitleTargetAction("Open in "+prompt.DiffViewer.Label, nil, 0)
		open.SetKeyEquivalent("")
		open.SetActionHandler(func() {
			current := appkit.GetNSApplicationClass().SharedApplication().CurrentEvent()
			if w.preview == nil && permitsButtonActivation(appkit.NSEventFromID(current.GetID())) {
				go launchDiffViewer(prompt.DiffViewer)
			}
		})
		open.SetTranslatesAutoresizingMaskIntoConstraints(false)
		content.AddSubview(open)
		open.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), reviewInset).SetActive(true)
		open.TrailingAnchor().ConstraintLessThanOrEqualToAnchorConstant(deny.LeadingAnchor(), -8).SetActive(true)
		open.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()).SetActive(true)
		allow.SetNextKeyView(open)
		open.SetNextKeyView(text)
		w.openViewer = open
	}
	window.SetDefaultButtonCell(nil)
	window.SetInitialFirstResponder(text)
	w.delegate = appkit.NewNSWindowDelegate(appkit.NSWindowDelegateConfig{
		DidResize: func(foundation.NSNotification) {
			if w.window.ID != 0 {
				w.sidebar.resize()
			}
		},
		ShouldClose: func(appkit.NSWindow) bool {
			w.finish(approval.Deny)
			return false
		},
	})
	window.SetDelegate(w.delegate)
	return w
}

func (w *reviewWindow) forRun() bool {
	return w.scope.ID != 0 && w.scope.SelectedSegment() == 1
}

func (w *reviewWindow) updateScope() {
	if w.forRun() {
		w.allow.SetTitle("Allow for run")
		w.deny.SetTitle("Deny for run")
		w.scopeHint.SetStringValue("Same host and port")
	} else {
		w.allow.SetTitle("Allow once")
		w.deny.SetTitle("Deny")
		w.scopeHint.SetStringValue("One connection")
	}
}

func (w *reviewWindow) newAllowButton() appkit.NSButton {
	button := appkit.NewNSButtonWithTitleTargetAction("Allow once", nil, 0)
	button.SetKeyEquivalent("")
	button.SetActionHandler(func() {
		current := appkit.GetNSApplicationClass().SharedApplication().CurrentEvent()
		if w.preview == nil && permitsButtonActivation(appkit.NSEventFromID(current.GetID())) {
			if w.forRun() {
				w.finish(approval.AllowForRun)
			} else {
				w.finish(approval.AllowOnce)
			}
		}
	})
	return button
}

func (w *reviewWindow) show() {
	w.window.Center()
	w.window.MakeKeyAndOrderFront(nil)
}

func (w *reviewWindow) finish(choice approval.Decision) {
	result := w.result
	w.close()
	if result != nil {
		result(choice)
	}
}

func (w *reviewWindow) close() {
	if w.window.ID == 0 {
		return
	}
	window, delegate := w.window, w.delegate
	*w = reviewWindow{}
	window.SetDelegate(nil)
	window.Close()
	// Release owned objects after AppKit unwinds the current action.
	window.Autorelease()
	objc.Send[objc.ID](delegate.GetID(), objc.Sel("autorelease"))
}

// Space intentionally activates a focused action button from the keyboard.
func permitsButtonActivation(event appkit.NSEvent) bool {
	if event.ID != 0 {
		switch event.Type() {
		case appkit.NSEventTypeKeyDown, appkit.NSEventTypeKeyUp:
			return event.CharactersIgnoringModifiers() == " "
		}
	}
	return true
}

func reviewDisplayText(s string) string {
	if utf8.ValidString(s) {
		return strings.ReplaceAll(s, "\x00", `\x00`)
	}
	// The NSString bridge takes a UTF-8 C string. Show bytes it cannot carry.
	const hex = "0123456789abcdef"
	var display strings.Builder
	display.Grow(len(s))
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		if r == 0 || r == utf8.RuneError && size == 1 {
			display.WriteString(`\x`)
			display.WriteByte(hex[s[0]>>4])
			display.WriteByte(hex[s[0]&0xf])
		} else {
			display.WriteString(s[:size])
		}
		s = s[size:]
	}
	return display.String()
}
