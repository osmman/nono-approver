//go:build e2e

// Endpoint approval against the real nono CLI: an allow_domain entry with an
// endpoint_policy lets reads through and sends every other method to the same
// webhook as network and command reviews. Run outside nono with `make e2e`;
// needs internet.
package e2e

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// addEndpointPolicy rewrites the smoke profile to statically allow
// example.com with GET and HEAD only; every other method asks. The git
// command policy is dropped so endpoint requests are answered by the
// network approval backend, like the GitHub credential route.
func addEndpointPolicy(t *testing.T, a *approver) {
	t.Helper()
	raw, err := os.ReadFile(a.profile)
	if err != nil {
		t.Fatal(err)
	}
	var profile map[string]any
	if err := json.Unmarshal(raw, &profile); err != nil {
		t.Fatal(err)
	}
	delete(profile, "command_policies")
	profile["network"].(map[string]any)["allow_domain"] = []any{map[string]any{
		"domain": "example.com",
		"endpoint_policy": map[string]any{
			"allow": []any{
				map[string]any{"method": "GET", "path": "/**"},
				map[string]any{"method": "HEAD", "path": "/**"},
			},
			"default": map[string]any{"decision": "approve"},
		},
	}}
	out, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.profile, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

// post prints the HTTP status code, so a forwarded request (example.com
// answers 405) is distinct from a proxy refusal (403).
const post = `curl -sS -o /dev/null --max-time 45 -X POST -w '%{http_code}' https://example.com/submit`

func TestEndpointApprovalGatesNonReadRequests(t *testing.T) {
	a := start(t, 30, allow)
	addEndpointPolicy(t, a)

	// Reads flow through the allow rule without a prompt.
	if out, err := a.run(t, fetch()); err != nil {
		t.Fatalf("allowed GET failed: %v\n%s", err, out)
	}
	if n := len(a.requests()); n != 0 {
		t.Fatalf("GET asked for approval %d times; the allow rule should cover it", n)
	}

	// A write asks, and Allow once forwards exactly that request.
	if out, err := a.run(t, post); err != nil {
		t.Fatalf("approved POST failed: %v\n%s", err, out)
	}
	asked := a.requests()
	if len(asked) != 1 {
		t.Fatalf("got %d approval requests, want 1", len(asked))
	}
	for _, want := range []string{
		`Method: "POST"`,
		`Path: "/submit"`,
		`Upstream: "https://example.com"`,
		`Credential route: (none)`,
	} {
		if !strings.Contains(asked[0], want) {
			t.Fatalf("dialog does not show %s:\n%s", want, asked[0])
		}
	}

	// Allow once is one-shot: every POST asks again, in the same session.
	if out, err := a.run(t, post+" && "+post); err != nil {
		t.Fatalf("approved POSTs failed: %v\n%s", err, out)
	}
	if got := len(a.requests()); got != 3 {
		t.Fatalf("got %d approval requests after three POSTs, want one per request", got)
	}

	// Deny refuses the request instead of forwarding it.
	d := start(t, 30, deny)
	addEndpointPolicy(t, d)
	if out, err := d.run(t, post); !strings.Contains(out, "403") {
		t.Fatalf("denied POST was forwarded (status %q, err %v):\n%s", out, err, out)
	}
}
