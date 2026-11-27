# Nono Approver

A macOS menu-bar app for [nono's approval webhook](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/protocols/approval-webhook-v1.md). Network and command requests appear in a native window. **Allow once** answers only the waiting request. **Deny**, Escape or closing the window refuses it.

## Build and run

Requires Go 1.24+ and the Xcode Command Line Tools. Build outside nono, from a checkout your agents cannot modify.

```sh
make test
make app
open "build/Nono Approver.app"
```

`make e2e` runs the real nono CLI, Git and GPG against the app with scripted decisions instead of the dialog. It needs internet and must run outside nono.

The app listens on `~/.nono-approver/approval.sock` (nono approvals) and `commit.sock` (commit signing). Point a nono approval backend at it with a literal absolute path, for example `unix:///Users/alice/.nono-approver/approval.sock`; see [the example profile](examples/approval-smoke.json) and [the smoke test](docs/smoke.md). Keep the app and `~/.nono-approver` outside every sandbox write grant.

Only one instance runs at a time; a second one exits with "already running". A socket left behind by a crash is replaced on the next start. To see startup errors, run `"build/Nono Approver.app/Contents/MacOS/nono-approver"` in a terminal.

AI coding sessions: read [AGENTS.md](AGENTS.md) first.

## Scope

Command approval shows the executable and its arguments. [Commit signing review](docs/commit-review.md) shows the exact commit before GPG signs it. Push review is not implemented.
