# Endpoint review

A nono credential route can carry an `endpoint_policy`: HTTP method and path rules evaluated by nono's proxy before a request leaves the sandbox. With an `approve` decision, the request pauses and the approval backend — this app — decides it. This turns a read-write API token into read-only-by-default access for the whole session: every process in the sandbox (the harness, `gh`, `curl`, anything) is gated at the same boundary, so no tool can route around it.

The GitHub example keeps the API token read-only and asks before anything else:

```json
"endpoint_policy": {
  "allow": [
    { "method": "GET", "path": "/**" },
    { "method": "HEAD", "path": "/**" }
  ],
  "default": { "decision": "approve" }
}
```

Reads (GET, HEAD) flow without a prompt. Every other method on `api.github.com` opens the review window. [Example profile](../examples/github-review.json)

## What the window shows

The window shows the method and destination assembled from the upstream and path supplied by nono, the rule that asked, route, credential route and request context. **Request details** reveals the original fields and request ID. For GitHub, the window labels the REST endpoint for creating a pull request and warns when a GraphQL operation is unknown. **Allow once** forwards that one request. **Deny**, Escape, closing the active review or a timeout refuses it. Endpoint approvals in the app are always one-shot. Malformed or unknown requests fail closed.

Endpoint requests are answered by the `network` approval backends (or `command_policies` backends when the profile declares them), so the same `approval.sock` wiring as network reviews is enough. No profile change beyond the `endpoint_policy` is needed.

## Limits

- The review shows the method and path, not the request body. Approving `POST /repos/o/r/pulls` authorizes whatever payload that request carries.
- Reads and writes that share one method and path cannot be told apart. GitHub's GraphQL endpoint (`POST /graphql`) carries queries and mutations alike, so it asks like a write. Add a `deny` rule for it if you would rather it fail than ask.
- Reads stay as broad as the token. The policy gates writes, not which repositories are visible.
- `git push` to `github.com` is a different host and a separate concern; use push review for that. [Git push review](push-review.md)

## Try it locally

`make e2e` exercises the endpoint approval against real nono: reads flow without a prompt, each POST asks once, and a denial refuses the request with 403.

For an interactive trial, build and start the app and add the example layer's `endpoint_policy` to the GitHub credential route in your own nono profile. Inside the session, `gh api user` works without a prompt; `gh api -X POST /repos/:owner/:repo/issues -f title=Hi` opens the review window.
