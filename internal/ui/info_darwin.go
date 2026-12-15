package ui

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"time"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
)

// Retain only the decision metadata, never the prompt or a cached grant.
type activity struct {
	when    time.Time
	kind    approval.Kind
	outcome string
}

func (p *presenter) record(r *review, answer approval.Decision) {
	outcome := "Denied"
	if end, ok := r.ctx.Deadline(); ok && !time.Now().Before(end) {
		outcome = "Timed out"
	} else if r.ctx.Err() != nil {
		outcome = "Canceled"
	} else {
		switch answer {
		case approval.AllowOnce:
			outcome = "Allowed once"
		case approval.AllowForRun:
			outcome = "Allowed for run"
		case approval.DenyForRun:
			outcome = "Denied for run"
		}
	}
	const limit = 100
	if len(p.history) == limit {
		p.history = p.history[1:]
	}
	p.history = append(p.history, activity{time.Now(), r.prompt.Kind, outcome})
	if p.activityText.ID != 0 {
		p.renderActivity()
	}
}

func (p *presenter) renderActivity() {
	section := approval.Section{Title: "Recent decisions"}
	if len(p.history) == 0 {
		section.Text = "No decisions yet."
	}
	for i := len(p.history) - 1; i >= 0; i-- {
		a := p.history[i]
		section.Fields = append(section.Fields, approval.Field{Label: a.when.Format("15:04:05"), Value: string(a.kind) + "  ·  " + a.outcome})
	}
	setReviewDetails(p.activityText, approval.Prompt{
		Notice:   "Last 100 decisions since launch. Request contents are not stored.",
		Sections: []approval.Section{section},
	})
}

func infoWindow(title string, width, height float64) appkit.NSWindow {
	const style = appkit.NSWindowStyleMaskTitled | appkit.NSWindowStyleMaskClosable
	win := appkit.NewNSWindowWithContentRectStyleMaskBackingDefer(rect(0, 0, width, height), style, appkit.NSBackingStoreBuffered, false)
	win.SetTitle(title)
	win.SetReleasedWhenClosed(false)
	win.SetRestorable(false)
	win.Center()
	return win
}

func showInfo(win appkit.NSWindow) {
	win.MakeKeyAndOrderFront(nil)
	appkit.GetNSRunningApplicationClass().CurrentApplication().ActivateWithOptions(appkit.NSApplicationActivateIgnoringOtherApps)
}

func (p *presenter) showActivity() {
	if p.activityWindow.ID == 0 {
		p.activityWindow = infoWindow("Activity", 550, 390)
		scroll := appkit.GetNSTextViewClass().ScrollableTextView()
		scroll.SetFrame(rect(0, 0, 550, 390))
		scroll.SetBorderType(appkit.NSNoBorder)
		scroll.SetHasVerticalScroller(true)
		p.activityWindow.ContentView().AddSubview(scroll)
		text := appkit.NSTextViewFromID(scroll.DocumentView().GetID())
		text.SetEditable(false)
		text.SetSelectable(true)
		text.SetTextContainerInset(rect(0, 0, 18, 14).Size)
		p.activityText = text
		p.renderActivity()
	}
	showInfo(p.activityWindow)
}

func bundleValue(key string) string {
	value := foundation.GetBundleClass().MainBundle().ObjectForInfoDictionaryKey(key)
	if value == nil || value.GetID() == 0 {
		return "unknown"
	}
	return objc.IDToString(value.GetID())
}

func sourceRevision() (string, string) {
	label, path := "local build", ""
	modified := false
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 10 {
				label, path = s.Value[:10], "/tree/"+s.Value
			}
			if s.Key == "vcs.modified" && s.Value == "true" {
				modified = true
			}
		}
	}
	if modified {
		label += " · modified"
	}
	return label, path
}

func (p *presenter) showAbout() {
	if p.aboutWindow.ID == 0 {
		p.aboutWindow = infoWindow("About "+p.name, 420, 336)
		content := p.aboutWindow.ContentView()
		icon := appkit.NewNSImageViewWithImage(p.app.ApplicationIconImage())
		icon.SetFrame(rect(170, 236, 80, 80))
		content.AddSubview(icon)
		line := func(title string, y float64) appkit.NSTextField {
			label := caption(content, title, rect(10, y, 400, 24))
			label.SetAlignment(appkit.NSTextAlignmentCenter)
			label.SetSelectable(true)
			return label
		}
		name := line(p.name, 205)
		name.SetTextColor(appkit.GetNSColorClass().LabelColor())
		name.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(19, appkit.NSFontWeights.Semibold))
		version := bundleValue("CFBundleShortVersionString")
		line(fmt.Sprintf("Version %s (%s)  ·  %s", version, bundleValue("CFBundleVersion"), runtime.GOARCH), 174)
		revision, sourcePath := sourceRevision()
		line(runtime.Version()+"  ·  "+revision, 153)
		line("Review sandbox requests from nono on macOS.", 123)
		link := func(title, path string, x float64) {
			b := appkit.NewNSButtonWithTitleTargetAction(title, nil, 0)
			b.SetFrame(rect(x, 91, 140, 28))
			b.SetBordered(false)
			b.SetContentTintColor(appkit.GetNSColorClass().LinkColor())
			b.SetToolTip(projectURL + path)
			b.SetActionHandler(func() {
				appkit.GetNSWorkspaceClass().SharedWorkspace().OpenURL(foundation.GetNSURLClass().URLWithString(projectURL + path))
			})
			content.AddSubview(b)
		}
		link("Source code ↗", sourcePath, 65)
		link("Releases ↗", "/releases", 215)
		status := line("", 10)
		check := appkit.NewNSButtonWithTitleTargetAction("Check for Updates…", nil, 0)
		check.SetFrame(rect(114, 44, 192, 33))
		check.SetActionHandler(func() {
			check.SetEnabled(false)
			status.SetStringValue("Checking GitHub…")
			go func() {
				result := checkForUpdates(version)
				dispatch.MainQueue().Async(func() {
					if !closed(p.stopped) {
						status.SetStringValue(result)
						check.SetEnabled(true)
					}
				})
			}()
		})
		content.AddSubview(check)
	}
	showInfo(p.aboutWindow)
}
