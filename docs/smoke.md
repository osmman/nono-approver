# Smoke test

`make e2e` automates everything here except the dialog itself. Run this manual test to check the window: buttons, Escape, Return and closing.

Requires macOS, nono 0.82 or later, and a build from `make app`. Run everything from the checkout in a terminal outside nono.

## Setup

1. Start the app: `open "build/Nono Approver.app"`. A **nono** item appears in the menu bar.
2. Create a test profile in the ignored `build/` directory:

   ```sh
   cp examples/approval-smoke.json build/approval-smoke.json
   ```

   In `build/approval-smoke.json`, replace `ACCOUNT` in both `url` values with your user name; the URL must be a literal absolute path. To test with your usual agent profile, set `extends` to it. A profile that allows every host (`"allow_domain": ["*"]`) never asks about network access.
3. Validate it: `nono profile validate --strict build/approval-smoke.json`

## Checks

Network request:

```sh
nono run --profile build/approval-smoke.json --allow-cwd -- curl -fsSI https://example.com/
```

Command request (the profile asks only about `git --version` and denies every other Git command):

```sh
nono run --profile build/approval-smoke.json --allow-cwd -- sh -c 'git --version'
```

| Check | Pass condition |
|---|---|
| Allow once | The command succeeds. Running it again asks again. |
| Deny, Escape or close window | The command fails and the app keeps running. |
| Return key | Does not approve. |
| Timeout | Leave the dialog for 30 seconds: the command fails, and a late click does nothing. |
| Quit app | A pending request fails. With the app stopped, requests fail instead of falling back to the terminal. |
| Two sessions | Start a request in each of two `nono run` sessions; each gets only its own decision. |

Apple Git may warn that it cannot write its `xcrun` cache. That is harmless if the version prints.
