# AGENTS.md

Guide for AI coding sessions working on this repository. Read it before changing anything. User-facing docs are [README.md](README.md), [docs/smoke.md](docs/smoke.md) and [docs/commit-review.md](docs/commit-review.md); this file explains why the code is the way it is and how to work here.

## Purpose

Developers run AI coding agents inside [nono](https://github.com/nolabs-ai/nono), a macOS/Linux sandbox. When the agent needs something the profile does not grant (an unlisted HTTPS host, a mediated command, signing a commit), a human must decide. nono's own terminal prompt collides with the agent's TUI. This app moves that decision into a native macOS window outside the sandbox.

Hard requirements from the owner:
- Native macOS UI in Go (readable to the owner); no Python, npm or webview.
- Only **Allow once** / **Deny**. Closing, Escape, timeout, disconnect or app exit never grants. Return never approves.
- Two agent sessions must never receive each other's decision.
- For Git commits, show exactly what will be signed and sign exactly that.

## Layout

| Path | What it does |
|---|---|
| `main_darwin.go` | Opens both sockets, serves them, runs the AppKit loop. |
| `internal/ui` | Native AppKit dialog via `github.com/tmc/apple`. `Review` serializes dialogs and fails closed. |
| `internal/webhook` | nono [approval webhook v1](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/protocols/approval-webhook-v1.md) (unsigned): network and command requests, queue, deadlines. |
| `internal/socket` | Private `~/.nono-approver/` (0700), sockets (0600), stale-socket replacement, account home lookup. |
| `internal/commitreview` | `POST /commit-review`: parses Git's unsigned commit, reads refs and hash-verified objects without running repo code, renders message and diff, rechecks branch after the dialog. |
| `cmd/nono-commit-signer` | Git `gpg.openpgp.program`: sends the exact bytes for review, then runs GPG on those bytes. |
| `e2e/uitest/` | With the `uitest` build tag, a separate test app exercises the production review window and notification callbacks with synthetic requests. |
| `e2e/` | Build tag `e2e`: real nono CLI, Git and GPG against the real handlers; only the dialog is scripted. |
| `examples/approval-smoke.json` | Minimal nono profile (extends built-in `default`) that routes approvals to the app. |

Sockets: `approval.sock` for nono, `commit.sock` for the signer. Both live in the login account's home (looked up from the OS, not `$HOME`, so the signer cannot be pointed elsewhere by its caller).

## Key decisions and why

- **Unix socket, not TCP.** A sandboxed process could take over a loopback port; it cannot replace a socket in a directory it cannot write. nono refuses to start if the sandbox can write the socket path.
- **Commit review happens at signing time, through `gpg.openpgp.program`.** The nono command webhook only sends the command and arguments, so a preview built from `git diff --cached` can change while the dialog is open. nono "hooks" only run before/after a whole session. Git's signing program is the one place that receives the final commit bytes, so the signer reviews those bytes and GPG signs the same buffer.
- **Diffs come from verified Git objects.** Objects are copied into a private scratch directory under `~/.nono-approver` and checked by hash; stock `/usr/bin/git` runs with no repo config, hooks, filters, attributes, alternates or replace refs. Earlier the scratch files lived in `$TMPDIR`, which the sandbox can write; a reviewer found the diff could be swapped there.
- **No per-repo registration and no history tracking.** An earlier version pinned one worktree per launch and tracked approved history; every reset, branch switch or retry needed a restart. The owner rejected it as too fragile. Now every attempt is a new dialog and the worktree comes from the signer's working directory (it only selects where verified objects are read and which branch is shown).
- **Escape is the Deny button's native key equivalent.** A Go-backed `NSEvent` local key monitor (DarwinKit block via libffi) crashed the app with SIGSEGV on Escape. Avoid Go callbacks from event monitors; prefer AppKit's own key handling. Allow refuses activation from any key except Space.
- **e2e drives the nono CLI.** `nono-go` is archived and only wraps the core sandbox, not the proxy, webhooks or command policies.
- **e2e must never hang.** nono opens an interactive "Review denied paths" screen after runs. Every child process runs in its own session with no terminal, empty stdin, a hard deadline that kills its process group, and `WaitDelay`; the suite has `-timeout 5m`.

## Known limits (do not claim more)

- macOS nono 0.82 lets sandboxed processes connect to any Unix socket by default. An agent can send requests to both sockets; it cannot answer them. The real protection is that the sandbox cannot write `~/.nono-approver`.
- The signer is opt-in. Anything that can choose another signing program or reach the GPG agent directly can sign without review. Keep per-signature pinentry.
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
| Packaged UI tests | `make test-ui` | Checks the menu, keyboard and notification callbacks. `make test-ui-banner` checks a real Notification Center click in a logged-in macOS session. |
| Manual | [docs/smoke.md](docs/smoke.md) | Only the window itself: buttons, Escape, Return, closing. |

Sandbox gotchas: new Go modules must be downloaded on the host first (the sandbox cannot write Go's checksum database); nested `nono run` and `gpg-agent` do not start inside nono.

## Status and next steps

Done: network and command approval (verified live in two concurrent agent sessions, including timeout, quit and Escape) and commit signing review. The macOS arm64 host baseline passed all 11 e2e cases with nono 0.82.0, including four real Git/GPG cases.

Next, in order:
1. **Push review**: one named fast-forward ref update, bound to the destination, the exact source commit and the expected remote tip; ask again or deny if they change. Test against a local bare remote. Defer force, delete, mirror and multi-ref pushes.
2. **Distribution**: signed, notarized `.app` plus a public nono pack (`osmman/nono-approver`) with the policy, composed with `--extends`. Investigate whether `nono pull` can deliver the app and how a shared profile can reference the per-user absolute socket path (whether nono expands `$HOME` in webhook URLs is untested; test it on two accounts instead of assuming).
3. **GPG**: only after the above, consider whether pinentry is still needed as a second human check. Do not weaken global GPG settings.
