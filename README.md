# Nono Approver

A macOS menu-bar app for [nono's unsigned v1 approval webhook](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/protocols/approval-webhook-v1.md). Network and command requests appear in a native window. **Allow once** answers the waiting request; it does not add an allowlist entry. Closing the window or choosing **Deny** blocks the request.

## Build and run on your Mac

From a **host terminal**, use Go 1.23+ and the Xcode Command Line Tools. Build from a reviewed checkout that the agents you supervise cannot modify:

```sh
make test
make app
mkdir -p "$HOME/Applications"
ditto "build/Nono Approver.app" "$HOME/Applications/Nono Approver.app"
open "$HOME/Applications/Nono Approver.app"
```

This is an ad-hoc-signed local development build; it doesn't require a signing identity. Start it manually before the harness. The app listens only on `~/.nono-approver/approval.sock` (directory `0700`, socket `0600`). Keep the installed app, socket directory, and their parents outside all sandbox write grants. Set the webhook URL to the **literal absolute** path, e.g. `unix:///Users/alice/.nono-approver/approval.sock`.

See [the host smoke test](docs/smoke.md) for the first HTTPS request and the command test. Use the local harness policies so unlisted hosts actually prompt. Existing network denials remain denials.

**If the app won't start:** launch `"$HOME/Applications/Nono Approver.app/Contents/MacOS/nono-approver"` from a host terminal to see the error. A second instance cannot take over the listener. After a crash, only remove a stale `approval.sock` after quitting all instances and confirming no process has the socket open (`lsof "$HOME/.nono-approver/approval.sock"`).

This milestone reviews a command's executable and arguments. It cannot attest to a Git commit payload or a remote ref update. Keep GPG confirmation in place; exact commit and push review, notarization and pack distribution are later milestones.
