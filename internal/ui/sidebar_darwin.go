package ui

import (
	"context"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
)

const sidebarWidth = 228

type sidebar struct {
	current, count appkit.NSTextField
	scroll         appkit.NSScrollView
	times          []appkit.NSTextField
}

// Track only creates a preview. It never owns a result channel or the
// presenter's active review, even if two requests have identical fields.
func Track(ctx context.Context, prompt approval.Prompt) func() {
	r := &review{ctx: ctx, prompt: prompt}
	dispatch.MainQueue().Async(func() {
		if !closed(ui.stopped) {
			ui.waiting = append(ui.waiting, r)
			ui.refreshQueue()
		}
	})
	return func() {
		expired := !r.live()
		dispatch.MainQueue().Async(func() { ui.removeWaiting(r, expired) })
	}
}

func (p *presenter) removeWaiting(r *review, expired bool) {
	i := slices.Index(p.waiting, r)
	if i < 0 {
		return
	}
	p.waiting = slices.Delete(p.waiting, i, i+1)
	if expired {
		p.record(r, approval.Deny)
	}
	if w := p.window; w != nil && w.preview == r {
		w.display(p.current, nil)
	}
	p.refreshQueue()
}

func rect(x, y, width, height corefoundation.CGFloat) corefoundation.CGRect {
	return corefoundation.CGRect{Origin: corefoundation.CGPoint{X: x, Y: y}, Size: corefoundation.CGSize{Width: width, Height: height}}
}

func reviewIcon(kind approval.Kind) appkit.NSImage {
	symbol := "globe"
	switch kind {
	case approval.Command:
		symbol = "terminal"
	case approval.Endpoint:
		symbol = "lock.shield"
	case approval.Commit:
		symbol = "signature"
	case approval.Push:
		symbol = "arrow.up.circle"
	}
	return appkit.NewNSImageWithSystemSymbolNameAccessibilityDescription(symbol, "")
}

func caption(parent appkit.INSView, title string, frame corefoundation.CGRect) appkit.NSTextField {
	label := appkit.NewNSTextFieldLabelWithString(title)
	label.SetFrame(frame)
	label.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(12, appkit.NSFontWeights.Medium))
	label.SetTextColor(appkit.GetNSColorClass().SecondaryLabelColor())
	label.SetAutoresizingMask(appkit.NSViewMinYMargin)
	label.SetLineBreakMode(appkit.NSLineBreakByTruncatingTail)
	parent.AddSubview(label)
	return label
}

func navButton(parent appkit.INSView, title, scope string, image appkit.INSImage, y corefoundation.CGFloat, mask appkit.NSAutoresizingMaskOptions, action func()) {
	icon := appkit.NewNSImageViewWithImage(image)
	icon.SetFrame(rect(20, y+4, 19, 19))
	icon.SetContentTintColor(appkit.GetNSColorClass().SystemIndigoColor())
	icon.SetSymbolConfiguration(appkit.NewNSImageSymbolConfigurationWithPointSizeWeight(16, appkit.NSFontWeights.Medium))
	icon.SetAccessibilityElement(false)
	parent.AddSubview(icon)
	label := caption(parent, title, rect(48, y+3, 161, 20))
	label.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(13, appkit.NSFontWeights.Medium))
	label.SetTextColor(appkit.GetNSColorClass().LabelColor())
	label.SetAccessibilityElement(false)
	if scope != "" {
		title += " · " + scope
	}
	b := appkit.NewNSButtonWithTitleTargetAction(title, nil, 0)
	b.SetTransparent(true)
	b.SetFrame(rect(14, y, sidebarWidth-30, 28))
	b.SetAccessibilityLabel(title)
	icon.SetAutoresizingMask(mask)
	label.SetAutoresizingMask(mask)
	b.SetAutoresizingMask(mask)
	b.SetToolTip(title)
	b.SetActionHandler(action)
	parent.AddSubview(b)
}

func rowName(prompt approval.Prompt) string {
	if prompt.Kind == approval.Network && prompt.Target != "" {
		target := strings.TrimPrefix(prompt.Target, "CONNECT ")
		if host, port, err := net.SplitHostPort(target); err == nil && port == "443" {
			return host
		}
		return target
	}
	if prompt.Kind == approval.Endpoint {
		if prompt.Subject != "" {
			return prompt.Subject
		}
		if prompt.Target != "" {
			return prompt.Target
		}
	}
	return reviewDisplayText(prompt.Summary)
}

func (w *reviewWindow) installSidebar(p *presenter, height corefoundation.CGFloat) {
	side := appkit.NewNSViewWithFrame(rect(0, 0, sidebarWidth, height))
	defer side.Release()
	side.SetAutoresizingMask(appkit.NSViewHeightSizable)
	w.window.ContentView().AddSubview(side)
	logo := appkit.NewNSImageViewWithImage(p.app.ApplicationIconImage())
	logo.SetFrame(rect(15, height-42, 34, 34))
	logo.SetAutoresizingMask(appkit.NSViewMinYMargin)
	side.AddSubview(logo)
	title := caption(side, "Nono Approver", rect(55, height-37, 165, 22))
	title.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(15, appkit.NSFontWeights.Semibold))
	title.SetTextColor(appkit.GetNSColorClass().LabelColor())
	caption(side, "In review", rect(20, height-79, 180, 18))
	highlight := roundedBackground(side, rect(10, height-142, sidebarWidth-20, 56), 10, appkit.GetNSColorClass().SystemIndigoColor().ColorWithAlphaComponent(0.12))
	highlight.SetAutoresizingMask(appkit.NSViewMinYMargin)
	active := p.current
	navButton(side, rowName(active.prompt), active.prompt.QueueScope, reviewIcon(active.prompt.Kind), height-118, appkit.NSViewMinYMargin, func() {
		if w.window.ID != 0 {
			w.display(active, nil)
		}
	})

	w.sidebar.current = caption(side, "", rect(48, height-136, 164, 18))
	w.sidebar.current.SetToolTip(active.prompt.QueueScope)
	w.sidebar.count = caption(side, "Waiting", rect(20, height-182, 180, 18))
	scroll := appkit.NewNSScrollViewWithFrame(rect(0, 94, sidebarWidth, height-283))
	defer scroll.Release()
	scroll.SetHasVerticalScroller(true)
	scroll.SetAutohidesScrollers(true)
	scroll.SetDrawsBackground(false)
	scroll.SetAutoresizingMask(appkit.NSViewHeightSizable)
	side.AddSubview(scroll)
	w.sidebar.scroll = scroll
	line := appkit.NewNSBox()
	defer line.Release()
	line.SetBoxType(appkit.NSBoxSeparator)
	line.SetFrame(rect(16, 90, sidebarWidth-32, 1))
	side.AddSubview(line)
	navButton(side, "Activity", "", appkit.NewNSImageWithSystemSymbolNameAccessibilityDescription("clock.arrow.circlepath", ""), 46, appkit.NSViewMaxYMargin, p.showActivity)
	navButton(side, "About", "", appkit.NewNSImageWithSystemSymbolNameAccessibilityDescription("info.circle", ""), 12, appkit.NSViewMaxYMargin, p.showAbout)
}

// NSView's origin is at the bottom. Keep short queues pinned to the top
// of the sidebar when the user changes the window height.
func (s *sidebar) resize() {
	if len(s.times) == 0 {
		return
	}
	doc := s.scroll.DocumentView()
	size := doc.Frame().Size
	size.Height = max(s.scroll.ContentSize().Height, float64(54*len(s.times)))
	doc.SetFrameSize(size)
	doc.ScrollRectToVisible(rect(0, size.Height-1, 1, 1))
}

func (p *presenter) refreshQueue() {
	w := p.window
	if w == nil {
		return
	}
	s := &w.sidebar
	s.count.SetStringValue(fmt.Sprintf("Waiting  ·  %d", len(p.waiting)))
	s.times = nil
	height := max(s.scroll.Frame().Size.Height, corefoundation.CGFloat(54*len(p.waiting)))
	doc := appkit.NewNSViewWithFrame(rect(0, 0, sidebarWidth-18, height))
	defer doc.Release()
	for i, r := range p.waiting {
		y := height - corefoundation.CGFloat(i*54) - 29
		navButton(doc, rowName(r.prompt), r.prompt.QueueScope, reviewIcon(r.prompt.Kind), y, appkit.NSViewMinYMargin, func() {
			if p.window == w && r.live() && slices.Contains(p.waiting, r) {
				w.display(p.current, r)
			}
		})
		subtitle := caption(doc, "", rect(48, y-17, 162, 18))
		subtitle.SetToolTip(r.prompt.QueueScope)
		s.times = append(s.times, subtitle)
	}
	s.scroll.SetDocumentView(doc)
	s.resize()
	p.refreshTimes()
}

func (r *review) remaining() string {
	if scope := r.prompt.QueueScope; scope != "" {
		if left := deadlineLabel(r); left != "" {
			return left + " · " + scope
		}
		return scope
	}
	name := strings.TrimSuffix(strings.TrimSuffix(string(r.prompt.Kind), " approval"), " review")
	if left := deadlineLabel(r); left != "" {
		return name + " · " + left
	}
	return name
}

func (p *presenter) refreshTimes() {
	s := &p.window.sidebar
	s.current.SetStringValue(p.current.remaining())
	r := p.current
	if p.window.preview != nil {
		r = p.window.preview
	}
	p.window.timer.SetStringValue(deadlineLabel(r))
	for i, r := range p.waiting {
		s.times[i].SetStringValue(r.remaining())
	}
}

func deadlineLabel(r *review) string {
	if end, ok := r.ctx.Deadline(); ok {
		sec := max(0, int((time.Until(end)+time.Second-1)/time.Second))
		return fmt.Sprintf("%d:%02d left", sec/60, sec%60)
	}
	return ""
}

func (p *presenter) tick(r *review) {
	time.AfterFunc(time.Second, func() {
		dispatch.MainQueue().Async(func() {
			if p.current == r && p.window != nil && r.live() {
				p.refreshTimes()
				p.tick(r)
			}
		})
	})
}

func (w *reviewWindow) display(active, preview *review) {
	w.preview = preview
	waiting := preview != nil
	r := active
	if waiting {
		r = preview
	}
	title := string(r.prompt.Kind)
	if waiting {
		title = "Waiting · Read-only preview — " + title
	}
	w.window.SetTitle(title)
	w.kind.SetStringValue(title)
	w.timer.SetStringValue(deadlineLabel(r))
	w.icon.SetImage(reviewIcon(r.prompt.Kind))
	w.summary.SetStringValue(reviewDisplayText(r.prompt.Summary))
	w.summary.SetToolTip(reviewDisplayText(r.prompt.Summary))
	w.expanded = false
	w.render(r.prompt)
	w.allow.SetHidden(waiting)
	w.deny.SetHidden(waiting)
	w.back.SetHidden(!waiting)
	if w.openViewer.ID != 0 {
		w.openViewer.SetHidden(waiting)
	}
	if w.scope.ID != 0 {
		w.scope.SetSelectedSegment(0)
		w.updateScope()
		w.scope.SetHidden(waiting)
		w.scopeHint.SetHidden(waiting)
	}
	w.window.MakeFirstResponder(w.text)
}

func (w *reviewWindow) render(prompt approval.Prompt) {
	w.details.SetHidden(prompt.Target == "")
	w.disclosureHeight.SetConstant(0)
	if prompt.Target != "" {
		w.disclosureHeight.SetConstant(-44)
	}
	w.details.SetTitle("  Request details")
	symbol := "chevron.right"
	if w.expanded {
		symbol = "chevron.down"
	} else {
		prompt = overview(prompt)
	}
	w.details.SetImage(appkit.NewNSImageWithSystemSymbolNameAccessibilityDescription(symbol, ""))
	w.details.SetImagePosition(appkit.NSImageLeft)
	prompt = w.banner.present(prompt)
	setReviewDetails(w.text, prompt)
	w.window.ContentView().LayoutSubtreeIfNeeded()
	w.text.SetSelectedRange(foundation.NSRange{})
	w.text.ScrollPoint(corefoundation.CGPoint{})
}
