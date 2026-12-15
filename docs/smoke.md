# Smoke test

`make e2e` exercises the real handlers with scripted decisions. Use this procedure to check the menu, window and Notification Center on a logged-in Mac.

## Isolated UI checks

Run `make test-ui` for automated keyboard and notification checks. The **Nono Approver UI Tests** app uses a separate bundle identity and synthetic requests. It opens no approval sockets and needs no nono profile.

Run `make test-ui-banner` to check a real banner. Grant macOS notification permission for the test app if prompted, then click **Approval requested**. If the banner disappears, click the date and time in the menu bar and select the same notification within three minutes. The matching sample review should open.

Run `make test-ui-manual` to try sample reviews from the shield menu. For stale-banner handling, enable **Use notifications**, start a sample, leave its banner alone, deny the sample through **Review request…**, then start another. The first banner should be withdrawn and any late click on it should leave the new review untouched.

## Production app

Requires macOS, nono 0.82 or later, and a build from `make app`. Run everything from the checkout in a terminal outside nono.

## Setup

1. Start the app with `open "build/Nono Approver.app"`. The menu bar shows an outline shield and the menu reports **No pending request**.
2. Create a test profile in the ignored `build/` directory:

   ```sh
   cp examples/approval-smoke.json build/approval-smoke.json
   ```

   In `build/approval-smoke.json`, replace every occurrence of `/Users/ACCOUNT` with your login home. The two webhook URLs and the filesystem deny rule must point to the same private directory.
3. Validate it: `nono profile validate --strict build/approval-smoke.json`

## Checks

Network request:

```sh
nono run --profile build/approval-smoke.json --allow-cwd -- sh -c 'curl -fsSI https://example.com/ && curl -fsSI https://example.com/'
```

Command request (the profile asks only about `git --version` and denies every other Git command):

```sh
nono run --profile build/approval-smoke.json --allow-cwd -- sh -c 'git --version'
```

| Check | Pass condition |
|---|---|
| Pending review | The shield fills. The window opens by default, and **Review request…** brings it forward. |
| Use notifications | Turn on **Use notifications** and grant macOS permission. With another app in front, a silent banner appears. Click it to open the pending review. When alerts are unavailable, the window opens. |
| Allow once | The command succeeds. Running it again asks again. |
| Allow for run | In the network check, review `example.com` on port `443`, select **This run**, then **Allow for run**. Both connections succeed after one prompt. Start the check again and the first connection asks again with **Once** selected. |
| Deny for run | In the network check, select **This run**, then **Deny for run**. Both connections fail after one prompt. Start the check again and the first connection asks again. |
| Waiting requests | Start a second review while one is open. Select it in the sidebar. The preview has no decision buttons. Escape returns to the active review. |
| Activity and About | Check that Activity shows decisions without request contents. About shows the version, build and source. **Check for Updates…** shows the result without installing anything. |
| Deny, Escape or close window | The command fails and the app keeps running. |
| Return key | Does not approve. |
| Timeout | Leave the dialog for 30 seconds: the command fails, and a late click does nothing. |
| Quit app | A pending request fails. New requests that need a decision fail while the app is stopped. Previously granted host and port pairs remain available in the same run until its proxy exits. |
| Two sessions | Start a request in each of two `nono run` sessions; each gets only its own decision. |

Apple Git may warn that it cannot write its `xcrun` cache. That is harmless if the version prints.
