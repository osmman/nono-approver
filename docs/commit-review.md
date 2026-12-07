# Commit signing review

Git builds the final commit, then hands it to its signing program. `nono-commit-signer` is that program: it sends the exact bytes to the app and runs GPG only after **Allow once**. GPG signs those same bytes, so the commit you approved is the commit that gets signed, even if files or the message change while the dialog is open.

## Setup

Build and start the app (see the [README](../README.md)), then point Git at the signer, per repository or globally:

```sh
git config gpg.format openpgp
git config gpg.openpgp.program "/path/to/Nono Approver.app/Contents/MacOS/nono-commit-signer"
```

Commit as usual with `git commit -S` (or `commit.gpgSign true`).

### Sandboxed agent sessions

A nono session that denies the agent access to `~/.nono-approver`, as the example profiles do, also blocks the signer Git launches inside that sandbox: every `git commit -S` from the agent fails closed with `connect: operation not permitted` and no commit is created. Route the commit through a mediated Git command instead, like [push review](push-review.md) does. The agent session keeps the deny rule and can never reach the socket itself; only the mediated command's sandbox receives:

- a connect-only `local-socket` credential for `~/.nono-approver/commit.sock`, so the signer Git launches there can ask for a review;
- repository write access, read access to the app bundle (the signer binary), and your existing sandboxed GPG setup: a GPG home holding only the public key with `no-autostart` and an `S.gpg-agent` redirect to the granted agent socket.

[Local example profile](../examples/commit-review.json). The example's sandbox GPG home is `$HOME/.config/nono/gnupg-sandbox` and its agent socket is `~/.gnupg/S.gpg-agent.extra`; adapt both to your Git layer. It also lists the gpg binary and its shared libraries for Homebrew on Apple silicon; adapt them to your installation. `make test-commit` checks the flow with the real nono CLI, real Git and real GPG; only the dialog is scripted.

The mediated commit grants no shell, so a commit hook or an editor (`git commit` without `-m`) fails closed, as does every form the review refuses.

## The dialog

It shows the requested key, worktree, branch, author, the complete message and a per-file diff computed from Git objects, not from the working tree. **Allow once** lets GPG sign; your usual pinentry still applies. **Deny**, Escape, closing the window or a 2-minute timeout fails the commit. Every attempt asks again.

Refused without a dialog: merges, amends, detached HEAD, SHA-256 repositories, binary files, symlink or submodule changes, and commits over the size limits (128 KiB of commit data, 1 MiB per file, 256 changed files, 2 MiB of diff). The reason is printed in the app's log.

## Limits

- The signer only applies when Git uses it. Anything that can choose another signing program or reach your GPG agent directly can sign without review; keep pinentry enabled.
- `gpg.openpgp.program` also receives verification calls (`git verify-commit`, `git log --show-signature`), which the signer refuses; pass `-c gpg.openpgp.program=gpg` when verifying.
- If you drop per-signature pinentry as the second check, also remove the agent session's direct GPG-agent access, so the mediated commit becomes the only signing path.
- GPG runs with the caller's environment, so the caller decides which GPG configuration and agent sign. That can change who signs or block signing, never what is signed.
- It does not prevent unsigned commits.
