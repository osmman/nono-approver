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
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/osmman/nono-approver/internal/pushreview"
	"github.com/osmman/nono-approver/internal/review"
	"github.com/osmman/nono-approver/internal/socket"
)

type pushHarness struct {
	dir, app string
	env      []string
	example  []byte
	mu       sync.Mutex
	decide   func() bool
	asked    []review.Prompt
}

func newPushHarness(t *testing.T) *pushHarness {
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
	example, err := os.ReadFile(filepath.Join(root, "examples", "push-review.json"))
	if err != nil {
		t.Fatal(err)
	}
	build := filepath.Join(root, "build")
	if err := os.MkdirAll(build, 0755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(build, "e2e-p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	physicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	dir = physicalDir
	contents := filepath.Join(dir, "Nono Approver.app", "Contents")
	app := filepath.Join(contents, "MacOS", "nono-approver")
	transport := filepath.Join(contents, "Resources", "push-transport")
	for _, path := range []string{filepath.Dir(app), filepath.Join(transport, "refs"), filepath.Join(transport, "objects")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(transport, "HEAD"), []byte("ref: refs/heads/transport\n"), 0600); err != nil {
		t.Fatal(err)
	}
	must(t)(execIn(root, os.Environ(), "go", "build", "-ldflags", "-X 'main.pushTestHome="+dir+"'", "-o", app, "."))
	h := &pushHarness{dir: dir, app: app, example: example, env: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
	}}
	l, err := socket.ListenPush(dir)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: pushreview.Handler(filepath.Dir(l.Addr().String()), func(_ context.Context, prompt review.Prompt) bool {
		h.mu.Lock()
		h.asked = append(h.asked, prompt)
		decide := h.decide
		h.mu.Unlock()
		return decide != nil && decide()
	})}
	go server.Serve(l)
	t.Cleanup(func() { _ = server.Close() })
	return h
}

type pushFixture struct {
	harness               *pushHarness
	repo, remote, profile string
	base, first, tip      string
}

func (h *pushHarness) fixture(t *testing.T) *pushFixture {
	t.Helper()
	dir, err := os.MkdirTemp(h.dir, "case")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &pushFixture{
		harness: h,
		repo:    filepath.Join(dir, "repo"),
		remote:  filepath.Join(dir, "remote"),
		profile: filepath.Join(dir, "profile.json"),
	}
	must(t)(execIn(dir, h.env, "/usr/bin/git", "init", "-q", "-b", "main", f.repo))
	must(t)(execIn(dir, h.env, "/usr/bin/git", "init", "-q", "--bare", "-b", "main", f.remote))
	must(t)(f.git(f.repo, "config", "user.name", "Push Review E2E"))
	must(t)(f.git(f.repo, "config", "user.email", "push-review@example.invalid"))
	must(t)(f.git(f.repo, "config", "core.hooksPath", "/dev/null"))
	must(t)(f.git(f.repo, "remote", "add", "origin", f.remote))
	must(t)(f.git(f.repo, "commit", "-qm", "remote base", "--allow-empty"))
	must(t)(f.git(f.repo, "push", "-q", "origin", "main:main"))
	f.base = f.rev(t, f.repo, "HEAD")
	must(t)(f.git(f.repo, "switch", "-qc", "feature"))
	must(t)(f.git(f.repo, "commit", "-qm", "first outgoing commit", "--allow-empty"))
	f.first = f.rev(t, f.repo, "HEAD")
	must(t)(f.git(f.repo, "commit", "-qm", "second outgoing commit", "--allow-empty"))
	f.tip = f.rev(t, f.repo, "HEAD")
	f.writeProfile(t)
	h.mu.Lock()
	h.decide = nil
	h.asked = nil
	h.mu.Unlock()
	return f
}

func (f *pushFixture) git(dir string, args ...string) (string, error) {
	return execIn(dir, f.harness.env, "/usr/bin/git", args...)
}

func (f *pushFixture) rev(t *testing.T, dir, ref string) string {
	t.Helper()
	out, err := f.git(dir, "rev-parse", "--verify", ref)
	must(t)(out, err)
	return strings.TrimSpace(out)
}

func (f *pushFixture) writeProfile(t *testing.T, otherRemotes ...string) {
	t.Helper()
	bundle, _ := json.Marshal(filepath.Join(f.harness.dir, "Nono Approver.app"))
	remote, _ := json.Marshal(f.remote)
	raw := bytes.ReplaceAll(f.harness.example, []byte("/Applications/Nono Approver.app"), bundle[1:len(bundle)-1])
	raw = bytes.ReplaceAll(raw, []byte(`"/absolute/path/to/remote.git"`), remote)
	if len(otherRemotes) != 0 {
		var config map[string]any
		if err := json.Unmarshal(raw, &config); err != nil {
			t.Fatal(err)
		}
		policies := config["command_policies"].(map[string]any)
		git := policies["commands"].(map[string]any)["git"].(map[string]any)
		push := git["intercept"].([]any)[0].(map[string]any)
		sandbox := push["sandbox"].(map[string]any)
		for _, grant := range []string{"fs_read", "fs_write"} {
			paths := sandbox[grant].([]any)
			for _, destination := range otherRemotes {
				paths = append(paths, destination)
			}
			sandbox[grant] = paths
		}
		var err error
		raw, err = json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(f.profile, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func (f *pushFixture) run(args ...string) (string, error) {
	return f.inSession(`exec git "$@"`, args...)
}

func (f *pushFixture) inSession(script string, args ...string) (string, error) {
	return execIn(f.repo, f.harness.env, "nono", append([]string{
		"run", "--profile", f.profile, "--allow-cwd", "--", "sh", "-c", script, "git",
	}, args...)...)
}

func (f *pushFixture) setDecision(decide func() bool) {
	f.harness.mu.Lock()
	f.harness.decide = decide
	f.harness.mu.Unlock()
}

func (f *pushFixture) prompts() []review.Prompt {
	f.harness.mu.Lock()
	defer f.harness.mu.Unlock()
	return append([]review.Prompt(nil), f.harness.asked...)
}

func (f *pushFixture) assertRemote(t *testing.T, want string) {
	t.Helper()
	if got := f.rev(t, f.remote, "refs/heads/main"); got != want {
		t.Fatalf("remote main = %s, want %s", got, want)
	}
}

func TestPushReviewNono(t *testing.T) {
	h := newPushHarness(t)
	allow := func() bool { return true }
	t.Run("approved and no-op", func(t *testing.T) {
		f := h.fixture(t)
		f.setDecision(allow)
		path := filepath.Join(h.dir, ".nono-approver", socket.PushSocket)
		if out, err := f.inSession(`exec /usr/bin/curl -qsv --noproxy '*' --max-time 3 --unix-socket "$1" http://localhost/`, path); err == nil || !(strings.Contains(out, "Operation not permitted") || strings.Contains(out, "Permission denied")) {
			t.Fatalf("expected the agent session to be denied direct access to the push socket: %v\n%s", err, out)
		}
		if out, err := f.run("--version"); err != nil || !strings.Contains(out, "git version") {
			t.Fatalf("git outside the push intercept: %v\n%s", err, out)
		}
		must(t)(f.run("push", "origin", "feature:main"))
		f.assertRemote(t, f.tip)
		must(t)(f.run("push", "origin", "feature:main"))
		prompts := f.prompts()
		if len(prompts) != 1 || prompts[0].Kind != review.Push {
			t.Fatalf("wanted one push review and no prompt for the no-op, got %#v", prompts)
		}
		details := prompts[0].Details()
		for _, line := range []string{
			"Destination: " + strconv.QuoteToASCII(f.remote),
			`Destination ref: "refs/heads/main"`,
			"Remote tip: " + f.base,
			`Source ref: "refs/heads/feature"`,
			"New tip: " + f.tip,
			f.first + `  "first outgoing commit"` + "\n" + f.tip + `  "second outgoing commit"`,
		} {
			if !strings.Contains(details, line) {
				t.Errorf("push review missing %q:\n%s", line, details)
			}
		}
	})
	t.Run("denied", func(t *testing.T) {
		f := h.fixture(t)
		f.setDecision(func() bool { return false })
		if out, err := f.run("push", "origin", "feature:main"); err == nil || !strings.Contains(out, "push was not approved") {
			t.Fatalf("expected reviewed denial: %v\n%s", err, out)
		}
		f.assertRemote(t, f.base)
		if n := len(f.prompts()); n != 1 {
			t.Fatalf("got %d prompts, want one", n)
		}
	})
	for _, tc := range []struct {
		name       string
		reachedNew bool
	}{
		{"remote tip changed to another ancestor", false},
		{"remote independently reached the proposed tip", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := h.fixture(t)
			moved := f.first
			if tc.reachedNew {
				moved = f.tip
			}
			f.setDecision(func() bool {
				out, err := f.git(f.repo, "push", "-q", "origin", moved+":refs/heads/main")
				if err != nil {
					t.Errorf("moving remote tip: %v\n%s", err, out)
				}
				return err == nil
			})
			if out, err := f.run("push", "origin", "feature:main"); err == nil {
				t.Fatalf("push succeeded with stale remote tip:\n%s", out)
			}
			f.assertRemote(t, moved)
			if n := len(f.prompts()); n != 1 {
				t.Fatalf("got %d prompts, want one", n)
			}
		})
	}
	t.Run("source tip advanced during review", func(t *testing.T) {
		f := h.fixture(t)
		f.setDecision(func() bool {
			out, err := f.git(f.repo, "commit", "-qm", "unreviewed third commit", "--allow-empty")
			if err != nil {
				t.Errorf("moving source tip: %v\n%s", err, out)
			}
			return err == nil
		})
		if out, err := f.run("push", "origin", "feature:main"); err == nil || !strings.Contains(out, "source branch changed") {
			t.Fatalf("expected a stale-source denial: %v\n%s", err, out)
		}
		f.assertRemote(t, f.base)
		if n := len(f.prompts()); n != 1 {
			t.Fatalf("got %d prompts, want one", n)
		}
	})
	t.Run("configured destination changed during review", func(t *testing.T) {
		f := h.fixture(t)
		alternate := filepath.Join(filepath.Dir(f.remote), "alternate")
		must(t)(f.git(f.repo, "clone", "--bare", "--quiet", f.remote, alternate))
		f.writeProfile(t, alternate)
		f.setDecision(func() bool {
			out, err := f.git(f.repo, "remote", "set-url", "--push", "origin", alternate)
			if err != nil {
				t.Errorf("changing the push destination: %v\n%s", err, out)
			}
			return err == nil
		})
		if out, err := f.run("push", "origin", "feature:main"); err == nil || !strings.Contains(out, "push destination changed") {
			t.Fatalf("expected changed destination denial: %v\n%s", err, out)
		}
		f.assertRemote(t, f.base)
		if got := f.rev(t, alternate, "refs/heads/main"); got != f.base {
			t.Errorf("alternate destination changed to %s, want %s", got, f.base)
		}
		if n := len(f.prompts()); n != 1 {
			t.Fatalf("got %d prompts, want one", n)
		}
	})
	t.Run("unsupported push modes", func(t *testing.T) {
		f := h.fixture(t)
		f.setDecision(allow)
		if out, err := f.inSession("exec /usr/bin/git --version"); err == nil {
			t.Fatalf("the outer session could invoke the pinned binary directly:\n%s", out)
		}
		for _, args := range [][]string{
			{"push", "--force", "origin", "feature:main"},
			{"push", "--mirror", "origin"},
			{"push", "origin", ":main"},
			{"push", "origin", "feature:main", "main:other"},
			{"-C", ".", "push", "origin", "feature:main"},
		} {
			if out, err := f.run(args...); err == nil {
				t.Fatalf("git %v succeeded:\n%s", args, out)
			}
		}
		refs, err := f.git(f.remote, "for-each-ref", "--format=%(refname) %(objectname)")
		if err != nil || strings.TrimSpace(refs) != "refs/heads/main "+f.base {
			t.Fatalf("unsupported pushes changed remote refs: %v\n%s", err, refs)
		}
		if n := len(f.prompts()); n != 0 {
			t.Fatalf("unsupported requests reached the dialog %d times", n)
		}
	})
	t.Run("plain git push with upstream", func(t *testing.T) {
		f := h.fixture(t)
		f.setDecision(allow)
		must(t)(f.git(f.repo, "update-ref", "refs/heads/main", f.tip, f.base))
		must(t)(f.git(f.repo, "switch", "-q", "main"))
		must(t)(f.git(f.repo, "branch", "-q", "--set-upstream-to=origin/main", "main"))
		must(t)(f.run("push"))
		f.assertRemote(t, f.tip)
		if n := len(f.prompts()); n != 1 {
			t.Fatalf("got %d prompts, want one", n)
		}
	})
}
