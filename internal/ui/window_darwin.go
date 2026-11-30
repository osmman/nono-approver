package ui

import (
	"strings"
	"unicode/utf8"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/objc"
)

// The window, its delegate, and its decision callback belong to the AppKit thread.
type reviewWindow struct {
	window   appkit.NSWindow
	delegate appkit.NSWindowDelegateObject
	allow    appkit.NSButton
	result   func(bool)
}

func newReviewWindow(title, summary, details string, result func(bool)) *reviewWindow {
	const style = appkit.NSWindowStyleMaskTitled | appkit.NSWindowStyleMaskClosable | appkit.NSWindowStyleMaskResizable
	frame := corefoundation.CGRect{Size: corefoundation.CGSize{Width: 680, Height: 460}}
	window := appkit.NewNSWindowWithContentRectStyleMaskBackingDefer(
		frame, style, appkit.NSBackingStoreBuffered, false,
	)
	window.SetReleasedWhenClosed(false)
	window.SetRestorable(false)
	window.SetTitle(reviewDisplayText(title))
	window.SetContentMinSize(corefoundation.CGSize{Width: 440, Height: 230})
	content := window.ContentView()

	colors := appkit.GetNSColorClass()
	summary = reviewDisplayText(summary)
	label := appkit.NewNSTextFieldWrappingLabelWithString(summary)
	label.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(14, appkit.NSFontWeights.Semibold))
	label.SetTextColor(colors.LabelColor())
	label.SetMaximumNumberOfLines(3)
	label.SetLineBreakMode(appkit.NSLineBreakByTruncatingTail)
	label.SetToolTip(summary)

	scroll := appkit.GetNSTextViewClass().ScrollableTextView()
	scroll.SetHasVerticalScroller(true)
	scroll.SetBackgroundColor(colors.TextBackgroundColor())
	text := appkit.NSTextViewFromID(scroll.DocumentView().GetID())
	text.SetEditable(false)
	text.SetSelectable(true)
	text.SetRichText(false)
	text.SetAutomaticLinkDetectionEnabled(false)
	text.SetAutomaticDataDetectionEnabled(false)
	text.SetTextContainerInset(corefoundation.CGSize{Width: 8, Height: 8})
	text.SetAccessibilityLabel("Review details")
	objc.Send[struct{}](text.ID, objc.Sel("setString:"), objc.String(reviewDisplayText(details)))
	text.SetFont(appkit.GetNSFontClass().MonospacedSystemFontOfSizeWeight(13, appkit.NSFontWeights.Regular))
	text.SetTextColor(colors.TextColor())
	text.SetBackgroundColor(colors.TextBackgroundColor())

	w := &reviewWindow{window: window, result: result}
	deny := appkit.NewNSButtonWithTitleTargetAction("Deny", nil, 0)
	deny.SetKeyEquivalent("\x1b")
	deny.SetKeyEquivalentModifierMask(0)
	deny.SetActionHandler(func() { w.finish(false) })

	allow := appkit.NewNSButtonWithTitleTargetAction("Allow once", nil, 0)
	allow.SetKeyEquivalent("")
	allow.SetActionHandler(func() {
		current := appkit.GetNSApplicationClass().SharedApplication().CurrentEvent()
		if permitsButtonActivation(appkit.NSEventFromID(current.GetID())) {
			w.finish(true)
		}
	})
	w.allow = allow

	for _, view := range []appkit.INSView{label, scroll, deny, allow} {
		view.SetTranslatesAutoresizingMaskIntoConstraints(false)
		content.AddSubview(view)
	}
	for _, constraint := range []appkit.INSLayoutConstraint{
		label.TopAnchor().ConstraintEqualToAnchorConstant(content.TopAnchor(), 18),
		label.LeadingAnchor().ConstraintEqualToAnchorConstant(content.LeadingAnchor(), 20),
		label.TrailingAnchor().ConstraintEqualToAnchorConstant(content.TrailingAnchor(), -20),
		label.HeightAnchor().ConstraintLessThanOrEqualToConstant(56),
		scroll.TopAnchor().ConstraintEqualToAnchorConstant(label.BottomAnchor(), 10),
		scroll.LeadingAnchor().ConstraintEqualToAnchor(label.LeadingAnchor()),
		scroll.TrailingAnchor().ConstraintEqualToAnchor(label.TrailingAnchor()),
		scroll.BottomAnchor().ConstraintEqualToAnchorConstant(allow.TopAnchor(), -14),
		allow.TrailingAnchor().ConstraintEqualToAnchor(label.TrailingAnchor()),
		allow.BottomAnchor().ConstraintEqualToAnchorConstant(content.BottomAnchor(), -16),
		deny.TrailingAnchor().ConstraintEqualToAnchorConstant(allow.LeadingAnchor(), -8),
		deny.CenterYAnchor().ConstraintEqualToAnchor(allow.CenterYAnchor()),
	} {
		constraint.SetActive(true)
	}

	window.SetDefaultButtonCell(nil)
	text.SetNextKeyView(deny)
	deny.SetNextKeyView(allow)
	allow.SetNextKeyView(text)
	window.SetInitialFirstResponder(text)
	w.delegate = appkit.NewNSWindowDelegate(appkit.NSWindowDelegateConfig{
		ShouldClose: func(appkit.NSWindow) bool {
			w.finish(false)
			return false
		},
	})
	window.SetDelegate(w.delegate)
	return w
}

func (w *reviewWindow) show() {
	w.window.Center()
	w.window.MakeKeyAndOrderFront(nil)
}

func (w *reviewWindow) finish(allow bool) {
	result := w.result
	w.close()
	if result != nil {
		result(allow)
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

// Space intentionally activates a focused Allow button from the keyboard.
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
