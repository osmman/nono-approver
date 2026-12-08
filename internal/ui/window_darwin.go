package ui

import (
	"strings"
	"unicode/utf8"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/objc"
)

// The window, its delegate, and its decision callback belong to the AppKit thread.
type reviewWindow struct {
	window      appkit.NSWindow
	delegate    appkit.NSWindowDelegateObject
	allow       appkit.NSButton
	allowForRun appkit.NSButton
	denyForRun  appkit.NSButton
	openViewer  appkit.NSButton
	result      func(approval.Decision)
}

func newReviewWindow(prompt approval.Prompt, result func(approval.Decision)) *reviewWindow {
	const style = appkit.NSWindowStyleMaskTitled | appkit.NSWindowStyleMaskClosable | appkit.NSWindowStyleMaskResizable
	size := corefoundation.CGSize{Width: 640, Height: 380}
	symbol := "globe"
	switch prompt.Kind {
	case approval.Command:
		symbol = "terminal"
		size.Height = 450
	case approval.Endpoint:
		symbol = "lock.shield"
	case approval.Push:
		symbol = "arrow.up.circle"
		size = corefoundation.CGSize{Width: 740, Height: 560}
	case approval.Commit:
		symbol = "signature"
		size = corefoundation.CGSize{Width: 740, Height: 560}
	}
	window := appkit.NewNSWindowWithContentRectStyleMaskBackingDefer(
		corefoundation.CGRect{Size: size}, style, appkit.NSBackingStoreBuffered, false,
	)
	window.SetReleasedWhenClosed(false)
	window.SetRestorable(false)
	window.SetTitle(string(prompt.Kind))
	minWidth := corefoundation.CGFloat(440)
	if prompt.Kind == approval.Network {
		minWidth = 580 // The four network actions must fit side by side.
	}
	window.SetContentMinSize(corefoundation.CGSize{Width: minWidth, Height: 230})
	content := window.ContentView()

	colors := appkit.GetNSColorClass()
	icon := appkit.NewNSImageViewWithImage(appkit.NewNSImageWithSystemSymbolNameAccessibilityDescription(symbol, ""))
	icon.SetSymbolConfiguration(appkit.NewNSImageSymbolConfigurationWithPointSizeWeight(24, appkit.NSFontWeights.Medium))
	icon.SetContentTintColor(colors.ControlAccentColor())
	icon.SetAccessibilityElement(false)
	summary := reviewDisplayText(prompt.Summary)
	label := appkit.NewNSTextFieldWrappingLabelWithString(summary)
	label.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(19, appkit.NSFontWeights.Semibold))
	label.SetTextColor(colors.LabelColor())
	label.SetMaximumNumberOfLines(2)
	label.SetLineBreakMode(appkit.NSLineBreakByTruncatingTail)
	label.SetToolTip(summary)

	scroll := appkit.GetNSTextViewClass().ScrollableTextView()
	scroll.SetBorderType(appkit.NSNoBorder)
	scroll.SetHasVerticalScroller(true)
	scroll.SetBackgroundColor(colors.TextBackgroundColor())
	text := appkit.NSTextViewFromID(scroll.DocumentView().GetID())
	text.SetEditable(false)
	text.SetSelectable(true)
	text.SetAutomaticLinkDetectionEnabled(false)
	text.SetAutomaticDataDetectionEnabled(false)
	text.SetTextContainerInset(corefoundation.CGSize{Width: 17, Height: 14})
	text.SetAccessibilityLabel("Review details")
	text.SetBackgroundColor(colors.TextBackgroundColor())
	setReviewDetails(text, prompt)

	w := &reviewWindow{window: window, result: result}
	deny := appkit.NewNSButtonWithTitleTargetAction("Deny", nil, 0)
	deny.SetKeyEquivalent("\x1b")
	deny.SetKeyEquivalentModifierMask(0)
	deny.SetActionHandler(func() { w.finish(approval.Deny) })

	allow := w.newChoiceButton("Allow once", approval.AllowOnce)
	w.allow = allow

	headerRule, footerRule := appkit.NewNSBox(), appkit.NewNSBox()
	defer headerRule.Release()
	defer footerRule.Release()
	headerRule.SetBoxType(appkit.NSBoxSeparator)
	footerRule.SetBoxType(appkit.NSBoxSeparator)
	for _, view := range []appkit.INSView{icon, label, headerRule, scroll, footerRule, deny, allow} {
		view.SetTranslatesAutoresizingMaskIntoConstraints(false)
		content.AddSubview(view)
	}
	for _, constraint := range []appkit.INSLayoutConstraint{
		icon.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), 22),
		icon.CenterYAnchor().ConstraintEqualToAnchor(label.CenterYAnchor()),
		icon.WidthAnchor().ConstraintEqualToConstant(30),
		icon.HeightAnchor().ConstraintEqualToConstant(30),
		label.TopAnchor().ConstraintEqualToAnchorConstant(content.TopAnchor(), 14),
		label.LeadingAnchor().ConstraintEqualToAnchorConstant(icon.TrailingAnchor(), 12),
		label.TrailingAnchor().ConstraintEqualToAnchorConstant(content.TrailingAnchor(), -22),
		label.HeightAnchor().ConstraintGreaterThanOrEqualToConstant(30),
		headerRule.TopAnchor().ConstraintEqualToAnchorConstant(label.BottomAnchor(), 14),
		headerRule.LeadingAnchor().ConstraintEqualToAnchor(content.LeadingAnchor()),
		headerRule.TrailingAnchor().ConstraintEqualToAnchor(content.TrailingAnchor()),
		headerRule.HeightAnchor().ConstraintEqualToConstant(1),
		scroll.TopAnchor().ConstraintEqualToAnchor(headerRule.BottomAnchor()),
		scroll.LeadingAnchor().ConstraintEqualToAnchor(content.LeadingAnchor()),
		scroll.TrailingAnchor().ConstraintEqualToAnchor(content.TrailingAnchor()),
		scroll.BottomAnchor().ConstraintEqualToAnchor(footerRule.TopAnchor()),
		footerRule.LeadingAnchor().ConstraintEqualToAnchor(content.LeadingAnchor()),
		footerRule.TrailingAnchor().ConstraintEqualToAnchor(content.TrailingAnchor()),
		footerRule.HeightAnchor().ConstraintEqualToConstant(1),
		footerRule.BottomAnchor().ConstraintEqualToAnchorConstant(allow.TopAnchor(), -12),
		allow.TrailingAnchor().ConstraintEqualToAnchorConstant(content.TrailingAnchor(), -22),
		allow.BottomAnchor().ConstraintEqualToAnchorConstant(content.BottomAnchor(), -12),
		deny.TrailingAnchor().ConstraintEqualToAnchorConstant(allow.LeadingAnchor(), -8),
		deny.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()),
	} {
		constraint.SetActive(true)
	}

	text.SetNextKeyView(deny)
	deny.SetNextKeyView(allow)
	allow.SetNextKeyView(text)
	if prompt.Kind == approval.Network {
		run := w.newChoiceButton("Allow for This Run", approval.AllowForRun)
		run.SetToolTip("Allow connections to this host and port until the current nono run ends.")
		denyRun := w.newChoiceButton("Deny for This Run", approval.DenyForRun)
		denyRun.SetToolTip("Deny connections to this host and port until the current nono run ends.")
		for _, view := range []appkit.INSView{run, denyRun} {
			view.SetTranslatesAutoresizingMaskIntoConstraints(false)
			content.AddSubview(view)
		}
		run.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), 22).SetActive(true)
		run.TrailingAnchor().ConstraintLessThanOrEqualToAnchorConstant(denyRun.LeadingAnchor(), -8).SetActive(true)
		denyRun.TrailingAnchor().ConstraintLessThanOrEqualToAnchorConstant(deny.LeadingAnchor(), -8).SetActive(true)
		run.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()).SetActive(true)
		denyRun.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()).SetActive(true)
		allow.SetNextKeyView(run)
		run.SetNextKeyView(denyRun)
		denyRun.SetNextKeyView(text)
		w.allowForRun = run
		w.denyForRun = denyRun
	}
	if prompt.Kind == approval.Commit && len(prompt.DiffViewer.Command) > 0 {
		// Opening the external viewer is never a decision; the review
		// stays open and still fails closed on Escape, close or timeout.
		open := appkit.NewNSButtonWithTitleTargetAction("Open in "+prompt.DiffViewer.Label, nil, 0)
		open.SetKeyEquivalent("")
		open.SetActionHandler(func() {
			current := appkit.GetNSApplicationClass().SharedApplication().CurrentEvent()
			if permitsButtonActivation(appkit.NSEventFromID(current.GetID())) {
				go launchDiffViewer(prompt.DiffViewer)
			}
		})
		open.SetTranslatesAutoresizingMaskIntoConstraints(false)
		content.AddSubview(open)
		open.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), 22).SetActive(true)
		open.TrailingAnchor().ConstraintLessThanOrEqualToAnchorConstant(deny.LeadingAnchor(), -8).SetActive(true)
		open.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()).SetActive(true)
		allow.SetNextKeyView(open)
		open.SetNextKeyView(text)
		w.openViewer = open
	}
	window.SetDefaultButtonCell(nil)
	window.SetInitialFirstResponder(text)
	w.delegate = appkit.NewNSWindowDelegate(appkit.NSWindowDelegateConfig{
		ShouldClose: func(appkit.NSWindow) bool {
			w.finish(approval.Deny)
			return false
		},
	})
	window.SetDelegate(w.delegate)
	return w
}

func (w *reviewWindow) newChoiceButton(title string, choice approval.Decision) appkit.NSButton {
	button := appkit.NewNSButtonWithTitleTargetAction(title, nil, 0)
	button.SetKeyEquivalent("")
	button.SetActionHandler(func() {
		current := appkit.GetNSApplicationClass().SharedApplication().CurrentEvent()
		if permitsButtonActivation(appkit.NSEventFromID(current.GetID())) {
			w.finish(choice)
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
