# First real approval (macOS, nono 0.82.0)

Use two disposable sessions on the host Mac. Start the reviewed app **outside nono**, from a location neither harness can modify. The app owns `~/.nono-approver/approval.sock`. Never grant the child a socket, bind or write permission there. These checks exercise HTTPS CONNECT and exactly `git --version`; the test profile denies other Git invocations and is unsuitable for daily work.

## Prepare the two profiles

From the checkout in a **host terminal**, with `jq` and the existing `opencode-local` and `claude-code-local` profiles installed:

```sh
smoke=$(mktemp -d "$HOME/.nono-approver-smoke.XXXXXX")
mkdir "$smoke/work"
for base in opencode-local claude-code-local; do
  jq --arg base "$base" --arg url "unix://$HOME/.nono-approver/approval.sock" \
    '.extends=$base | (.network.approval_backends.dialog.url, .command_policies.approval_backends.dialog.url)=$url' \
    examples/approval-smoke.json > "$smoke/$base-approval.json"
  nono profile validate --strict "$smoke/$base-approval.json" || break
done
printf 'Smoke directory: %s\n' "$smoke"
```

Proceed only if both validate. The shell supplies the actual absolute path, e.g. `unix:///Users/alice/.nono-approver/approval.sock`; do not write `$HOME` or `~` in the JSON URL. The generated files extend the respective **local** profile. A `*-web` base inherits `allow_domain: ["*"]`: static grants bypass the dialog, and adding a child backend does not subtract the wildcard. Existing explicit denials stay denied. Do not add `--allow-net`, `--block-net` or a host grant for the probe. The proxy must handle the CONNECT itself, not forward it to an enterprise upstream.

For the first click-through, before starting either harness:

```sh
cd "$smoke/work"
nono run --profile "$smoke/opencode-local-approval.json" --allow-cwd -- \
  /usr/bin/curl -q -fsSI --max-time 45 https://example.com/
```

Choose **Deny** and confirm curl fails. Repeat and choose **Allow once**: curl should now print HTTP response headers. These two runs check the host app and proxy; continue below to check the harnesses.

In each host terminal, set `smoke` to the same printed absolute directory and `cd "$smoke/work"`. Check the appropriate profile before launch (substitute `claude-code-local` in the second terminal):

```sh
p="$smoke/opencode-local-approval.json"
nono why --profile "$p" --command git -- --version  # APPROVAL REQUIRED, backend dialog
nono why --profile "$p" --command git -- status     # DENIED (diagnostic only)
```

Inspect the real launcher in each terminal: `type sn-opencode` or `type sn-claude` (`functions sn-opencode` / `functions sn-claude` for zsh functions). Copy its expanded launch command into that terminal for this run. **On the `nono run` portion**, replace the original `--profile`/`-p` value with `"$smoke/opencode-local-approval.json"` or `"$smoke/claude-code-local-approval.json"` respectively, and include `--allow-cwd`. Keep the existing `gpgconf --launch gpg-agent` prefix, `--log-file` and its destination, harness flags and OpenCode's `--standalone`. Run from `work`, never the directory containing the profiles. No alias edit or extra argument to `sn-*` is needed. The enclosing shim needs `workdir.access: "read"` **and** `--allow-cwd`; delegated Git separately needs `fs_read: ["."]`. Do not grant the parent or add a write grant.

## Probe and expected outcomes

In **each harness**, ask its shell tool to run the following **one at a time, literally, with no retry or wrapper**. For curl, allow at least 50 seconds on the harness tool. Answer any harness-native tool prompt separately. The approval decision belongs in the Mac app, never the TUI.

```sh
curl -q -fsSI --max-time 45 https://example.com/
git --version
```

Use an unlisted public HTTPS host; `example.com` is the suggested first probe. No credentials, redirects or alternate proxy settings are needed. If the connection succeeds without a dialog, the test failed: check which profile actually launched and its inherited allowlist. A static `nono why --host` result is not a runtime approval test.

The delegated `git --version` probe ignores the user's global Git config. Apple Git may warn that it cannot write the `xcrun` cache; a printed version and exit status 0 mean the probe passed. No cache write grant is needed.

| Check | Action and pass condition |
|---|---|
| Allow once | Network dialog identifies the harness session, `example.com`, port 443 and protocol. Allow once: curl returns successful HTTP headers. Repeat the command: a **new** approval is required. For Git, verify `git` and the separately displayed `--version` argument; allow and see the version. |
| Deny / close | Run each probe again and deny. Both fail; no version or successful remote response. Repeat, closing the panel instead of approving; this also must not grant. |
| Escape regression | With `git --version` waiting, press Escape: nono must report a denial, not a disconnected peer. Run it again: a fresh dialog must appear. Return and keypad Enter must not approve; click **Allow once** and verify the version prints. |
| Deadline | Leave a request untouched past the configured 30 seconds. It fails without running the command or opening the tunnel; a late click must not authorize it or the next request. |
| Missing app / quit | Quit the app with a decision pending: the caller fails. With the app still stopped, run each probe again: both fail without a terminal approval fallback. Relaunch and confirm a fresh request requires a fresh decision. |
| Two sessions | With both harnesses running, request curl in one and Git in the other before answering either. Deny curl and allow Git; verify failure and version output in the **correct terminals**. Swap the requesting harnesses and decisions. Queued requests may appear one at a time; identify each by its session and details before answering. |
| Keyboard and accessibility | While typing in the harness, trigger a request from the other session. Return must not accidentally approve the new popup. Deliberately focus the window; select and copy displayed text, scroll when it overflows, and reach both actions by keyboard (enable macOS Keyboard Navigation if needed). With VoiceOver on (`⌘F5`), navigate/read the request and named buttons, then activate Deny. Verify the waiting caller fails. |

For each case, check both TUIs remain usable and receive no app prompt, decision text or simulated keystrokes. Ordinary command output, a nonzero exit and the harness's own permission UI are expected. Record actual results on the host; schema validation alone cannot verify the dialog, launcher integration or VoiceOver. End both smoke sessions before returning to the unchanged launchers.

References (pinned): [webhook transport, proxy behavior and single-use scope](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/protocols/approval-webhook-v1.md), [profile inheritance and merge](https://github.com/nolabs-ai/nono/blob/v0.82.0/crates/nono-cli/src/profile/mod.rs), [argv matching and delegated sandbox](https://github.com/nolabs-ai/nono/blob/v0.82.0/crates/nono-cli/src/command_policy.rs).
