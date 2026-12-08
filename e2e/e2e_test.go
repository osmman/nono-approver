//go:build e2e

// End-to-end tests against the real nono CLI: real socket, real webhook
// handler, real nono policy. Only the dialog is replaced by a scripted
// decision. Run outside nono with `make e2e`; the network tests need internet.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/osmman/nono-approver/internal/review"
	"github.com/osmman/nono-approver/internal/socket"
	"github.com/osmman/nono-approver/internal/webhook"
)

const (
	gitVersion = "git --version"
	fetchURL   = "https://example.com/"
)

type approver struct {
	profile string
	server  *http.Server
	mu      sync.Mutex
	asked   []string
}

// start serves the app's webhook on a fresh socket under build/ (ignored by
// git, and not writable by the sandbox, which nono requires) and writes a
// profile from examples/approval-smoke.json pointing at it.
func start(t *testing.T, timeoutSecs int, decide func(ctx context.Context, details string) review.Decision) *approver {
	t.Helper()
	return startIn(t, "", timeoutSecs, decide)
}

func startIn(t *testing.T, dir string, timeoutSecs int, decide func(ctx context.Context, details string) review.Decision) *approver {
	t.Helper()
	if _, err := exec.LookPath("nono"); err != nil {
		t.Skip("nono is not installed")
	}
	if os.Getenv("NONO_CAP_FILE") != "" {
		t.Skip("running inside nono; run make e2e from a normal terminal")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if dir == "" {
		if err := os.MkdirAll(filepath.Join(root, "build"), 0o755); err != nil {
			t.Fatal(err)
		}
		dir, err = os.MkdirTemp(filepath.Join(root, "build"), "e2e-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
	}
	l, err := socket.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &approver{}
	a.server = &http.Server{
		ConnContext: webhook.ConnContext,
		Handler: webhook.Handler(func(ctx context.Context, prompt review.Prompt) review.Decision {
			details := prompt.Details()
			a.mu.Lock()
			a.asked = append(a.asked, details)
			a.mu.Unlock()
			return decide(ctx, details)
		}),
	}
	go a.server.Serve(l)
	t.Cleanup(func() { a.server.Close() })

	raw, err := os.ReadFile(filepath.Join(root, "examples", "approval-smoke.json"))
	if err != nil {
		t.Fatal(err)
	}
	homeJSON, err := json.Marshal(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.ReplaceAll(raw, []byte("/Users/ACCOUNT"), homeJSON[1:len(homeJSON)-1])
	var profile map[string]any
	if err := json.Unmarshal(raw, &profile); err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"network", "command_policies"} {
		backend := profile[section].(map[string]any)["approval_backends"].(map[string]any)["dialog"].(map[string]any)
		backend["timeout_secs"] = timeoutSecs
	}
	out, err := json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	a.profile = filepath.Join(dir, "profile.json")
	if err := os.WriteFile(a.profile, out, 0o600); err != nil {
		t.Fatal(err)
	}
	return a
}

// run must never hang, whatever nono does:
//   - its own session, no controlling terminal and empty stdin, so nono
//     cannot prompt (approval fallback, review of denied paths);
//   - a hard deadline that kills the whole process group, not just nono;
//   - WaitDelay, so a leftover child holding the output pipe cannot block Wait;
//   - the group is killed afterwards too, so nothing outlives the test.
func (a *approver) run(t *testing.T, script string) (string, error) {
	t.Helper()
	return a.runIn(t, script, "", nil)
}

func (a *approver) runIn(t *testing.T, script, dir string, env []string, options ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	args := append([]string{"run", "--profile", a.profile, "--allow-cwd"}, options...)
	cmd := exec.CommandContext(ctx, "nono", append(args, "--", "sh", "-c", script)...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if ctx.Err() != nil {
		// Errorf, not Fatalf: run is also called from goroutines.
		t.Errorf("nono run did not finish within 60s and was killed:\n%s", out)
	}
	return string(out), err
}

func isolatedFixture(t *testing.T, decide func(context.Context, string) review.Decision) (*approver, func(string, ...string) (string, error)) {
	t.Helper()
	parent, err := filepath.Abs("../build")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(parent, "d")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	env := []string{"PATH=" + os.Getenv("PATH")}
	for _, pair := range [][2]string{
		{"HOME", "h"},
		{"XDG_CONFIG_HOME", "conf"},
		{"XDG_STATE_HOME", "state"},
		{"XDG_DATA_HOME", "data"},
		{"XDG_CACHE_HOME", "cache"},
		{"TMPDIR", "tmp"},
	} {
		path := filepath.Join(dir, pair[1])
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		env = append(env, pair[0]+"="+path)
	}
	cwd := filepath.Join(dir, "cwd")
	if err := os.Mkdir(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	a := startIn(t, filepath.Join(dir, "h"), 30, decide)
	return a, func(script string, options ...string) (string, error) {
		return a.runIn(t, script, cwd, env, options...)
	}
}

func (a *approver) requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.asked...)
}

func allow(context.Context, string) review.Decision { return review.AllowOnce }
func deny(context.Context, string) review.Decision  { return review.Deny }

func fetch() string { return "curl -fsS -o /dev/null --max-time 45 " + fetchURL }

func TestCommandAllowOnceAsksEveryTime(t *testing.T) {
	a := start(t, 30, allow)
	for range 2 {
		if out, err := a.run(t, gitVersion); err != nil || !strings.Contains(out, "git version") {
			t.Fatalf("allowed git --version failed: %v\n%s", err, out)
		}
	}
	asked := a.requests()
	if len(asked) != 2 {
		t.Fatalf("got %d approval requests, want one per run", len(asked))
	}
	if !strings.Contains(asked[0], "git") || !strings.Contains(asked[0], `"--version"`) {
		t.Fatalf("dialog does not show the command and its argument:\n%s", asked[0])
	}
	if !strings.Contains(asked[0], `Requester: "nono run`) {
		t.Fatalf("dialog does not identify the requesting session:\n%s", asked[0])
	}
}

func TestCommandDeny(t *testing.T) {
	a := start(t, 30, deny)
	if out, err := a.run(t, gitVersion); err == nil || strings.Contains(out, "git version") {
		t.Fatalf("denied git --version ran:\n%s", out)
	}
}

func TestCommandOutsidePolicyIsDeniedWithoutAsking(t *testing.T) {
	a := start(t, 30, allow)
	if out, err := a.run(t, "git status"); err == nil {
		t.Fatalf("git status ran:\n%s", out)
	}
	if n := len(a.requests()); n != 0 {
		t.Fatalf("git status asked for approval %d times; policy should deny it", n)
	}
}

func TestNetworkAllowAndDeny(t *testing.T) {
	a := start(t, 30, allow)
	if out, err := a.run(t, fetch()); err != nil {
		t.Fatalf("allowed request failed: %v\n%s", err, out)
	}
	if asked := a.requests(); len(asked) == 0 || !strings.Contains(asked[0], "Host: \"example.com\"\nPort: 443") {
		t.Fatalf("dialog does not show the destination: %q", asked)
	}

	d := start(t, 30, deny)
	if out, err := d.run(t, fetch()); err == nil {
		t.Fatalf("denied request succeeded:\n%s", out)
	}
}

func TestNetworkApprovalScope(t *testing.T) {
	const destination = "Host: \"example.com\"\nPort: 443"
	deniedConnect := func(url string) string {
		return `test "$(curl -s -o /dev/null --max-time 10 -w '%{http_connect}' ` + url + `)" = 403`
	}
	fetchTwice := fetch() + " && " + fetch()
	for _, tc := range []struct {
		name     string
		decision review.Decision
		script   string
		runs     int
		requests []string
	}{
		{"once", review.AllowOnce, fetchTwice, 1, []string{destination, destination}},
		{
			name:     "for run",
			decision: review.AllowForRun,
			script:   fetchTwice + " && " + deniedConnect("https://example.com:444/") + " && " + deniedConnect("https://other.invalid/"),
			runs:     2,
			requests: []string{destination, "Host: \"example.com\"\nPort: 444", "Host: \"other.invalid\"\nPort: 443"},
		},
		{
			name:     "denied for run",
			decision: review.DenyForRun,
			script:   deniedConnect("https://example.com/") + " && " + deniedConnect("https://example.com/"),
			runs:     2,
			requests: []string{destination},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, run := isolatedFixture(t, func(_ context.Context, details string) review.Decision {
				if strings.Contains(details, destination) {
					return tc.decision
				}
				return review.Deny
			})
			for i := range tc.runs {
				before := len(a.requests())
				if out, err := run(tc.script); err != nil {
					t.Fatalf("run %d did not reach the expected CONNECT outcomes: %v\n%s", i+1, err, out)
				}
				asked := a.requests()[before:]
				if len(asked) != len(tc.requests) {
					t.Fatalf("run %d expected requests matching %q, got %q", i+1, tc.requests, asked)
				}
				for j, destination := range tc.requests {
					if !strings.Contains(asked[j], destination) {
						t.Fatalf("run %d expected requests matching %q, got %q", i+1, tc.requests, asked)
					}
				}
			}
		})
	}
}

func TestTimeoutDenies(t *testing.T) {
	a := start(t, 3, func(ctx context.Context, _ string) review.Decision {
		<-ctx.Done()
		return review.AllowOnce // A late approval must not count.
	})
	if out, err := a.run(t, gitVersion); err == nil || strings.Contains(out, "git version") {
		t.Fatalf("git --version ran after the approval timed out:\n%s", out)
	}
}

func TestMissingAppDenies(t *testing.T) {
	a := start(t, 30, allow)
	a.server.Close()
	if out, err := a.run(t, gitVersion); err == nil || strings.Contains(out, "git version") {
		t.Fatalf("git --version ran without the app:\n%s", out)
	}
}

func TestConcurrentSessionsGetTheirOwnDecision(t *testing.T) {
	a := start(t, 30, func(_ context.Context, details string) review.Decision {
		if strings.Contains(details, "example.com") {
			return review.Deny
		}
		return review.AllowOnce
	})
	var wg sync.WaitGroup
	var gitOut, curlOut string
	var gitErr, curlErr error
	wg.Add(2)
	go func() { defer wg.Done(); gitOut, gitErr = a.run(t, gitVersion) }()
	go func() { defer wg.Done(); curlOut, curlErr = a.run(t, fetch()) }()
	wg.Wait()
	if gitErr != nil || !strings.Contains(gitOut, "git version") {
		t.Errorf("allowed git --version failed: %v\n%s", gitErr, gitOut)
	}
	if curlErr == nil {
		t.Errorf("denied request succeeded:\n%s", curlOut)
	}
}
