# Distribution

The macOS app and the nono policy pack are installed separately. The app displays reviews and serves the account's private sockets. The pack configures nono to send network approval requests to that account's app.

## Install a published release

Download `Nono-Approver-<tag>-macOS-universal.zip` and the matching `.zip.sigstore.json` bundle from the release page. Before extracting the ZIP, verify it with the GitHub CLI from the directory containing both files. Set `tag` to the release you downloaded, such as `v0.1.0` or `v0.1.0-rc.1`. [GitHub releases](https://github.com/osmman/nono-approver/releases)

```sh
tag=v0.1.0
zip="Nono-Approver-${tag}-macOS-universal.zip"
gh attestation verify "$zip" \
  --bundle "$zip.sigstore.json" \
  --repo osmman/nono-approver \
  --signer-workflow osmman/nono-approver/.github/workflows/release.yml \
  --source-ref "refs/tags/$tag" \
  --deny-self-hosted-runners
```

Proceed only if verification succeeds. The Sigstore-signed SLSA provenance binds the ZIP digest to the release workflow and tag. [GitHub CLI verification manual](https://cli.github.com/manual/gh_attestation_verify)

Extract the verified ZIP, move **Nono Approver.app** to `/Applications` and open it in your macOS login session. The shield appears in the menu bar. The app is ad hoc-signed and ships without Apple notarization, so Gatekeeper may block the downloaded copy even after successful provenance verification. You can [build from trusted source](#build-from-source) instead. If you trust the release and macOS offers an exception for this app, use **System Settings > Privacy & Security > Open Anyway** after trying to open it. Managed Macs may disallow this option. [Apple's Gatekeeper guidance](https://support.apple.com/en-us/102445)

## Build from source

Run `make app` on a Mac with Go 1.25+ and the Xcode Command Line Tools, from a trusted checkout outside nono that your agents cannot modify. Open `build/Nono Approver.app`.

To package the app and its Git signing helper for both Apple Silicon and Intel, run `make dist VERSION=0.1.0 BUILD_NUMBER=123`. It produces the ad hoc-signed `build/Nono-Approver.zip`. `make dist-check` rehearses the build, verifies the extracted archive and writes `build/Nono-Approver-local.zip`.

## Publish a release

The workflow runs when you push a new tag such as `v0.1.0` or `v0.1.0-rc.1`. Release candidates are marked as prereleases. GitHub builds the ZIP, creates a keyless Sigstore attestation and publishes both files after verification. A public repository can use GitHub Free for these attestations. No Apple Developer Program membership or Apple credentials are required. [GitHub artifact attestations](https://docs.github.com/en/actions/how-tos/secure-your-work/use-artifact-attestations/use-artifact-attestations)

Before the first release, enable release immutability and protect `v*` with two active tag rulesets. Restrict creation to the designated release maintainer in one ruleset, and restrict updates and deletions without bypasses in the other. Create the release tag on a reviewed commit already on `main`. [GitHub release immutability](https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/establish-provenance-and-integrity/prevent-release-changes) · [GitHub tag rulesets](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/creating-rulesets-for-a-repository)

## Install the nono pack

1. Once the pack has been published, run `nono pull osmman/nono-approver` as the same user with nono 0.82.0 or a compatible release. Run the pull with your normal login home.
2. Add `--extends osmman/nono-approver` to a session that uses your usual profile. For example, `nono run --profile default --extends osmman/nono-approver -- <command>`.

`nono pull` installs the policy in the nono package store. The CLI supports individual artifacts and declarative configuration changes. It has no app ZIP extraction or launch step. [nono pack installation](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/cli/features/managing-packs.mdx)

## How the socket is selected

The pack in `osmman/nono-packs` uses install-time wiring to expand `$HOME` in both the webhook URL and the filesystem deny rule. The rule blocks writes to the app's private directory and direct connections from the agent to the approval, commit and push sockets. The host supervisor sends requests to `approval.sock` outside the sandbox. Keep the installed pack, app and socket paths outside agent write grants. [Pack repository](https://github.com/osmman/nono-packs) · [nono Unix webhook protections](https://github.com/nolabs-ai/nono/blob/v0.82.0/docs/protocols/approval-webhook-v1.md#unix-socket-transport)

The pack supplies a default backend for network approvals. Command review is opt-in for profiles that already mediate commands. Add a webhook entry under that profile's `command_policies.approval_backends`, using the literal absolute URL of your `.nono-approver/approval.sock`. Select its name on the existing `approve` rules you want the app to handle. The example profile shows the full structure. Commit signing and push review have separate setup. [Command example](../examples/approval-smoke.json) · [Commit signing](commit-review.md) · [Push review](push-review.md)

## Verify the pack locally

With `nono-packs` checked out beside this repository, run `make test-pack` on the Mac. For another layout, set `PACK_DIR` to the checkout's `nono-approver` subdirectory. The tests use disposable homes, confirm that direct connections to all three live sockets are denied and exercise approval through the supervisor. Pack publication is managed in the separate repository.
