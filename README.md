# Nono Approver

A macOS menu-bar app for [nono's approval webhook](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/protocols/approval-webhook-v1.md). Network and command requests appear in a native window. **Allow once** answers only the waiting request. **Deny**, Escape or closing the window refuses it.

## Build and run

Requires Go 1.23+ and the Xcode Command Line Tools. Build outside nono, from a checkout your agents cannot modify.

```sh
make test
make app
open "build/Nono Approver.app"
```

`make e2e` runs the real nono CLI against the app's webhook with scripted decisions: allow, deny, timeout, missing app and concurrent sessions. It needs internet and must run outside nono.

The app listens on `~/.nono-approver/approval.sock`. Point a nono approval backend at it with a literal absolute path, for example `unix:///Users/alice/.nono-approver/approval.sock`; see [the example profile](examples/approval-smoke.json) and [the smoke test](docs/smoke.md). Keep the app and `~/.nono-approver` outside every sandbox write grant.

If the app won't start, run `"build/Nono Approver.app/Contents/MacOS/nono-approver"` to see the error. If it reports the socket is in use but no instance is running (`lsof ~/.nono-approver/approval.sock` prints nothing), a crash left the socket behind; delete it.

## Scope

Command approval shows the executable and its arguments. It does not show what a `git commit` or `git push` will contain.
