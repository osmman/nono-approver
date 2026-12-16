package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/osmman/nono-approver/internal/review"
)

func TestNetworkRenderingEscapesUntrustedText(t *testing.T) {
	const body = `{
		"backend":"review",
		"request":{
			"capability_type":"network","request_id":"r-1","session_id":"work\u202eevil",
			"reason":"new host\n\u001b[31m","child_pid":0,
			"host":"example.test","port":443,"protocol":"tcp",
			"resolved_ips":["192.0.2.1\u202e"],"future_request_field":{"ignored":true}
		},
		"future_field":{"ignored":true}
	}`
	called := false
	h := Handler(func(_ context.Context, prompt review.Prompt) review.Decision {
		details := prompt.Details()
		called = true
		if prompt.Kind != review.Network {
			t.Errorf("kind = %q", prompt.Kind)
		}
		for _, want := range []string{
			`Session: "work\u202eevil"`,
			`Reason: "new host\n\x1b[31m"`,
			`Host: "example.test"`,
			`Port: 443`,
			`Protocol: "tcp"`,
			`Resolved addresses: "192.0.2.1\u202e"`,
		} {
			if !strings.Contains(details, want) {
				t.Errorf("details missing %q: %s", want, details)
			}
		}
		return review.AllowOnce
	})
	rec := serve(h, body, "30")
	if !called {
		t.Fatal("review callback was not called")
	}
	assertDecision(t, rec, "granted")
}

func TestRunDecisionsAreExclusiveToNetworkReviews(t *testing.T) {
	network := networkBody(`"host":"example.test","port":443,"protocol":"tcp"`)
	endpoint := endpointBody(`"route_id":"github","credential_route":null,"upstream":"api.github.com","method":"POST","path":"/graphql","rule_label":"endpoint_policy.default[POST /graphql]"`)
	for _, tc := range []struct {
		name     string
		body     string
		decision review.Decision
		want     string
	}{
		{"network", network, review.AllowForRun, "allow_session"},
		{"network denial", network, review.DenyForRun, "deny_session"},
		{"command", commandBody("git"), review.AllowForRun, "denied"},
		{"command denial", commandBody("git"), review.DenyForRun, "denied"},
		{"endpoint", endpoint, review.AllowForRun, "denied"},
		{"endpoint denial", endpoint, review.DenyForRun, "denied"},
		{"unknown decision", network, review.Decision(255), "denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := Handler(func(context.Context, review.Prompt) review.Decision { return tc.decision })
			assertDecision(t, serve(h, tc.body, "30"), tc.want)
		})
	}
}

func TestLiteralNetworkAndCommandArgumentsAreDisplayedSeparately(t *testing.T) {
	t.Run("literal host without resolved addresses", func(t *testing.T) {
		body := networkBody(`"host":"192.0.2.5\u202e","port":8443,"protocol":"tcp\n"`)
		h := Handler(func(_ context.Context, prompt review.Prompt) review.Decision {
			if prompt.Summary != `Connect to "192.0.2.5\u202e" on port 8443?` {
				t.Errorf("summary = %q", prompt.Summary)
			}
			want := []review.Field{
				{Label: "Host", Value: `"192.0.2.5\u202e"`},
				{Label: "Port", Value: "8443"},
				{Label: "Protocol", Value: `"tcp\n"`},
			}
			if len(prompt.Sections) != 2 || prompt.Sections[0].Title != "Connection" ||
				!slices.Equal(prompt.Sections[0].Fields, want) || prompt.Sections[1].Title != "Request context" {
				t.Errorf("unexpected sections: %+v", prompt.Sections)
			}
			return review.Deny
		})
		assertDecision(t, serve(h, body, "30"), "denied")
	})
	t.Run("command", func(t *testing.T) {
		body := `{"backend":"review","request":{"capability_type":"command","request_id":"r","session_id":"s","reason":null,"child_pid":24,"command":"git\ncommit","args":["--message","-m\u001b[0m",""],"caller":"agent","intercept_rule":"safe-git"},"unknown":1}`
		h := Handler(func(_ context.Context, prompt review.Prompt) review.Decision {
			if prompt.Kind != review.Command || prompt.Summary != `Run "git\ncommit"?` {
				t.Errorf("kind = %q, summary = %q", prompt.Kind, prompt.Summary)
			}
			command := []review.Field{
				{Label: "Executable", Value: `"git\ncommit"`},
				{Label: "Argument 1", Value: `"--message"`},
				{Label: "Argument 2", Value: `"-m\x1b[0m"`},
				{Label: "Argument 3", Value: `""`},
			}
			wantContext := []review.Field{
				{Label: "Session", Value: `"s"`},
				{Label: "Request ID", Value: `"r"`},
				{Label: "Child PID", Value: "24"},
				{Label: "Caller", Value: `"agent"`},
				{Label: "Intercept rule", Value: `"safe-git"`},
			}
			if len(prompt.Sections) != 2 || prompt.Sections[0].Title != "Command" ||
				!slices.Equal(prompt.Sections[0].Fields, command) || prompt.Sections[1].Title != "Request context" ||
				!slices.Equal(prompt.Sections[1].Fields, wantContext) {
				t.Errorf("unexpected sections: %+v", prompt.Sections)
			}
			return review.AllowOnce
		})
		assertDecision(t, serve(h, body, "30"), "granted")
	})
	t.Run("command without arguments", func(t *testing.T) {
		h := Handler(func(_ context.Context, prompt review.Prompt) review.Decision {
			want := []review.Field{{Label: "Executable", Value: `"git"`}, {Label: "Arguments", Value: "(none)"}}
			if len(prompt.Sections) != 2 || !slices.Equal(prompt.Sections[0].Fields, want) {
				t.Errorf("unexpected sections: %+v", prompt.Sections)
			}
			return review.AllowOnce
		})
		assertDecision(t, serve(h, commandBody("git"), "30"), "granted")
	})
}

func TestEndpointRequestRendering(t *testing.T) {
	t.Run("escapes untrusted text", func(t *testing.T) {
		body := endpointBody(`"route_id":"github","credential_route":"github","upstream":"https://api.github.com\u202e","method":"POST\n","path":"/repos/o\u202e/r/pulls","rule_label":"endpoint_policy.default[POST /repos/o\u202e/r/pulls]","future_field":{"ignored":true}`)
		h := Handler(func(_ context.Context, prompt review.Prompt) review.Decision {
			if prompt.Kind != review.Endpoint {
				t.Errorf("kind = %q", prompt.Kind)
			}
			if prompt.Summary != `Send "POST\n /repos/o\u202e/r/pulls" to "https://api.github.com\u202e"?` {
				t.Errorf("summary = %q", prompt.Summary)
			}
			request := []review.Field{
				{Label: "Method", Value: `"POST\n"`},
				{Label: "Path", Value: `"/repos/o\u202e/r/pulls"`},
				{Label: "Upstream", Value: `"https://api.github.com\u202e"`},
				{Label: "Rule", Value: `"endpoint_policy.default[POST /repos/o\u202e/r/pulls]"`},
				{Label: "Route", Value: `"github"`},
				{Label: "Credential route", Value: `"github"`},
			}
			wantContext := []review.Field{
				{Label: "Session", Value: `"s"`},
				{Label: "Request ID", Value: `"r"`},
				{Label: "Child PID", Value: "0"},
			}
			if len(prompt.Sections) != 2 || prompt.Sections[0].Title != "Request" ||
				!slices.Equal(prompt.Sections[0].Fields, request) || prompt.Sections[1].Title != "Request context" ||
				!slices.Equal(prompt.Sections[1].Fields, wantContext) {
				t.Errorf("unexpected sections: %+v", prompt.Sections)
			}
			return review.AllowOnce
		})
		assertDecision(t, serve(h, body, "30"), "granted")
	})
	t.Run("optional fields", func(t *testing.T) {
		body := endpointBody(`"route_id":"_ep_example.test","credential_route":null,"upstream":"https://example.test","method":"POST","path":"/items","rule_label":"endpoint_policy.approve[POST /**]","operation":"DescribeThings"`)
		h := Handler(func(_ context.Context, prompt review.Prompt) review.Decision {
			request := []review.Field{
				{Label: "Method", Value: `"POST"`},
				{Label: "Path", Value: `"/items"`},
				{Label: "Upstream", Value: `"https://example.test"`},
				{Label: "Rule", Value: `"endpoint_policy.approve[POST /**]"`},
				{Label: "Route", Value: `"_ep_example.test"`},
				{Label: "Credential route", Value: "(none)"},
				{Label: "Operation", Value: `"DescribeThings"`},
			}
			if len(prompt.Sections) != 2 || !slices.Equal(prompt.Sections[0].Fields, request) {
				t.Errorf("unexpected sections: %+v", prompt.Sections)
			}
			return review.Deny
		})
		assertDecision(t, serve(h, body, "30"), "denied")
	})
	t.Run("replays a captured nono 0.82 request", func(t *testing.T) {
		const body = `{"backend":"dialog","request":{"capability_type":"endpoint","request_id":"proxy-endpoint-approval-example.com-443-1796730958358796000-0","route_id":"_ep_example.com","credential_route":null,"upstream":"https://example.com","method":"POST","path":"/submit","rule_label":"endpoint_policy.default[POST /submit]","operation":null,"reason":"endpoint approval required by endpoint_policy.default[POST /submit] for POST /submit","child_pid":0,"session_id":"33686306e614e4e3"}}`
		h := Handler(func(_ context.Context, prompt review.Prompt) review.Decision {
			if prompt.Kind != review.Endpoint || prompt.Summary != `Send "POST /submit" to "https://example.com"?` {
				t.Errorf("kind = %q, summary = %q", prompt.Kind, prompt.Summary)
			}
			request := []review.Field{
				{Label: "Method", Value: `"POST"`},
				{Label: "Path", Value: `"/submit"`},
				{Label: "Upstream", Value: `"https://example.com"`},
				{Label: "Rule", Value: `"endpoint_policy.default[POST /submit]"`},
				{Label: "Route", Value: `"_ep_example.com"`},
				{Label: "Credential route", Value: "(none)"},
			}
			wantContext := []review.Field{
				{Label: "Session", Value: `"33686306e614e4e3"`},
				{Label: "Request ID", Value: `"proxy-endpoint-approval-example.com-443-1796730958358796000-0"`},
				{Label: "Child PID", Value: "0"},
				{Label: "Reason", Value: `"endpoint approval required by endpoint_policy.default[POST /submit] for POST /submit"`},
			}
			if len(prompt.Sections) != 2 || prompt.Sections[0].Title != "Request" ||
				!slices.Equal(prompt.Sections[0].Fields, request) || prompt.Sections[1].Title != "Request context" ||
				!slices.Equal(prompt.Sections[1].Fields, wantContext) {
				t.Errorf("unexpected sections: %+v", prompt.Sections)
			}
			return review.AllowOnce
		})
		assertDecision(t, serve(h, body, "30"), "granted")
	})
}

func TestBodyReadConsumesRequestDeadline(t *testing.T) {
	calls := 0
	h := Handler(func(context.Context, review.Prompt) review.Decision {
		calls++
		return review.AllowOnce
	})
	release := make(chan struct{})
	started := make(chan struct{})
	body := &gatedBody{
		reader:  strings.NewReader(commandBody("slow-body")),
		started: started,
		release: release,
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Nono-Timeout-Secs", "1")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(done)
	}()
	<-started
	timer := time.NewTimer(1100 * time.Millisecond)
	<-timer.C
	close(release)
	<-done
	assertDecision(t, rec, "timeout")
	if calls != 0 {
		t.Fatalf("review callback called %d times for a body read past the deadline", calls)
	}
}

func TestLongTimeoutHintIsCappedLocally(t *testing.T) {
	arrival := time.Now()
	deadline, ok := requestDeadline(arrival, "3600")
	if !ok {
		t.Fatal("long valid timeout hint was rejected")
	}
	if want := arrival.Add(maxRequestTimeout); !deadline.Equal(want) {
		t.Fatalf("deadline = %v, want locally capped %v", deadline, want)
	}
}

func TestMalformedAndUnsupportedRequestsFailClosed(t *testing.T) {
	calls := 0
	h := Handler(func(context.Context, review.Prompt) review.Decision {
		calls++
		return review.AllowOnce
	})
	bad := serve(h, `{"backend":"review","request":`, "30")
	if bad.Code < 400 || bad.Code >= 500 {
		t.Fatalf("malformed status = %d; want 4xx", bad.Code)
	}
	unsupported := serve(h, baseRequest("capability"), "30")
	assertDecision(t, unsupported, "denied")
	if calls != 0 {
		t.Fatalf("review callback called %d times for invalid requests", calls)
	}
}

func TestNullConsumedFieldsAreMalformed(t *testing.T) {
	command := commandBody("tool")
	badCommandArgs := strings.Replace(command, `"args":[]`, `"args":[null]`, 1)
	badCaller := strings.Replace(command, `"caller":""`, `"caller":null`, 1)
	badChildPID := strings.Replace(command, `"child_pid":1`, `"child_pid":null`, 1)
	endpoint := endpointBody(`"route_id":"github","credential_route":null,"upstream":"api.github.com","method":"POST","path":"/graphql","rule_label":"endpoint_policy.default[POST /graphql]"`)
	cases := map[string]string{
		"argv element":        badCommandArgs,
		"caller":              badCaller,
		"child pid":           badChildPID,
		"resolved ip":         networkBody(`"host":"example.test","port":443,"protocol":"tcp","resolved_ips":[null]`),
		"endpoint upstream":   strings.Replace(endpoint, `"upstream":"api.github.com"`, `"upstream":null`, 1),
		"endpoint rule label": strings.Replace(endpoint, `"rule_label":"endpoint_policy.default[POST /graphql]"`, `"rule_label":null`, 1),
	}
	calls := 0
	h := Handler(func(context.Context, review.Prompt) review.Decision {
		calls++
		return review.AllowOnce
	})
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			rec := serve(h, body, "30")
			if rec.Code < http.StatusBadRequest || rec.Code >= http.StatusInternalServerError {
				t.Fatalf("status = %d, want 4xx: %s", rec.Code, rec.Body.String())
			}
		})
	}
	if calls != 0 {
		t.Fatalf("review callback called %d times for malformed null fields", calls)
	}
}

func TestKubernetesReview(t *testing.T) {
	const server = "https://api.temp-42.example.test:6443"
	for _, tc := range []struct{ method, path, subject, version, namespace, notice string }{
		{"POST", "/apis/batch/v1/namespaces/dev/jobs", "Create jobs", "batch/v1", "dev", "Object details"},
		{"PUT", "/api/v1/namespaces/dev/configmaps/settings", "Update configmaps/settings", "v1", "dev", "request body"},
		{"PATCH", "/apis/example.test/v1beta1/namespaces/team-dev/widgets/sample?timeout=6s", "Patch widgets/sample", "example.test/v1beta1", "team-dev", "request body"},
		{"PATCH", "/apis/apps/v1/namespaces/dev/deployments/operator.v2/scale?timeout=6s", "Scale deployments/operator.v2/scale", "apps/v1", "dev", "replica count"},
		{"PUT", "/apis/apps/v1/namespaces/dev/statefulsets/db/scale", "Scale statefulsets/db/scale", "apps/v1", "dev", "replica count"},
		{"GET", "/api/v1/namespaces/dev/pods/build/log?follow=true", "Access pods/build/log", "v1", "dev", "stream"},
		{"GET", "/api/v1/namespaces/dev/pods/build/exec", "Access pods/build/exec", "v1", "dev", "interactive"},
		{"PATCH", "/apis/example.test/stable/namespaces/dev/widgets/demo/status", "Patch widgets/demo/status", "example.test/stable", "dev", "request body"},
		{"GET", "/apis/route.openshift.io/v1/namespaces/dev/routes", "Read routes", "route.openshift.io/v1", "dev", "stream"},
		{"POST", "/api/v1/namespaces/dev/pods/build/eviction", "Invoke pods/build/eviction", "v1", "dev", "request body"},
		{"DELETE", "/api/v1/namespaces/dev/pods/build", "Delete pods/build", "v1", "dev", "Deletion"},
		{"DELETE", "/api/v1/namespaces/dev/pods", "Delete collection pods", "v1", "dev", "multiple objects"},
		{"DELETE", "/api/v1/namespaces/dev", "Delete namespaces/dev", "v1", "(none in path)", "Deletion"},
		{"PUT", "/api/v1/namespaces/dev/finalize", "Update namespaces/dev/finalize", "v1", "(none in path)", "request body"},
		{"PATCH", "/api/v1/nodes/worker", "Patch nodes/worker", "v1", "(none in path)", "request body"},
		{"GET", "/apis/rbac.authorization.k8s.io/v1/clusterroles", "Read clusterroles", "rbac.authorization.k8s.io/v1", "(none in path)", "stream"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			body := endpointBody(fmt.Sprintf(`"route_id":"kube1","credential_route":"kube1","upstream":%q,"method":%q,"path":%q,"rule_label":"review"`, server, tc.method, tc.path))
			h := Handler(func(_ context.Context, p review.Prompt) review.Decision {
				if p.Kind != review.Endpoint || p.Subject != tc.subject ||
					p.QueueScope != tc.namespace+" @ api.temp-42.example.test:6443" ||
					p.Summary != "Kubernetes · "+tc.subject || p.Target != tc.method+"  "+server ||
					!strings.Contains(p.NoticeTitle+" "+p.Notice, tc.notice) {
					t.Errorf("unexpected Kubernetes review: %+v", p)
				}
				details := p.Details()
				if len(p.Sections) != 3 || p.Sections[0].Title != "Kubernetes" || p.Sections[2].Title != "Request context" ||
					!strings.Contains(details, "Namespace: "+tc.namespace+"\n") || !strings.Contains(details, "API version: "+tc.version+"\n") ||
					!strings.Contains(details, `Path: "`+tc.path+`"`) {
					t.Errorf("unexpected details: %s", details)
				}
				if _, query, ok := strings.Cut(tc.path, "?"); ok && !strings.Contains(details, `Query: "`+query+`"`) {
					t.Errorf("missing query: %s", details)
				}
				return review.AllowOnce
			})
			assertDecision(t, serve(h, body, "30"), "granted")
		})
	}
}

func TestKubernetesRouteSelection(t *testing.T) {
	for _, tc := range []struct {
		route, credential string
		kubernetes        bool
	}{
		{"kube0", `"kube0"`, true},
		{"kube12", `"kube12"`, true},
		{"monitoring", `"monitoring"`, false},
		{"kube1-other", `"kube1-other"`, false},
		{"kube1", `"kube2"`, false},
		{"kube1", "null", false},
	} {
		body := endpointBody(fmt.Sprintf(`"route_id":%q,"credential_route":%s,"upstream":"https://api.test","method":"POST","path":"/api/v1/events","rule_label":"review"`, tc.route, tc.credential))
		h := Handler(func(_ context.Context, p review.Prompt) review.Decision {
			if tc.kubernetes {
				if p.Subject != "Create events" || p.QueueScope != "(none in path) @ api.test" {
					t.Errorf("missing Kubernetes review for %s: %+v", tc.route, p)
				}
			} else if p.Subject != "" || p.QueueScope != "" || p.Target != "POST  https://api.test/api/v1/events" {
				t.Errorf("expected generic review for %s: %+v", tc.route, p)
			}
			return review.AllowOnce
		})
		assertDecision(t, serve(h, body, "30"), "granted")
	}
}

func TestEndpointDescription(t *testing.T) {
	const github = "https://api.github.com"
	const scale = "/apis/apps/v1/namespaces/dev/deployments/operator/scale"
	for _, tc := range []struct{ method, upstream, path, summary, notice string }{
		{"POST", github, "/graphql", "Send a GitHub GraphQL request?", "could read or change"},
		{"POST", "api.github.com", "/graphql?test=1", "Send a GitHub GraphQL request?", "GraphQL operation"},
		{"POST", github, "/repos/acme/tools/pulls", "Create a pull request in acme/tools?", "branches"},
		{"GET", github, "/repos/acme/tools/pulls", "Send ", "body is unavailable"},
		{"POST", github + ".example", "/graphql", "Send ", "body is unavailable"},
		{"POST", github, "/repos/acme/tools/pulls/1", "Send ", "body is unavailable"},
		{"GET", "https://api.test", "/apis/apps/v1", "Send ", "body is unavailable"},
		{"PATCH", "https://api.test", "/api/v1/namespaces/dev/pods", "Send ", "body is unavailable"},
		{"POST", "https://api.test", "/api/v1/namespaces/dev/pods/one", "Send ", "body is unavailable"},
		{"TRACE", "https://api.test", scale, "Send ", "body is unavailable"},
		{"PATCH", "https://api.test", scale + "/extra", "Send ", "body is unavailable"},
		{"PUT", "https://api.test", strings.Replace(scale, "operator", "a%2fb", 1), "Send ", "body is unavailable"},
		{"PUT", "https://api.test", strings.Replace(scale, "dev", "..", 1), "Send ", "body is unavailable"},
		{"PATCH", "https://api.test/prefix", scale, "Send ", "body is unavailable"},
	} {
		p := endpointDescription(tc.method, tc.upstream, tc.path, tc.upstream == "https://api.test" || tc.upstream == "https://api.test/prefix")
		title, target, note := p.Summary, p.Target, p.NoticeTitle+" "+p.Notice
		if !strings.HasPrefix(title, tc.summary) || !strings.Contains(note, tc.notice) || target != tc.method+"  "+tc.upstream+tc.path {
			t.Errorf("unexpected endpoint %q %q %q", title, target, note)
		}
	}
	target := endpointDescription("POST\n", github, "/test\u202e", false).Target
	if strings.ContainsAny(target, "\n\u202e") || !strings.Contains(target, `\u202e`) {
		t.Fatalf("unescaped target %q", target)
	}
}

func TestQueueObserverRemovesCanceledRequestBeforeDequeue(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	tracked := make(chan string, 2)
	removed := make(chan string, 4)
	h := HandlerWithQueue(func(ctx context.Context, p review.Prompt) review.Decision {
		if p.Summary != `Run "first"?` {
			t.Error("canceled request reached review")
			return review.Deny
		}
		close(started)
		<-release
		return review.AllowOnce
	}, func(_ context.Context, p review.Prompt) func() {
		tracked <- p.Summary
		return func() { removed <- p.Summary }
	})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- serve(h, commandBody("first"), "30") }()
	<-started
	if <-tracked != `Run "first"?` || <-removed != `Run "first"?` {
		t.Error("active request remained queued")
	}
	ctx, cancel := context.WithCancel(context.Background())
	waiting := make(chan struct{})
	go func() { serveContext(h, ctx, commandBody("second"), "30"); close(waiting) }()
	if <-tracked != `Run "second"?` {
		t.Error("wrong preview")
	}
	cancel()
	<-waiting
	if len(removed) != 1 || <-removed != `Run "second"?` {
		t.Error("canceled request still waiting")
	}
	close(release)
	assertDecision(t, <-done, "granted")
}

func TestPerRequestDecisionIsolation(t *testing.T) {
	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	h := Handler(func(_ context.Context, prompt review.Prompt) review.Decision {
		if prompt.Summary == `Run "first"?` {
			close(firstEntered)
			<-releaseFirst
			return review.AllowOnce
		}
		return review.Deny
	}).(*handler)
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- serve(h, commandBody("first"), "30")
	}()
	<-firstEntered

	secondDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		secondDone <- serve(h, commandBody("second"), "30")
	}()
	waitFor(t, func() bool { return len(h.queue) == 1 })
	close(releaseFirst)

	first := <-firstDone
	second := <-secondDone
	assertDecision(t, first, "granted")
	assertDecision(t, second, "denied")
}

func TestQueueTimeoutDoesNotApproveLateReview(t *testing.T) {
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	defer cancelFirst()
	started := make(chan struct{})
	h := Handler(func(ctx context.Context, _ review.Prompt) review.Decision {
		select {
		case <-started:
		default:
			close(started)
		}
		<-ctx.Done()
		return review.AllowOnce // A late approval must be discarded.
	})

	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- serveContext(h, firstCtx, commandBody("first"), "30")
	}()
	<-started
	second := serve(h, commandBody("queued"), "1")
	assertDecision(t, second, "timeout")
	cancelFirst()
	first := <-firstDone
	if strings.Contains(first.Body.String(), `"decision":"granted"`) {
		t.Fatal("late callback result was granted")
	}
}

func TestDisconnectedRequestCancelsReviewAndCannotGrant(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	cancelled := make(chan struct{})
	h := Handler(func(ctx context.Context, _ review.Prompt) review.Decision {
		close(started)
		<-ctx.Done()
		close(cancelled)
		return review.AllowForRun
	})
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- serveContext(h, ctx, networkBody(`"host":"example.test","port":443,"protocol":"tcp"`), "30")
	}()
	<-started
	cancel()
	<-cancelled
	rec := <-done
	if rec.Body.Len() != 0 {
		t.Fatalf("disconnected request received a response: %s", rec.Body)
	}
}

func TestLateNetworkRunGrantTimesOut(t *testing.T) {
	h := Handler(func(ctx context.Context, _ review.Prompt) review.Decision {
		<-ctx.Done()
		return review.AllowForRun
	})
	body := networkBody(`"host":"example.test","port":443,"protocol":"tcp"`)
	assertDecision(t, serve(h, body, "1"), "timeout")
}

func TestQueueOverloadFailsClosed(t *testing.T) {
	started := make(chan struct{})
	var startedOnce sync.Once
	h := Handler(func(ctx context.Context, _ review.Prompt) review.Decision {
		startedOnce.Do(func() { close(started) })
		<-ctx.Done()
		return review.AllowOnce
	}).(*handler)
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		firstDone <- serveContext(h, firstCtx, commandBody("active"), "30")
	}()
	<-started

	cancels := make([]context.CancelFunc, 0, queueCapacity)
	dones := make([]chan *httptest.ResponseRecorder, 0, queueCapacity)
	for i := 0; i < queueCapacity; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		cancels = append(cancels, cancel)
		done := make(chan *httptest.ResponseRecorder, 1)
		dones = append(dones, done)
		go func(i int, ctx context.Context, done chan *httptest.ResponseRecorder) {
			done <- serveContext(h, ctx, commandBody(fmt.Sprintf("queued-%d", i)), "30")
		}(i, ctx, done)
		want := i + 1
		waitFor(t, func() bool { return len(h.queue) == want })
	}

	overload := serve(h, commandBody("overload"), "30")
	if overload.Code != http.StatusServiceUnavailable {
		t.Fatalf("overload status = %d, want 503", overload.Code)
	}

	cancelFirst()
	<-firstDone
	for _, cancel := range cancels {
		cancel()
	}
	for _, done := range dones {
		<-done
	}
}

func TestRequesterIdentification(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("peer PID identification is darwin-only")
	}
	if os.Getenv("NONO_CAP_FILE") != "" {
		t.Skip("unix socket connects are blocked inside nono; run on the host")
	}
	// t.TempDir's Test<Name><random>/NNN prefix can exceed macOS's Unix
	// socket path limit when $TMPDIR is long, so keep the socket path short.
	dir, err := os.MkdirTemp("", "na")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "approval.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	prompts := make(chan review.Prompt, 1)
	server := &http.Server{
		ConnContext: ConnContext,
		Handler: Handler(func(_ context.Context, prompt review.Prompt) review.Decision {
			prompts <- prompt
			return review.AllowOnce
		}),
	}
	go server.Serve(l)
	defer server.Close()

	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return net.Dial("unix", path)
		},
	}
	client := &http.Client{Transport: transport}
	defer transport.CloseIdleConnections()
	req, err := http.NewRequest(http.MethodPost, "http://unix/", strings.NewReader(commandBody("git")))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Nono-Timeout-Secs", "60")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("approval request status = %d", resp.StatusCode)
	}

	select {
	case prompt := <-prompts:
		details := prompt.Details()
		wantPID := fmt.Sprintf("(pid %d)", os.Getpid())
		if !strings.Contains(details, "Requester: ") || !strings.Contains(details, wantPID) {
			t.Fatalf("details do not identify the requesting process %q:\n%s", wantPID, details)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("review callback was not called")
	}
}

type gatedBody struct {
	reader  *strings.Reader
	started chan struct{}
	release <-chan struct{}
	once    sync.Once
}

func (b *gatedBody) Read(p []byte) (int, error) {
	b.once.Do(func() {
		close(b.started)
		<-b.release
	})
	return b.reader.Read(p)
}

func (*gatedBody) Close() error { return nil }

func waitFor(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !predicate() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached")
		}
		runtime.Gosched()
	}
}

func networkBody(fields string) string {
	return `{"backend":"review","request":{"capability_type":"network","request_id":"r","session_id":"s","reason":null,"child_pid":0,` + fields + `}}`
}

func commandBody(command string) string {
	encoded, _ := json.Marshal(command)
	return `{"backend":"review","request":{"capability_type":"command","request_id":"r","session_id":"s","reason":null,"child_pid":1,"command":` +
		string(encoded) + `,"args":[],"caller":"","intercept_rule":""}}`
}

func endpointBody(fields string) string {
	return `{"backend":"review","request":{"capability_type":"endpoint","request_id":"r","session_id":"s","reason":null,"child_pid":0,` + fields + `}}`
}

func baseRequest(kind string) string {
	return fmt.Sprintf(`{"backend":"review","request":{"capability_type":%q,"request_id":"r","session_id":"s","reason":null,"child_pid":0}}`, kind)
}

func serve(h http.Handler, body, timeout string) *httptest.ResponseRecorder {
	return serveContext(h, context.Background(), body, timeout)
}

func serveContext(h http.Handler, ctx context.Context, body, timeout string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Nono-Timeout-Secs", timeout)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func assertDecision(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var response struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("invalid response JSON %q: %v", rec.Body.String(), err)
	}
	if response.Decision != want {
		t.Fatalf("decision = %q, want %q", response.Decision, want)
	}
}
