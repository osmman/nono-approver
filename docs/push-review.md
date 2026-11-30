# Git push review

In a session with push review enabled, use an ordinary `git push`. For example, `git push origin feature:main` asks to advance the existing `main` branch on `origin` to the tip of `feature`. A plain `git push` also works when the configured upstream identifies one branch.

The window shows the resolved destination, source worktree and branch, current remote tip, proposed tip and every outgoing commit ID and subject. **Allow once** authorizes that update. **Deny**, closing the window or a timeout stops it. If either end changes during review, run the push again to review the new update. An already up-to-date branch needs no approval.

## How it works

nono routes the push to the existing app executable inside the command sandbox. Git contacts the destination to read the current branch tip before opening the review. The host app reads and verifies the outgoing commit objects, then rechecks the source branch before granting approval over its private socket. The sender rechecks the configured destination and pushes the reviewed commit ID with an explicit lease on the destination ref. Git's receiver checks the old tip when updating the branch.

## Try it locally

Run `make test-push` on the Mac. It creates its own nono profile, socket, repository and local bare remote and scripts the review decisions.

For an interactive trial, build and start the app and choose a disposable bare repository with an existing branch. In a copy of the example profile, replace both occurrences of `/absolute/path/to/remote.git` with that repository's physical path. If the bundle is outside `/Applications`, update its path in the command and the read grant. Keep the profile outside the checkout. Start nono with that profile, then push from the checkout. [Local example profile](../examples/push-review.json)

For an SSH remote, use the same push intercept with your existing nono Git-to-SSH policy. Remove the local bare repository grants. Allow `git` to call `ssh` through `can_use` and grant the SSH child its network access, trusted host keys and authentication. The test exercises this with a loopback SSH server and throwaway keys. [nono chained tools](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/cli/features/tool-sandbox.mdx#chained-tools) · [SSH integration test](../e2e/ssh_test.go)

## Supported pushes

- One existing branch on one configured remote, using SSH or a local bare repository. SSH uses the command sandbox's SSH configuration, known hosts and credentials.
- SHA-1 repositories with a linear outgoing range of up to 128 commits and 64 KiB of displayed history. The remote tip must be available locally. Fetch before retrying if the approver cannot verify the range.
- Force, delete, create, mirror, multi-ref and tag updates are refused, as are outgoing merges, active pre-push hooks (including Git LFS), custom transport commands and automatic tag or submodule pushes.
- HTTPS is deferred. Some HTTP servers use Git's WebDAV fallback, which omits the expected-tip lease. [Git HTTP transport implementation](https://github.com/git/git/blob/v2.54.0/remote-curl.c)

The review applies to the mediated command. Keep the app, its socket directory, SSH configuration and the profile outside all session write grants. Other clients or sessions with independent push credentials can still update the remote. The isolated sender leaves local remote-tracking branches to the next fetch.
