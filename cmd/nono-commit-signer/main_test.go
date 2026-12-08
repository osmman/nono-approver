package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/osmman/nono-approver/internal/commitreview"
	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/osmman/nono-approver/internal/socket"
)

const fixtureMessage = "Review fixture\n\nEntire body, first line.\nEntire body, last line.\n"

// Git launches this test executable as gpg.program; only the test binary
// invokes the real host handler in memory and substitutes fake GPG.
func TestMain(m *testing.M) {
	if os.Getenv("NONO_SIGNER_TEST_CHILD") == "1" {
		repo, capture := os.Getenv("TEST_CWD"), os.Getenv("TEST_CAPTURE")
		host := commitreview.Handler(filepath.Dir(capture), approval.DiffViewer{}, func(_ context.Context, prompt approval.Prompt) bool {
			details := prompt.Details()
			if !strings.Contains(details, fixtureMessage) || !strings.Contains(details, "Changed files (1)") ||
				!strings.Contains(details, `Added "note.txt"`) || strings.Contains(details, "unstaged text") {
				fmt.Fprintf(os.Stderr, "unexpected preview: %q\n", details)
				return false
			}
			return os.WriteFile(capture+".msg", []byte("replacement message\n"), 0600) == nil &&
				os.WriteFile(filepath.Join(repo, "note.txt"), []byte("replacement text\n"), 0600) == nil
		})
		err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, fakeReview(host.ServeHTTP).review,
			func() (string, error) { return os.Getenv("TEST_FAKE_GPG"), nil })
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type fakeReview http.HandlerFunc

func (h fakeReview) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	h(w, r)
	return w.Result(), nil
}

func (h fakeReview) review(cwd, key string, payload []byte) error {
	return requestGrant(h, cwd, key, payload)
}

func TestPrivateUnixSocket(t *testing.T) {
	home, err := os.MkdirTemp("", "na")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	l, err := socket.ListenCommit(home)
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		grant(w, b, r.Header.Get("X-Nono-Key"))
	})}
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
	err = review(home, "/worktree", "key", []byte("payload"))
	if errors.Is(err, syscall.EPERM) {
		t.Skipf("test Unix socket unavailable: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func grant(w http.ResponseWriter, b []byte, selector string) {
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"sha256":"%x","decision":"granted","key":%q}`, sha256.Sum256(b), selector)
}

func TestSignsReviewedSnapshot(t *testing.T) {
	original := bytes.Repeat([]byte{0, '\r', '\n', 0xff}, maxPayload/4)
	source := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(source, original, 0600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	service := fakeReview(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(b, original) {
			t.Error("review did not receive exact input")
		}
		if err := os.WriteFile(source, []byte("replacement"), 0600); err != nil {
			t.Error(err)
		}
		grant(w, b, r.Header.Get("X-Nono-Key"))
	})
	path := filepath.Join(t.TempDir(), "fake-gpg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec /bin/cat\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = run([]string{"--status-fd=2", "-bsau", "A User <test@example.invalid>"}, in, &out, io.Discard, service.review, func() (string, error) { return path, nil })
	if err != nil || !bytes.Equal(out.Bytes(), original) {
		t.Fatalf("fake signer did not receive the reviewed bytes: %v", err)
	}
}

func TestRefusesWithoutSigning(t *testing.T) {
	granted := fmt.Sprintf(`{"decision":"granted","sha256":"%x","key":"a2V5"}`, sha256.Sum256([]byte("payload")))
	for _, tc := range []struct {
		name, media, body string
		code              int
	}{
		{"denied", "application/json", strings.Replace(granted, "granted", "denied", 1), 200},
		{"redirect", "application/json", granted, 307},
		{"wrong status", "application/json", granted, 202},
		{"not JSON", "text/plain", granted, 200},
		{"digest mismatch", "application/json", strings.Replace(granted, `"sha256":"`, `"sha256":"0`, 1), 200},
		{"key mismatch", "application/json", strings.Replace(granted, "a2V5", "d3Jvbmc", 1), 200},
		{"ambiguous decision", "application/json", `{"decision":"denied",` + granted[1:], 200},
		{"wrong field case", "application/json", strings.Replace(granted, "sha256", "SHA256", 1), 200},
		{"extra field", "application/json", `{"ok":true,` + granted[1:], 200},
		{"trailing value", "application/json", granted + " {}", 200},
		{"large response", "application/json", granted + strings.Repeat(" ", 4096), 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := fakeReview(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/commit-review" {
					t.Error("redirect was followed")
				}
				w.Header().Set("Content-Type", tc.media)
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.code)
				io.WriteString(w, tc.body)
			})
			var out bytes.Buffer
			err := run([]string{"--status-fd=2", "-bsau", "key"}, strings.NewReader("payload"), &out, io.Discard, service.review, func() (string, error) { panic("unexpected signing") })
			if err == nil || out.Len() != 0 {
				t.Fatal("expected refusal without output")
			}
		})
	}
}

func TestRejectsBadInputBeforeReview(t *testing.T) {
	for _, args := range [][]string{
		{"--status-fd=1", "-bsau", "key"}, {"--status-fd=2", "--verify", "key"},
		{"--status-fd=2", "-bsau", "--homedir"}, {"--status-fd=2", "-bsau", ""},
		{"--status-fd=2", "-bsau", "key\nother"}, {"--status-fd=2", "-bsau", "key", "filename"},
	} {
		if err := run(args, strings.NewReader("data"), io.Discard, io.Discard, nil, nil); err == nil {
			t.Errorf("accepted argv %q", args)
		}
	}
	for _, data := range []string{"", strings.Repeat("x", maxPayload+1)} {
		if err := run([]string{"--status-fd=2", "-bsau", "key"}, strings.NewReader(data), io.Discard, io.Discard, nil, nil); err == nil {
			t.Errorf("accepted %d bytes", len(data))
		}
	}
}

func TestRealGitWithFakeGPG(t *testing.T) {
	repo := t.TempDir()
	physical, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	fake := filepath.Join(t.TempDir(), "fake-gpg")
	if err := os.WriteFile(fake, []byte(`#!/bin/sh
set -eu
[ "$#" = 4 ] && [ "$1" = "--no-textmode" ] && [ "$2" = "--status-fd=2" ] && [ "$3" = "-bsau" ] && [ "$4" = "Fixture <fixture@example.invalid>" ] || exit 1
/bin/cat > "$TEST_CAPTURE"
echo '[GNUPG:] SIG_CREATED D' >&2
echo '-----BEGIN PGP SIGNATURE-----'
echo 'fixture'
echo '-----END PGP SIGNATURE-----'
`), 0700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(t.TempDir(), "signed")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"NONO_SIGNER_TEST_CHILD=1", "TEST_CWD=" + physical, "TEST_FAKE_GPG=" + fake, "TEST_CAPTURE=" + capture}
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v: %s", args[0], err, b)
		}
		return string(b)
	}
	git("init", "--template=")
	if err := os.Mkdir(filepath.Join(repo, "subdir"), 0700); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(repo, "note.txt")
	if err := os.WriteFile(note, []byte("staged text\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "note.txt")
	if err := os.WriteFile(note, []byte("unstaged text\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(capture+".msg", []byte(fixtureMessage), 0600); err != nil {
		t.Fatal(err)
	}
	git("-C", "subdir", "-c", "gpg.format=openpgp", "-c", "gpg.openpgp.program="+self, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"commit", "-S", "-F", capture+".msg")
	for path, want := range map[string]string{note: "replacement text\n", capture + ".msg": "replacement message\n"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("review did not modify %s", path)
		}
	}
	if got := git("cat-file", "blob", "HEAD:note.txt"); got != "staged text\n" {
		t.Fatalf("commit recorded %q instead of staged text", got)
	}
	commit := git("cat-file", "commit", "HEAD")
	const sig = "gpgsig -----BEGIN PGP SIGNATURE-----\n fixture\n -----END PGP SIGNATURE-----\n"
	if !strings.Contains(commit, "\n"+sig) || !strings.HasSuffix(commit, "\n\n"+fixtureMessage) {
		t.Fatal("Git did not record the fixture signature and complete original message")
	}
	captured, err := os.ReadFile(capture)
	if err != nil || string(captured) != strings.Replace(commit, sig, "", 1) {
		t.Fatal("fake GPG input differs from the exact unsigned commit")
	}
}
