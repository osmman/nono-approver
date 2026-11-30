//go:build e2e

// End-to-end tests against the real nono CLI: real socket, real webhook
// handler, real nono policy. Only the dialog is replaced by a scripted
// decision. Run outside nono with `make e2e`; the network tests need internet.
package e2e

import (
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
func start(t *testing.T, timeoutSecs int, decide func(ctx context.Context, details string) bool) *approver {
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
	if err := os.MkdirAll(filepath.Join(root, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(filepath.Join(root, "build"), "e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := socket.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &approver{}
	a.server = &http.Server{Handler: webhook.Handler(func(ctx context.Context, prompt review.Prompt) bool {
		details := prompt.Details()
		a.mu.Lock()
		a.asked = append(a.asked, details)
		a.mu.Unlock()
		return decide(ctx, details)
	})}
	go a.server.Serve(l)
	t.Cleanup(func() { a.server.Close() })

	raw, err := os.ReadFile(filepath.Join(root, "examples", "approval-smoke.json"))
	if err != nil {
		t.Fatal(err)
	}
	var profile map[string]any
	if err := json.Unmarshal(raw, &profile); err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"network", "command_policies"} {
		backend := profile[section].(map[string]any)["approval_backends"].(map[string]any)["dialog"].(map[string]any)
		backend["url"] = "unix://" + l.Addr().String()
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
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nono", "run", "--profile", a.profile, "--allow-cwd", "--", "sh", "-c", script)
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

func (a *approver) requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.asked...)
}

func allow(context.Context, string) bool { return true }
func deny(context.Context, string) bool  { return false }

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

func TestTimeoutDenies(t *testing.T) {
	a := start(t, 3, func(ctx context.Context, _ string) bool {
		<-ctx.Done()
		return true // A late approval must not count.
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
	a := start(t, 30, func(_ context.Context, details string) bool {
		return !strings.Contains(details, "example.com")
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
