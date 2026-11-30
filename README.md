# Nono Approver

A macOS menu-bar app for [nono's approval webhook](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/protocols/approval-webhook-v1.md). Network and command requests appear in a native window. **Allow once** answers only the waiting request. **Deny**, Escape or closing the window refuses it.

## Build and run

Requires Go 1.25+ and the Xcode Command Line Tools. Build outside nono, from a checkout your agents cannot modify.

```sh
make test
make app
open "build/Nono Approver.app"
```

`make e2e` runs the real nono CLI, Git and GPG against the app with scripted decisions instead of the dialog. It needs internet and must run outside nono.

`make test-ui` checks the native review window and notification callbacks in a separate test app using synthetic requests. [Manual UI and banner checks](docs/smoke.md#isolated-ui-checks)

The app listens on `~/.nono-approver/approval.sock` (nono approvals) and `commit.sock` (commit signing). Point a nono approval backend at it with a literal absolute path, for example `unix:///Users/alice/.nono-approver/approval.sock`; see [the example profile](examples/approval-smoke.json) and [the smoke test](docs/smoke.md). Keep the app and `~/.nono-approver` outside every sandbox write grant.

Only one instance runs at a time; a second one exits with "already running". A socket left behind by a crash is replaced on the next start. To see startup errors, run `"build/Nono Approver.app/Contents/MacOS/nono-approver"` in a terminal.

The menu-bar shield fills when a request is pending. The window opens by default, and **Review request…** in the shield menu reopens it. Turn on **Use notifications** for a silent macOS banner that opens the review when clicked. If alerts are unavailable, the app opens the window.

AI coding sessions: read [AGENTS.md](AGENTS.md) first.

## Scope

Network reviews show the host, port, protocol and resolved addresses. Command reviews list the executable and each numbered argument, including empty arguments. Commit reviews show the message, signing details and verified diff. Added and removed lines keep their `+` and `-` markers. Push review is not implemented. [Commit signing review](docs/commit-review.md)
