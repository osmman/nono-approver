# AGENTS.md

Guide for AI coding sessions working on this repository. Read it before changing anything. User-facing docs include the [README](README.md), [smoke checks](docs/smoke.md), [commit signing review](docs/commit-review.md), [push review](docs/push-review.md), [endpoint review](docs/endpoint-review.md) and [distribution](docs/distribution.md).

## Purpose

Developers run AI coding agents inside [nono](https://github.com/nolabs-ai/nono), a macOS/Linux sandbox. When the agent needs something the profile does not grant (an unlisted HTTPS host, a mediated command, signing a commit), a human must decide. nono's own terminal prompt collides with the agent's TUI. This app moves that decision into a native macOS window outside the sandbox.

Hard requirements from the owner:
- Native macOS UI in Go (readable to the owner); no Python, npm or webview.
- All reviews offer **Allow once** and **Deny**. Only network reviews also offer **Allow for This Run** and **Deny for This Run**, scoped by nono to that proxy session and exact host and port. The app never caches grants. Closing, Escape, timeout, disconnect or app exit never grants a pending request. Return never approves.
- Two agent sessions must never receive each other's decision.
- For Git commits, show exactly what will be signed and sign exactly that.

## Layout

| Path | What it does |
|---|---|
| `main_darwin.go` | Serves the approval sockets and runs AppKit. Its push-client mode runs in the command sandbox. |
| `internal/ui` | Native AppKit dialog via `github.com/tmc/apple`. `Review` serializes dialogs and fails closed. |
| `internal/webhook` | nono [approval webhook v1](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/protocols/approval-webhook-v1.md) (unsigned): network, command and endpoint requests, queue, deadlines, requester identification (peer PID of the webhook connection, resolved via `ps`/`lsof`). |
| `internal/socket` | Private `~/.nono-approver/` (0700), sockets (0600), stale-socket replacement, account home lookup. |
| `internal/commitreview` | `POST /commit-review`: parses Git's unsigned commit, reads refs and hash-verified objects without running repo code, renders the message and changed-file list, rechecks branch after the dialog, and materializes the verified files for the external diff viewer configured in `~/.nono-approver/config.json`. |
| `cmd/nono-commit-signer` | Git `gpg.openpgp.program`: sends the exact bytes for review, then runs GPG on those bytes. |
| `internal/pushreview` | Serves `POST /push-review`, verifies outgoing history and returns a grant bound to the exact update. |
| `internal/pushgit` | Resolves an ordinary `git push` and sends the approved commit ID with a lease on the expected destination tip. |
| `e2e/uitest/` | With the `uitest` build tag, a separate test app exercises the production review window and notification callbacks with synthetic requests. |
| `e2e/` | Build tag `e2e`: real nono CLI, Git and GPG against the real handlers; only the dialog is scripted. |
| `examples/` | nono profiles: `approval-smoke.json` routes approvals to the app; `commit-review.json` and `push-review.json` mediate Git commit and push through command sandboxes holding connect-only socket credentials; `github-review.json` is a capability layer that adds an `endpoint_policy` keeping the GitHub token read-only except on approval. |

The login account's home contains the app's private directory. It holds `approval.sock` for nono, `commit.sock` for signing and `push.sock` for push review. Clients look up the account home from the OS.

## Key decisions and why

- **Unix socket, not TCP.** A sandboxed process could take over a loopback port; it cannot replace a socket in a directory it cannot write. nono refuses to start if the sandbox can write the socket path.
- **Commit review happens at signing time, through `gpg.openpgp.program`.** The nono command webhook only sends the command and arguments, so a preview built from `git diff --cached` can change while the dialog is open. nono "hooks" only run before/after a whole session. Git's signing program is the one place that receives the final commit bytes, so the signer reviews those bytes and GPG signs the same buffer.
- **Diffs come from verified Git objects.** Objects are copied into a private scratch directory under `~/.nono-approver` and checked by hash; stock `/usr/bin/git` runs with no repo config, hooks, filters, attributes, alternates or replace refs. Earlier the scratch files lived in `$TMPDIR`, which the sandbox can write; a reviewer found the diff could be swapped there.
- **No per-repo registration and no history tracking.** An earlier version pinned one worktree per launch and tracked approved history; every reset, branch switch or retry needed a restart. The owner rejected it as too fragile. Now every attempt is a new dialog and the worktree comes from the signer's working directory (it only selects where verified objects are read and which branch is shown).
- **Escape is the Deny button's native key equivalent.** A Go-backed `NSEvent` local key monitor (DarwinKit block via libffi) crashed the app with SIGSEGV on Escape. Avoid Go callbacks from event monitors; prefer AppKit's own key handling. Allow refuses activation from any key except Space.
- **e2e drives the nono CLI.** `nono-go` is archived and only wraps the core sandbox, not the proxy, webhooks or command policies.
- **e2e must never hang.** nono opens an interactive "Review denied paths" screen after runs. Every child process runs in its own session with no terminal, empty stdin, a hard deadline that kills its process group, and `WaitDelay`; the suite has `-timeout 5m`.

## Known limits (do not claim more)

- All example profiles explicitly deny the agent session access to `~/.nono-approver`. The host supervisor calls the approval webhook outside that sandbox. The mediated commit and push commands each receive a connect-only credential for their own socket. The commit mediation is a passthrough intercept that runs the real Git; review still happens at signing time, inside the signer. Same-user processes outside nono are outside this boundary.
- The signer is opt-in. Anything that can choose another signing program or reach the GPG agent directly can sign without review. Keep per-signature pinentry.
- Endpoint reviews gate HTTP method and path only. The request body is not shown, and reads that share a write's method and path (GitHub's `POST /graphql`) ask like writes.
- GPG runs with the caller's environment, which decides the GPG home and agent: it can change who signs or block signing, never what is signed.
- Commit review refuses merges, amends, detached HEAD, SHA-256 repositories, binary/symlink/submodule changes and oversized commits instead of showing a partial review.

## Working in this repository

- Use the `Makefile`: `make test`, `make app`, `make e2e`. Add a target instead of giving the owner commands to paste.
- Use Go 1.25+ for the AppKit and UserNotifications bindings.
- Work on a branch in this repository. Never keep drafts, patches or build output elsewhere; scratch goes in the ignored `build/` and gets cleaned up.
- Never create files in anyone's home directory (no `mktemp -d "$HOME/..."`). Use `mktemp -d` or `build/`.
- Docs must be generic: no personal profile names, launchers, log paths or machine paths.
- Smallest change that solves the task. Do not add features, options or abstractions nobody asked for. Ask before choosing a mechanism the owner did not request.
- Commits are GPG-signed and signed-off (`git commit -S -s`). The owner reviews diffs; ask before committing unless already permitted for the task, and never push without being asked.

## Testing

| Where | Command | Notes |
|---|---|---|
| Inside a nono session | `go test -race -skip TestSupervisorDisconnectCancelsReview ./...` | That test needs a Unix-socket connect, which the sandbox blocks. `go vet -tags e2e ./e2e` compiles the e2e suite; the tests themselves skip inside nono. |
| Host terminal | `make test && make e2e` | e2e needs nono, `gpg` in `/opt/homebrew/bin`, `/usr/local/bin` or `/usr/bin`, and internet. |
| Host terminal, focused | `make test-push` / `make test-commit` | Real nono mediating one review flow each against isolated profiles; `test-commit` also needs gpg. |
| Packaged UI tests | `make test-ui` | Checks the menu, keyboard and notification callbacks. `make test-ui-banner` checks a real Notification Center click in a logged-in macOS session. |
| Manual | [docs/smoke.md](docs/smoke.md) | Only the window itself: buttons, Escape, Return, closing. |

Sandbox gotchas: new Go modules must be downloaded on the host first (the sandbox cannot write Go's checksum database); nested `nono run` and `gpg-agent` do not start inside nono.

## Status and next steps

Network, command and endpoint approval, commit signing and single-branch fast-forward push review are implemented. Use `make test-push` and `make test-commit` to check each mediated flow with isolated profiles, a disposable repository and real nono.

Next, in order:
1. **Distribution.** The tag workflow builds the ad hoc-signed universal app and publishes its Sigstore-signed provenance. The first GitHub release still needs live verification. The pack lives in `osmman/nono-packs` and has its own publication and signed registry pull checks. Run `make dist-check` for the app and `make test-pack` for the pack.
2. **GPG.** After distribution, the owner intends to drop per-signature pinentry once the app is the working review gate. When that happens, also remove the agent session's direct gpg-agent grant so the mediated commit is the only signing path. Preserve global GPG settings.
