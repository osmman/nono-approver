# Commit signing review

Git builds the final commit, then hands it to its signing program. `nono-commit-signer` is that program: it sends the exact bytes to the app and runs GPG only after **Allow once**. GPG signs those same bytes, so the commit you approved is the commit that gets signed, even if files or the message change while the dialog is open.

## Setup

Build and start the app (see the [README](../README.md)), then point Git at the signer, per repository or globally:

```sh
git config gpg.format openpgp
git config gpg.openpgp.program "/path/to/Nono Approver.app/Contents/MacOS/nono-commit-signer"
```

Commit as usual with `git commit -S` (or `commit.gpgSign true`). The signing helper needs read access to the bundle and socket metadata and connect access to `~/.nono-approver/commit.sock`. If your profile denies the agent access to the socket directory, run the signer in a separately mediated Git command with those permissions. Keep the deny rule on the agent session.

## The dialog

It shows the requested key, worktree, branch, author, the complete message and a per-file diff computed from Git objects, not from the working tree. **Allow once** lets GPG sign; your usual pinentry still applies. **Deny**, Escape, closing the window or a 2-minute timeout fails the commit. Every attempt asks again.

Refused without a dialog: merges, amends, detached HEAD, SHA-256 repositories, binary files, symlink or submodule changes, and commits over the size limits (128 KiB of commit data, 1 MiB per file, 256 changed files, 2 MiB of diff). The reason is printed in the app's log.

## Limits

- The signer only applies when Git uses it. Anything that can choose another signing program or reach your GPG agent directly can sign without review; keep pinentry enabled.
- GPG runs with the caller's environment, so the caller decides which GPG configuration and agent sign. That can change who signs or block signing, never what is signed.
- It does not prevent unsigned commits.
