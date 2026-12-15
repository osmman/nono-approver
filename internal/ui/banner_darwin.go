package ui

import (
	"strings"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
)

// The destination and the explanation sit above the scrollable request fields.
// A long or unusual target stays in the selectable document so it never clips.
type requestBanner struct {
	view                                appkit.NSView
	height                              appkit.INSLayoutConstraint
	badge, panel                        appkit.NSBox
	method, destination, title, message appkit.NSTextField
	icon                                appkit.NSImageView
}

const reviewInset = 28

func roundedBackground(parent appkit.INSView, frame corefoundation.CGRect, radius float64, color appkit.INSColor) appkit.NSBox {
	box := appkit.NewNSBox()
	defer box.Release()
	box.SetBoxType(appkit.NSBoxCustom)
	box.SetBorderWidth(0)
	box.SetCornerRadius(radius)
	box.SetFillColor(color)
	box.SetFrame(frame)
	parent.AddSubview(box)
	return box
}

func bannerLabel(parent appkit.INSView, font appkit.INSFont) appkit.NSTextField {
	label := appkit.NewNSTextFieldWrappingLabelWithString("")
	label.SetFont(font)
	label.SetTextColor(appkit.GetNSColorClass().LabelColor())
	label.SetAutoresizingMask(appkit.NSViewWidthSizable | appkit.NSViewMinYMargin)
	parent.AddSubview(label)
	return label
}

func newRequestBanner(parent appkit.INSView, above appkit.NSTextField) requestBanner {
	var b requestBanner
	width := parent.Frame().Size.Width - 2*reviewInset
	b.view = appkit.NewNSViewWithFrame(rect(reviewInset, 0, width, 126))
	defer b.view.Release()
	b.view.SetTranslatesAutoresizingMaskIntoConstraints(false)
	parent.AddSubview(b.view)
	b.view.TopAnchor().ConstraintEqualToAnchor(above.BottomAnchor()).SetActive(true)
	b.view.LeadingAnchor().ConstraintEqualToAnchorConstant(parent.LeadingAnchor(), reviewInset).SetActive(true)
	b.view.TrailingAnchor().ConstraintEqualToAnchorConstant(parent.TrailingAnchor(), -reviewInset).SetActive(true)
	b.height = b.view.HeightAnchor().ConstraintEqualToConstant(126)
	b.height.SetActive(true)

	colors, fonts := appkit.GetNSColorClass(), appkit.GetNSFontClass()
	accent := colors.SystemIndigoColor()
	b.badge = roundedBackground(b.view, rect(0, 94, 70, 22), 6, accent.ColorWithAlphaComponent(0.12))
	b.badge.SetAutoresizingMask(appkit.NSViewMinYMargin)
	b.method = bannerLabel(b.view, fonts.MonospacedSystemFontOfSizeWeight(11, appkit.NSFontWeights.Semibold))
	b.method.SetTextColor(accent)
	b.method.SetAlignment(appkit.NSTextAlignmentCenter)
	b.method.SetAutoresizingMask(appkit.NSViewMinYMargin)
	b.destination = bannerLabel(b.view, fonts.MonospacedSystemFontOfSizeWeight(13, appkit.NSFontWeights.Regular))
	b.destination.SetLineBreakMode(appkit.NSLineBreakByCharWrapping)
	b.destination.SetSelectable(true)

	b.panel = roundedBackground(b.view, rect(0, 0, width, 78), 11, colors.SystemOrangeColor().ColorWithAlphaComponent(0.12))
	b.panel.SetAutoresizingMask(appkit.NSViewWidthSizable)
	b.icon = appkit.NewNSImageViewWithImage(appkit.NewNSImageWithSystemSymbolNameAccessibilityDescription("exclamationmark.triangle", ""))
	b.icon.SetFrame(rect(14, 46, 20, 20))
	b.icon.SetSymbolConfiguration(appkit.NewNSImageSymbolConfigurationWithPointSizeWeight(16, appkit.NSFontWeights.Medium))
	b.icon.SetAccessibilityElement(false)
	b.view.AddSubview(b.icon)
	b.title = bannerLabel(b.view, fonts.SystemFontOfSizeWeight(13, appkit.NSFontWeights.Semibold))
	b.title.SetFrame(rect(42, 45, width-56, 20))
	b.title.SetAutoresizingMask(appkit.NSViewWidthSizable)
	b.message = bannerLabel(b.view, fonts.SystemFontOfSize(13))
	b.message.SetFrame(rect(42, 7, width-56, 38))
	b.message.SetAutoresizingMask(appkit.NSViewWidthSizable)
	return b
}

func (b *requestBanner) present(prompt approval.Prompt) approval.Prompt {
	b.view.SetHidden(prompt.Target == "")
	if prompt.Target == "" {
		b.height.SetConstant(0)
		return prompt
	}
	method, destination, ok := strings.Cut(prompt.Target, " ")
	destination = strings.TrimPrefix(destination, " ")
	inline := ok && len(method) <= 10 && !strings.ContainsAny(method, "\\\"") && len(destination) <= 90
	b.badge.SetHidden(!inline)
	b.method.SetHidden(!inline)
	b.destination.SetHidden(!inline)
	if inline {
		height := 126.0
		if len(destination) > 54 {
			height += 18
		}
		b.height.SetConstant(height)
		// Position against the current bounds. Autoresizing follows the top edge
		// when Auto Layout applies the new banner height.
		size := b.view.Bounds().Size
		width := float64(16 + 7*len(method))
		b.badge.SetFrame(rect(0, size.Height-32, width, 22))
		b.method.SetFrame(rect(0, size.Height-30, width, 17))
		b.method.SetStringValue(method)
		b.destination.SetFrame(rect(width+8, size.Height-50, size.Width-width-8, 38))
		b.destination.SetStringValue(destination)
		prompt.Target = ""
	} else {
		b.height.SetConstant(92)
	}
	colors := appkit.GetNSColorClass()
	tint, symbol := colors.SystemOrangeColor(), "exclamationmark.triangle"
	if prompt.Kind == approval.Endpoint && prompt.Subject == "Create pull request" {
		tint, symbol = colors.SystemIndigoColor(), "info.circle"
	}
	b.panel.SetFillColor(tint.ColorWithAlphaComponent(0.12))
	b.icon.SetContentTintColor(tint)
	b.icon.SetImage(appkit.NewNSImageWithSystemSymbolNameAccessibilityDescription(symbol, ""))
	b.title.SetStringValue(prompt.NoticeTitle)
	b.message.SetStringValue(prompt.Notice)
	prompt.Notice = ""
	return prompt
}
