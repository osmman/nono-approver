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
	{
		Kind: approval.Network, Summary: "Connect to packages.example.com?",
		Target:      "CONNECT packages.example.com:443",
		NoticeTitle: "The URL path is unavailable",
		Notice:      "This opens a tunnel to the host and port. One connection can carry several requests.",
		Sections: []approval.Section{
			{Title: "Connection", Fields: []approval.Field{
				{Label: "Host", Value: `"packages.example.com"`},
				{Label: "Port", Value: "443"},
				{Label: "Protocol", Value: `"https"`},
				{Label: "Resolved addresses", Value: `"192.0.2.40"`},
			}},
			{Title: "Request context", Fields: []approval.Field{
				{Label: "Session", Value: `"sample-network"`},
				{Label: "Request ID", Value: `"req-0104"`},
				{Label: "Child PID", Value: "2401"},
			}},
		},
	},
	{
		Kind: approval.Command, Summary: `Run "git"?`,
		Sections: []approval.Section{
			{Title: "Command", Fields: []approval.Field{
				{Label: "Executable", Value: `"git"`},
				{Label: "Argument 1", Value: `"diff"`},
				{Label: "Argument 2", Value: `"--staged"`},
				{Label: "Argument 3", Value: `"--"`},
				{Label: "Argument 4", Value: `"greeting.txt"`},
			}},
			{Title: "Request context", Fields: []approval.Field{
				{Label: "Session", Value: `"sample-command"`},
				{Label: "Request ID", Value: `"req-0105"`},
				{Label: "Child PID", Value: "2402"},
			}},
		},
	},
	{
		Kind: approval.Commit, Summary: `Sign this commit on "main"?`,
		DiffViewer: approval.DiffViewer{
			Label:   "Test",
			Command: []string{"/usr/bin/true", approval.BeforePlaceholder, approval.AfterPlaceholder},
			Before:  "/nonexistent/before",
			After:   "/nonexistent/after",
		},
		Sections: []approval.Section{
			{Title: "Commit message", Text: "Update the greeting"},
			{Title: "Signing details", Fields: []approval.Field{
				{Label: "Signing key", Value: `"sample@example.invalid"`},
				{Label: "Worktree", Value: `"/work/sample-repository"`},
				{Label: "Branch", Value: `"refs/heads/main"`},
				{Label: "Parent", Value: "5d532e820a45ad7c279f677a92c994658418326e"},
				{Label: "Author", Value: `"Sample Developer <sample@example.invalid> 1750000000 +0000"`},
				{Label: "Committer", Value: `"Sample Developer <sample@example.invalid> 1750000000 +0000"`},
			}},
			{Title: "Changes", Text: "Changed files (1)\nModified \"greeting.txt\" (mode 100644 -> 100644)\n"},
		},
	},
	{
		Kind: approval.Push, Summary: "Fast-forward branch update",
		Sections: []approval.Section{
			{Title: "Branch update", Fields: []approval.Field{
				{Label: "Destination", Value: `"git@example.invalid:team/sample.git"`},
				{Label: "Destination ref", Value: `"refs/heads/main"`},
				{Label: "Remote tip", Value: "5d532e820a45ad7c279f677a92c994658418326e"},
				{Label: "Worktree", Value: `"/work/sample-repository"`},
				{Label: "Source ref", Value: `"refs/heads/feature"`},
				{Label: "New tip", Value: "1be64f03e875001ea7fbbe56529385706bf24fc9"},
			}},
			{Title: "Outgoing commits", Text: `1be64f03e875001ea7fbbe56529385706bf24fc9  "Update the greeting"`},
		},
	},
	{
		Kind: approval.Endpoint, Summary: "Create a pull request in osmman/nono-approver?",
		Target:      "POST  https://api.github.com/repos/osmman/nono-approver/pulls",
		Subject:     "Create pull request",
		NoticeTitle: "Pull request details are unavailable",
		Notice:      "The title, branches and description are in the request body, which nono does not send.",
		Sections: []approval.Section{
			{Title: "Request", Fields: []approval.Field{
				{Label: "Method", Value: `"POST"`},
				{Label: "Path", Value: `"/repos/osmman/nono-approver/pulls"`},
				{Label: "Upstream", Value: `"https://api.github.com"`},
				{Label: "Rule", Value: `"endpoint_policy.default[POST /repos/osmman/nono-approver/pulls]"`},
				{Label: "Route", Value: `"github"`},
				{Label: "Credential route", Value: `"github"`},
			}},
			{Title: "Request context", Fields: []approval.Field{
				{Label: "Session", Value: `"sample-endpoint"`},
				{Label: "Request ID", Value: `"req-0106"`},
				{Label: "Child PID", Value: "0"},
			}},
		},
	},
	{
		Kind: approval.Endpoint, Summary: "Send a GitHub GraphQL request?",
		Target:      "POST  https://api.github.com/graphql",
		Subject:     "GitHub GraphQL",
		NoticeTitle: "This could read or change data",
		Notice:      "A search and a request to create a pull request look identical here. Nono does not send the GraphQL operation or body.",
		Sections: []approval.Section{
			{Title: "Request", Fields: []approval.Field{
				{Label: "Method", Value: `"POST"`},
				{Label: "Path", Value: `"/graphql"`},
				{Label: "Upstream", Value: `"https://api.github.com"`},
				{Label: "Rule", Value: `"endpoint_policy.default[POST /graphql]"`},
				{Label: "Route", Value: `"github"`},
				{Label: "Credential route", Value: `"github"`},
			}},
			{Title: "Request context", Fields: []approval.Field{
				{Label: "Requester", Value: `"nono run -- codex (pid 2403)"`},
				{Label: "Requester directory", Value: `"/work/sample-repository"`},
				{Label: "Session", Value: `"7e94b1f525a03f95"`},
				{Label: "Request ID", Value: `"req-0107"`},
				{Label: "Child PID", Value: "0"},
			}},
		},
	},
	{
		Kind: approval.Endpoint, Summary: "Kubernetes · Patch widgets/sample",
		Target:      "PATCH  https://api.temp-42.example.test:6443",
		Subject:     "Patch widgets/sample",
		QueueScope:  "team-dev @ api.temp-42.example.test:6443",
		NoticeTitle: "The request body is unavailable",
		Notice:      "You can review the method and destination. Nono does not send the request body.",
		Sections: []approval.Section{
			{Title: "Kubernetes", Fields: []approval.Field{
				{Label: "Namespace", Value: "team-dev"},
				{Label: "Resource", Value: "widgets"},
				{Label: "Name", Value: "sample"},
				{Label: "API version", Value: "example.test/v1beta1"},
				{Label: "Query", Value: `"timeout=6s"`},
			}},
			{Title: "Request", Fields: []approval.Field{
				{Label: "Method", Value: `"PATCH"`},
				{Label: "Path", Value: `"/apis/example.test/v1beta1/namespaces/team-dev/widgets/sample?timeout=6s"`},
				{Label: "Upstream", Value: `"https://api.temp-42.example.test:6443"`},
				{Label: "Rule", Value: `"endpoint_policy.approve[PATCH /apis/example.test/v1beta1/namespaces/team-dev/widgets/sample]"`},
				{Label: "Route", Value: `"kube1"`},
				{Label: "Credential route", Value: `"kube1"`},
			}},
			{Title: "Request context", Fields: []approval.Field{
				{Label: "Session", Value: `"sample-kubernetes"`},
				{Label: "Request ID", Value: `"req-0108"`},
				{Label: "Child PID", Value: "0"},
			}},
		},
	},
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
		names := []string{"Try network request…", "Try command request…", "Try commit review…", "Try push review…", "Try endpoint request…", "Try GitHub GraphQL…", "Try Kubernetes request…"}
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
