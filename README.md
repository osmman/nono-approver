# Nono Approver

A macOS menu-bar app for [nono's approval webhook](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/protocols/approval-webhook-v1.md). Network, command and endpoint requests appear in a native window. **Allow once** answers only the waiting request. **Deny**, Escape or closing the window refuses it.

Network reviews start on **Once**. Select **This run** to change the buttons to **Deny for run** and **Allow for run**. The answer covers every process in that nono run for the displayed host and port until the proxy session ends, even if you quit Nono Approver. A separate run asks independently. Commands, endpoint approvals, commit signing and pushes always require an individual approval when reviewed.

The sidebar shows the active request, waiting requests and time remaining. Select a waiting request for a read-only preview, then choose **Back to review** or press Escape to return. Deadlines keep running while you preview. The window follows macOS appearance. **Request details** expands network and endpoint metadata. A network connection has no URL path in the webhook. For GitHub GraphQL, a query and a mutation can look identical. [What endpoint reviews can show](docs/endpoint-review.md)

Open **Activity** from the sidebar or shield menu to see the last 100 decisions since launch. These entries contain time, review type and outcome, without request contents. They record the app's decisions and cannot confirm that an operation succeeded. **About Nono Approver** shows the build and source, with a manual **Check for Updates…** button. It checks GitHub for a stable release. Download and verify updates manually.

GitHub releases bundle the app and its Git signing helper for Apple Silicon and Intel. Verify the ZIP with its Sigstore attestation before opening the ad hoc-signed app. The companion nono pack routes network approvals to the current user's app. [GitHub releases](https://github.com/osmman/nono-approver/releases) · [Installation, verification and pack setup](docs/distribution.md)

## Build and run

Requires Go 1.25+ and the Xcode Command Line Tools. Build outside nono, from a checkout your agents cannot modify.

```sh
make test
make app
open "build/Nono Approver.app"
```

`make e2e` runs the real nono CLI, Git and GPG against the app with scripted decisions instead of the dialog. It needs internet and must run outside nono.

`make test-ui` checks the native review window and notification callbacks in a separate test app using synthetic requests. [Manual UI and banner checks](docs/smoke.md#isolated-ui-checks)

The app listens on `~/.nono-approver/approval.sock` for nono requests, `commit.sock` for signing and `push.sock` for push reviews. The example profile denies the agent session access to the entire socket directory. The host supervisor reaches the webhook outside the sandbox. Set its URL to a literal absolute path such as `unix:///Users/alice/.nono-approver/approval.sock` and use the same directory in `filesystem.deny`. Keep the profile, bundle and socket directory outside every agent write grant. [Example profile](examples/approval-smoke.json) · [Smoke test](docs/smoke.md)

A sandboxed agent commits and pushes through mediated Git commands that hold connect-only credentials for `commit.sock` and `push.sock`; the agent session itself stays denied. [Commit review profile](examples/commit-review.json) · [Push review profile](examples/push-review.json)

Endpoint reviews gate API writes behind a nono `endpoint_policy`. The GitHub example keeps the session's token read-only — GET and HEAD flow, every other method on the API host asks. [Endpoint review profile](examples/github-review.json) · [Endpoint review](docs/endpoint-review.md)

Only one instance runs at a time; a second one exits with "already running". A socket left behind by a crash is replaced on the next start. To see startup errors, run `"build/Nono Approver.app/Contents/MacOS/nono-approver"` in a terminal.

The menu-bar shield fills when a request is pending. The window opens by default, and **Review request…** in the shield menu reopens it. Turn on **Use notifications** for a silent macOS banner that opens the review when clicked. If alerts are unavailable, the app opens the window.

AI coding sessions: read [AGENTS.md](AGENTS.md) first.

## Scope

Network reviews show the host, port, protocol and resolved addresses. Command reviews list the executable and each numbered argument, including empty arguments. Endpoint reviews show the HTTP method, path, upstream origin and the rule that asked; the request body is not part of the review. [Endpoint review](docs/endpoint-review.md)

Every review names the asking session: the window shows the requesting process's command line, PID and working directory, so parallel sessions are distinguishable.

Commit reviews show the message, signing details and the changed-file list; the diff opens in a configured external viewer, and edge whitespace in the message is underlined so it cannot hide. [Commit signing review](docs/commit-review.md)

Push reviews show the destination, both branch tips and the full list of outgoing commits before one existing branch advances. [Git push review](docs/push-review.md)
