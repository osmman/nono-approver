//go:build uitest

package ui

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/dispatch"
)

// RunBannerTest asks for explicit OS permission in the sample bundle only.
// The fallback window cannot satisfy this check. A pass requires macOS to call
// the default-action delegate while the original sample is live.
func RunBannerTest() {
	watchdog := time.AfterFunc(5*time.Minute, func() { failBannerTest("timed out waiting for permission or a click") })
	defer watchdog.Stop()
	var clicked bool
	ui.run(uiTestAppName, func(appkit.NSMenu) {
		ui.useAlerts = true
		startSample := func(status notificationAlertStatus) {
			switch status {
			case notificationAlertsAvailable:
				fmt.Println("Permission granted. Click “Approval requested” in the banner or in Notification Center within three minutes.")
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
					defer cancel()
					Review(ctx, samples[0])
					dispatch.MainQueue().Async(ui.quit)
				}()
			default:
				failBannerTest(string(status) + ". Enable alerts or banners for " + uiTestAppName + " in System Settings.")
			}
		}
		ui.notifications.fallback = func(string) { failBannerTest("Notification Center could not deliver the sample") }
		ui.notifications.open = func(id string) {
			ui.reveal(id)
			if ui.current == nil || ui.current.id != id || ui.window == nil || !ui.window.window.IsVisible() {
				failBannerTest("the system click did not open the original review")
			}
			clicked = true
			fmt.Println("PASS real Notification Center click opened the live sample review")
			// Give the reviewer a moment to see the window. The test never grants
			// on their behalf. The normal exit path denies any pending request.
			time.AfterFunc(6*time.Second, func() { dispatch.MainQueue().Async(ui.quit) })
		}
		dispatch.MainQueue().Async(func() {
			ui.notifications.readSettings(func(status notificationAlertStatus) {
				if status == notificationAlertsNotDetermined {
					fmt.Printf("Waiting for macOS notification authorization for %s…\n", uiTestAppName)
					appkit.GetNSRunningApplicationClass().CurrentApplication().ActivateWithOptions(appkit.NSApplicationActivateIgnoringOtherApps)
					ui.notifications.requestAuthorization(startSample)
					return
				}
				startSample(status)
			})
		})
	})
	if !clicked {
		failBannerTest("sample ended without a system notification click")
	}
}

func failBannerTest(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}
