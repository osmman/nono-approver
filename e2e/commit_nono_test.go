//go:build e2e && darwin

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
	"testing"

	"github.com/osmman/nono-approver/internal/commitreview"
	"github.com/osmman/nono-approver/internal/review"
	"github.com/osmman/nono-approver/internal/socket"
)

// commitNono runs a real nono session under the commit-review example profile
// with real git, the real signer and real gpg, like newSigning does without
// nono. Only the dialog is scripted. Everything lives under build/ and is
// removed.
type commitNono struct {
	dir, bin, g, gs, signer string
	gpg                     string   // this machine's gpg, as the signer's trustedGPG picks it
	libDirs                 []string // directories holding gpg's non-system shared libraries
	env                     []string // host-side key and repository commands
	example                 []byte
	mu                      sync.Mutex
	decide                  func(string) bool
	asked                   []string
	viewer                  review.DiffViewer
}

func newCommitNono(t *testing.T) *commitNono {
	t.Helper()
	if _, err := exec.LookPath("nono"); err != nil {
		t.Skip("nono is not installed")
	}
	if os.Getenv("NONO_CAP_FILE") != "" {
		t.Skip("running inside nono; run make test-commit from a normal terminal")
	}
	if !hasTrustedGPG() {
		t.Skip("gpg is not installed in /opt/homebrew/bin, /usr/local/bin or /usr/bin")
	}
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile(filepath.Join(root, "examples", "commit-review.json"))
	if err != nil {
		t.Fatal(err)
	}
	build := filepath.Join(root, "build")
	if err := os.MkdirAll(build, 0o755); err != nil {
		t.Fatal(err)
	}
	// Short names: the gpg-agent socket path must fit in sun_path.
	dir, err := os.MkdirTemp(build, "e2e-n")
	if err != nil {
		t.Fatal(err)
	}
	c := &commitNono{dir: dir, bin: filepath.Join(dir, "bin"), g: filepath.Join(dir, "g"),
		gs: filepath.Join(dir, "gs"), example: example}
	c.signer = filepath.Join(c.bin, "nono-commit-signer")
	for _, d := range []string{c.bin, c.g, c.gs} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	c.env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GNUPGHOME=" + c.g, "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
	gsEnv := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GNUPGHOME=" + c.gs, "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	// The profile documents one gpg installation; the test grants whatever
	// this machine actually has, picked the way the signer's trustedGPG does.
	for _, path := range []string{"/opt/homebrew/bin/gpg", "/usr/local/bin/gpg", "/usr/bin/gpg"} {
		if _, err := exec.LookPath(path); err == nil {
			c.gpg = path
			break
		}
	}
	if c.gpg == "" {
		t.Fatal("no gpg in the signer's trusted locations")
	}
	c.libDirs = gpgLibraryDirs(t, c.gpg)
	t.Cleanup(func() {
		_, _ = execIn(dir, c.env, "gpgconf", "--kill", "all")
		_ = os.RemoveAll(dir)
	})

	// The throwaway key starts a host-side gpg-agent whose socket the
	// sandboxed gpg reaches through the redirect written below.
	must(t)(execIn(dir, c.env, "gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase", "",
		"--quick-gen-key", "E2E <"+signingKey+">", "ed25519", "sign", "never"))
	must(t)(execIn(root, os.Environ(), "go", "build", "-ldflags", "-X main.approverHome="+dir,
		"-o", c.signer, "./cmd/nono-commit-signer"))
	// The sandbox GPG home mirrors production: public key only, no agent
	// autostart, and a redirect to the host agent's socket.
	if err := os.WriteFile(filepath.Join(c.gs, "gpg.conf"), []byte("no-autostart\ntrust-model always\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exported := filepath.Join(c.dir, "public.asc")
	must(t)(execIn(dir, c.env, "gpg", "--armor", "--output", exported, "--export", signingKey))
	if _, err := os.Stat(exported); err != nil {
		t.Fatalf("exporting the public key produced nothing: %v", err)
	}
	must(t)(execIn(dir, gsEnv, "gpg", "--import", exported))
	if err := os.WriteFile(filepath.Join(c.gs, "S.gpg-agent"),
		[]byte("%Assuan%\nsocket="+filepath.Join(c.g, "S.gpg-agent")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	l, err := socket.ListenCommit(dir)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: commitreview.Handler(filepath.Join(dir, ".nono-approver"),
		review.DiffViewer{Label: "e2e", Command: []string{"/usr/bin/true", review.BeforePlaceholder, review.AfterPlaceholder}},
		func(_ context.Context, prompt review.Prompt) bool {
			details := prompt.Details()
			c.mu.Lock()
			c.asked = append(c.asked, details)
			c.viewer = prompt.DiffViewer
			decide := c.decide
			c.mu.Unlock()
			return decide != nil && decide(details)
		})}
	go server.Serve(l)
	t.Cleanup(func() { _ = server.Close() })
	return c
}

func (c *commitNono) setDecision(decide func(string) bool) {
	c.mu.Lock()
	c.decide = decide
	c.mu.Unlock()
}

func (c *commitNono) prompts() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.asked...)
}

// gpgLibraryDirs returns the directories holding gpg's non-system shared
// libraries, so the test does not assume one installation layout.
func gpgLibraryDirs(t *testing.T, gpg string) []string {
	t.Helper()
	var dirs []string
	seenBinary := map[string]bool{gpg: true}
	seenDir := map[string]bool{}
	queue := []string{gpg}
	for len(queue) > 0 {
		binary := queue[0]
		queue = queue[1:]
		out, err := execIn(filepath.Dir(binary), []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}, "otool", "-L", binary)
		if err != nil {
			t.Fatalf("otool -L %s: %v\n%s", binary, err, out)
		}
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 || fields[1] != "(compatibility" || !strings.HasPrefix(fields[0], "/") {
				continue
			}
			path := fields[0]
			if seenBinary[path] {
				continue
			}
			seenBinary[path] = true
			if strings.HasPrefix(path, "/usr/lib/") || strings.HasPrefix(path, "/System/") {
				continue
			}
			dir := filepath.Dir(path)
			if !seenDir[dir] {
				seenDir[dir] = true
				dirs = append(dirs, dir)
			}
			queue = append(queue, path)
		}
	}
	return dirs
}

type commitFixture struct {
	h             *commitNono
	repo, profile string
}

func (c *commitNono) fixture(t *testing.T) *commitFixture {
	t.Helper()
	caseDir, err := os.MkdirTemp(c.dir, "case")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(caseDir) })
	f := &commitFixture{h: c, repo: filepath.Join(caseDir, "repo"), profile: filepath.Join(caseDir, "profile.json")}
	must(t)(execIn(caseDir, c.env, "/usr/bin/git", "init", "-q", "-b", "main", f.repo))
	for _, setting := range [][2]string{
		{"user.name", "Commit Review E2E"},
		{"user.email", signingKey},
		{"user.signingkey", signingKey},
		{"gpg.format", "openpgp"},
		{"commit.gpgsign", "true"},
		{"core.hooksPath", "/dev/null"},
	} {
		must(t)(execIn(f.repo, c.env, "/usr/bin/git", "config", setting[0], setting[1]))
	}
	f.stage(t, "note.txt", "staged text\n")
	f.writeProfile(t)
	// The signer is wired per invocation, like the host-side commit tests:
	// repo-persisted gpg.openpgp.program would also route verification
	// (git verify-commit) through the signer, which refuses it.
	c.mu.Lock()
	c.decide = nil
	c.asked = nil
	c.mu.Unlock()
	return f
}

func (f *commitFixture) git(args ...string) (string, error) {
	return execIn(f.repo, f.h.env, "/usr/bin/git", args...)
}

func (f *commitFixture) stage(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	must(t)(f.git("add", "--", name))
}

func (f *commitFixture) writeProfile(t *testing.T) {
	t.Helper()
	raw := f.h.example
	raw = bytes.ReplaceAll(raw, []byte("/Applications/Nono Approver.app"), []byte(f.h.bin))
	raw = bytes.ReplaceAll(raw, []byte("$HOME/.config/nono/gnupg-sandbox"), []byte(f.h.gs))
	raw = bytes.ReplaceAll(raw, []byte("$HOME/.gnupg/S.gpg-agent.extra"), []byte(filepath.Join(f.h.g, "S.gpg-agent")))
	var config map[string]any
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	// Append this machine's gpg binary and library directories to the
	// documented grants; the example cannot list every installation.
	sandbox := config["command_policies"].(map[string]any)["commands"].(map[string]any)["git"].(map[string]any)["intercept"].([]any)[0].(map[string]any)["sandbox"].(map[string]any)
	for grant, extra := range map[string][]string{"fs_read": f.h.libDirs, "fs_read_file": {f.h.gpg}} {
		paths, ok := sandbox[grant].([]any)
		if !ok {
			t.Fatalf("profile has no %s grant", grant)
		}
		for _, path := range extra {
			paths = append(paths, path)
		}
		sandbox[grant] = paths
	}
	marshaled, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.profile, marshaled, 0o600); err != nil {
		t.Fatal(err)
	}
}

// inSession runs a command inside a real nono session with the test profile.
// HOME selects the test home: the profile's $HOME paths, the credentials and
// the signer's approval socket all live under it.
func (f *commitFixture) inSession(script string, args ...string) (string, error) {
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + f.h.dir, "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
	return execIn(f.repo, env, "nono", append([]string{
		"run", "--profile", f.profile, "--allow-cwd", "--", "sh", "-c", script, "git",
	}, args...)...)
}

func (f *commitFixture) session(args ...string) (string, error) {
	return f.inSession(`exec git "$@"`, args...)
}

// commit runs a signed, reviewed commit inside the nono session.
func (f *commitFixture) commit(message string) (string, error) {
	return f.session("-c", "gpg.openpgp.program="+f.h.signer, "commit", "-m", message)
}

func TestCommitReviewNono(t *testing.T) {
	c := newCommitNono(t)

	t.Run("session cannot reach the commit socket", func(t *testing.T) {
		f := c.fixture(t)
		c.setDecision(func(string) bool {
			t.Error("no review may be requested for a denied socket probe")
			return false
		})
		path := filepath.Join(c.dir, ".nono-approver", socket.CommitSocket)
		if out, err := f.inSession(`exec /usr/bin/curl -qsv --noproxy '*' --max-time 3 --unix-socket "$1" http://localhost/`, path); err == nil ||
			!(strings.Contains(out, "Operation not permitted") || strings.Contains(out, "Permission denied")) {
			t.Fatalf("expected the agent session to be denied direct access to the commit socket: %v\n%s", err, out)
		}
		if n := len(c.prompts()); n != 0 {
			t.Fatalf("got %d reviews for a denied socket probe", n)
		}
	})

	t.Run("approved commit is signed", func(t *testing.T) {
		f := c.fixture(t)
		c.setDecision(func(details string) bool {
			if !strings.Contains(details, "Changed files (1)") || !strings.Contains(details, `Added "note.txt"`) ||
				!strings.Contains(details, "Reviewed by nono") {
				return false
			}
			// The viewer trees exist only while the review is open.
			c.mu.Lock()
			viewer := c.viewer
			c.mu.Unlock()
			if data, err := os.ReadFile(filepath.Join(viewer.After, "note.txt")); err != nil || string(data) != "staged text\n" {
				t.Errorf("viewer tree content = %q, %v", data, err)
			}
			if _, err := os.Stat(filepath.Join(viewer.Before, "note.txt")); !os.IsNotExist(err) {
				t.Errorf("parent side unexpectedly holds the first-commit file: %v", err)
			}
			return true
		})
		if out, err := f.commit("Reviewed by nono"); err != nil {
			t.Fatalf("reviewed commit failed: %v\n%s", err, out)
		}
		must(t)(f.git("verify-commit", "HEAD"))
		if prompts := c.prompts(); len(prompts) != 1 {
			t.Fatalf("wanted one commit review, got %d:\n%s", len(prompts), strings.Join(prompts, "\n"))
		}
	})

	t.Run("denied commit creates nothing", func(t *testing.T) {
		f := c.fixture(t)
		c.setDecision(func(string) bool { return false })
		out, err := f.commit("Denied")
		if err == nil || !strings.Contains(out, "signing review refused") {
			t.Fatalf("expected a refused commit: %v\n%s", err, out)
		}
		if _, err := f.git("rev-parse", "--verify", "-q", "HEAD"); err == nil {
			t.Fatal("a commit exists after denial")
		}
	})

	t.Run("git outside the commit intercept", func(t *testing.T) {
		f := c.fixture(t)
		if out, err := f.session("--version"); err != nil || !strings.Contains(out, "git version") {
			t.Fatalf("git --version outside the intercept: %v\n%s", err, out)
		}
		if n := len(c.prompts()); n != 0 {
			t.Fatalf("git --version asked for %d reviews", n)
		}
	})
}
