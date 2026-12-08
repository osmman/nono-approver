//go:build e2e

package e2e

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/osmman/nono-approver/internal/commitreview"
	"github.com/osmman/nono-approver/internal/review"
	"github.com/osmman/nono-approver/internal/socket"
)

const signingKey = "e2e@example.invalid"

// signing runs real git, the real nono-commit-signer binary and real gpg with
// a throwaway key against the app's commit-review handler on a real socket.
// Only the dialog is scripted. Everything lives under build/ and is removed.
type signing struct {
	repo, signer string
	env          []string
	server       *http.Server
	mu           sync.Mutex
	decide       func(details string) bool
	asked        []string
}

func newSigning(t *testing.T) *signing {
	t.Helper()
	if os.Getenv("NONO_CAP_FILE") != "" {
		t.Skip("running inside nono; run make e2e from a normal terminal")
	}
	if !hasTrustedGPG() {
		t.Skip("gpg is not installed in /opt/homebrew/bin, /usr/local/bin or /usr/bin")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Short name: gpg-agent's socket path must fit in sun_path.
	dir, err := os.MkdirTemp(filepath.Join(root, "build"), "e2e-c")
	if err != nil {
		t.Fatal(err)
	}
	s := &signing{repo: filepath.Join(dir, "repo"), signer: filepath.Join(dir, "signer")}
	gnupg := filepath.Join(dir, "g")
	if err := os.Mkdir(gnupg, 0o700); err != nil {
		t.Fatal(err)
	}
	s.env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GNUPGHOME=" + gnupg, "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	t.Cleanup(func() {
		_, _ = s.exec(dir, "gpgconf", "--kill", "all")
		os.RemoveAll(dir)
	})

	must(t)(s.exec(dir, "gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase", "",
		"--quick-gen-key", "E2E <"+signingKey+">", "ed25519", "sign", "never"))
	// The developer's own Go environment (module and build caches).
	must(t)(execIn(root, os.Environ(), "go", "build", "-ldflags", "-X main.approverHome="+dir, "-o", s.signer, "./cmd/nono-commit-signer"))
	must(t)(s.exec(dir, "git", "init", "-q", "-b", "main", s.repo))

	l, err := socket.ListenCommit(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.server = &http.Server{Handler: commitreview.Handler(filepath.Join(dir, ".nono-approver"), review.DiffViewer{}, func(_ context.Context, prompt review.Prompt) bool {
		details := prompt.Details()
		s.mu.Lock()
		s.asked = append(s.asked, details)
		decide := s.decide
		s.mu.Unlock()
		return decide(details)
	})}
	go s.server.Serve(l)
	t.Cleanup(func() { s.server.Close() })
	return s
}

func hasTrustedGPG() bool {
	for _, p := range []string{"/opt/homebrew/bin/gpg", "/usr/local/bin/gpg", "/usr/bin/gpg"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func must(t *testing.T) func(string, error) {
	return func(out string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
}

// exec never prompts and never hangs: no terminal, empty stdin, hard deadline
// on the whole process group.
func (s *signing) exec(dir, name string, args ...string) (string, error) {
	return execIn(dir, s.env, name, args...)
}

func execIn(dir string, env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), ctx.Err()
	}
	return string(out), err
}

func (s *signing) write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.repo, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s *signing) stage(t *testing.T, name, text string) {
	t.Helper()
	s.write(t, name, text)
	must(t)(s.exec(s.repo, "git", "add", "--", name))
}

func (s *signing) commit(message string, decide func(details string) bool) (string, error) {
	s.mu.Lock()
	s.decide = decide
	s.mu.Unlock()
	return s.exec(s.repo, "git",
		"-c", "gpg.format=openpgp", "-c", "gpg.openpgp.program="+s.signer,
		"-c", "user.name=E2E", "-c", "user.email="+signingKey, "-c", "user.signingkey="+signingKey,
		"commit", "-S", "-q", "-m", message)
}

func TestCommitSignsExactlyWhatWasShown(t *testing.T) {
	s := newSigning(t)
	s.stage(t, "note.txt", "reviewed\n")
	out, err := s.commit("Reviewed message", func(details string) bool {
		if !strings.Contains(details, "Changed files (1)") || !strings.Contains(details, `Added "note.txt"`) ||
			!strings.Contains(details, "Reviewed message") || strings.Contains(details, "+reviewed") {
			t.Errorf("dialog does not show the file list and message:\n%s", details)
			return false
		}
		s.write(t, "note.txt", "changed while the dialog was open\n")
		return true
	})
	if err != nil {
		t.Fatalf("allowed commit failed: %v\n%s", err, out)
	}
	must(t)(s.exec(s.repo, "git", "verify-commit", "HEAD"))
	if got, _ := s.exec(s.repo, "git", "show", "HEAD:note.txt"); got != "reviewed\n" {
		t.Fatalf("committed content is %q, want what was shown", got)
	}
}

func TestCommitDenyCreatesNothing(t *testing.T) {
	s := newSigning(t)
	s.stage(t, "note.txt", "text\n")
	if out, err := s.commit("Denied", func(string) bool { return false }); err == nil {
		t.Fatalf("denied commit succeeded:\n%s", out)
	}
	if _, err := s.exec(s.repo, "git", "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		t.Fatal("a commit exists after denial")
	}
}

// Every attempt is a new dialog: retry after a denial and consecutive commits
// work without restarting the app.
func TestCommitRetryAndConsecutiveCommits(t *testing.T) {
	s := newSigning(t)
	allow := func(string) bool { return true }
	s.stage(t, "a.txt", "a\n")
	if _, err := s.commit("First try", func(string) bool { return false }); err == nil {
		t.Fatal("denied commit succeeded")
	}
	for i, msg := range []string{"First", "Second"} {
		if i == 1 {
			s.stage(t, "b.txt", "b\n")
		}
		if out, err := s.commit(msg, allow); err != nil {
			t.Fatalf("commit %q failed: %v\n%s", msg, err, out)
		}
		must(t)(s.exec(s.repo, "git", "verify-commit", "HEAD"))
	}
	if n := len(s.asked); n != 3 {
		t.Fatalf("got %d dialogs, want 3", n)
	}
}

func TestCommitFailsWhenAppIsNotRunning(t *testing.T) {
	s := newSigning(t)
	s.server.Close()
	s.stage(t, "note.txt", "text\n")
	started := time.Now()
	out, err := s.commit("No app", func(string) bool { return true })
	if err == nil {
		t.Fatalf("commit succeeded without the app:\n%s", out)
	}
	if !strings.Contains(out, "not running") || time.Since(started) > 20*time.Second {
		t.Fatalf("expected a quick 'not running' failure after %s:\n%s", time.Since(started), out)
	}
}
