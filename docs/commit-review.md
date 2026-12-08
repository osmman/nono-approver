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

It shows the requested key, worktree, branch, author, the complete message and the list of changed files with their modes, all computed from Git objects, not from the working tree. The diff itself opens in your [configured external viewer](#external-diff-viewer); without one, the review shows the file list only. Leading and trailing spaces in the message are underlined with dots so edge whitespace cannot hide. **Allow once** lets GPG sign; your usual pinentry still applies. **Deny**, Escape, closing the window or a 30-minute timeout fails the commit. Every attempt asks again.

Refused without a dialog: merges, amends, detached HEAD, SHA-256 repositories, binary files, symlink or submodule changes, and commits over the size limits (128 KiB of commit data, 1 MiB per file, 256 changed files, 2 MiB of diff). The reason is printed in the app's log.

## External diff viewer

The diff is not rendered in the dialog; it opens in one external tool of your choice. Create `~/.nono-approver/config.json`:

```json
{
  "diff_viewer": {
    "label": "FileMerge",
    "command": ["/usr/bin/opendiff", "{before}", "{after}"]
  }
}
```

The command runs without a shell. `{before}` and `{after}` are replaced with two directories the app materializes from the same hash-verified Git objects the file list comes from: `before/` holds the parent's files and `after/` the commit's, at their repository paths with the executable bit preserved, so directory-comparing tools show the whole commit at once. Omit both placeholders and the two directories are appended as the last arguments. `label` is optional and names the button; the default is the executable's name. Remove the file (or the `diff_viewer` key) and reviews show the file list only.

Tools that compare two directories:

| Tool | Command |
|---|---|
| FileMerge (ships with the Xcode command-line tools) | `["/usr/bin/opendiff", "{before}", "{after}"]` |
| Kaleidoscope | `["/usr/local/bin/ksdiff", "{before}", "{after}"]` |
| JetBrains IDEs (Tools → Create Command-line Launcher first) | `["/usr/local/bin/idea", "diff", "{before}", "{after}"]` |
| Beyond Compare | `["/Applications/Beyond Compare.app/Contents/MacOS/bcompare", "{before}", "{after}"]` |
| Araxis Merge | `["/Applications/Araxis Merge.app/Contents/Utilities/compare", "{before}", "{after}"]` |

Stock VS Code cannot compare two directories; use the embedded diff or one of the tools above.

Know what you are trusting:

- The viewer runs outside the app with your privileges, like pinentry. Pick tools you trust. It only ever receives the verified snapshots from the app's private directory, never your worktree.
- Opening the viewer is never a decision. The dialog stays open; **Deny**, Escape, closing the window and the 30-minute timeout still fail the commit. A viewer left open after the review changes nothing.
- The app deletes both directories when the review finishes, and sweeps leftovers from a crash at startup.

## Limits

- The signer only applies when Git uses it. Anything that can choose another signing program or reach your GPG agent directly can sign without review; keep pinentry enabled.
- `gpg.openpgp.program` also receives verification calls (`git verify-commit`, `git log --show-signature`), which the signer refuses; pass `-c gpg.openpgp.program=gpg` when verifying.
- If you drop per-signature pinentry as the second check, also remove the agent session's direct GPG-agent access, so the mediated commit becomes the only signing path.
- GPG runs with the caller's environment, so the caller decides which GPG configuration and agent sign. That can change who signs or block signing, never what is signed.
- It does not prevent unsigned commits.
