//go:build uitest

package ui

import (
	"context"
	"fmt"
	"os"
	"time"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/dispatch"
)

const uiTestAppName = "Nono Approver UI Tests"

var samples = []approval.Prompt{
	{Title: "Network approval", Summary: "Connect to example.com on port 443?", Details: "Session: sample-network\nHost: \"example.com\"\nPort: 443\nProtocol: \"HTTPS\""},
	{Title: "Command approval", Summary: "Run git --version?", Details: "Session: sample-command\nExecutable: \"git\"\nargv[0]: \"--version\""},
	{Title: "Commit signing review", Summary: "Sign a commit on main?", Details: "Worktree: sample-repository\nBranch: main\nRequested key: sample@example.invalid\nAuthor: Sample Developer <sample@example.invalid>\n\nCommit message\nUpdate the greeting\n\nChanged files (1)\ngreeting.txt\n\n--- a/greeting.txt\n+++ b/greeting.txt\n@@ -1 +1 @@\n-Hello\n+Hello there\n"},
}

// RunUITest exercises the production presenter with a distinct test bundle.
// It never opens the approval sockets or runs a command or signer.
func RunUITest(selfTest bool) {
	if selfTest {
		watchdog := time.AfterFunc(15*time.Second, func() {
			fmt.Fprintln(os.Stderr, "Timed out waiting for the AppKit self-test")
			os.Exit(1)
		})
		defer watchdog.Stop()
	}
	ui.run(uiTestAppName, func(menu appkit.NSMenu) {
		if selfTest {
			ui.useAlerts = false
			dispatch.MainQueue().Async(ui.selfTest)
			return
		}
		names := []string{"Try network request…", "Try command request…", "Try commit review…"}
		for i, prompt := range samples {
			menuAction(menu, names[i], "", func() {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
					defer cancel()
					Review(ctx, prompt)
				}()
			})
		}
	})
}
