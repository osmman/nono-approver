package commitreview

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/osmman/nono-approver/internal/review"
)

func TestSigningEndpointBindsDisplayedSnapshot(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
		out, err := cmd.Output()
		if failed, ok := err.(*exec.ExitError); ok {
			t.Fatalf("git %v: %s", args, failed.Stderr)
		}
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write("note.txt", "reviewed content\n")
	git("add", "--", "note.txt")
	identity := "Reviewer <reviewer@example.org> 1700000000 +0000"
	const message = "Reviewed subject\n\nChanges\nSigning key: attacker text\n"
	body := fmt.Sprintf("tree %s\nauthor %s\ncommitter %s\n\n%s", git("write-tree"), identity, identity, message)
	post := func(ctx context.Context, h http.Handler, hint string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/commit-review", strings.NewReader(body)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-Nono-Worktree", base64.RawURLEncoding.EncodeToString([]byte(hint)))
		r.Header.Set("X-Nono-Key", base64.RawURLEncoding.EncodeToString([]byte("key for fixture")))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	viewer, err := newDiffViewer("opendiff", []string{"/usr/bin/opendiff"})
	if err != nil {
		t.Fatal(err)
	}
	var seen review.Prompt
	h := Handler(t.TempDir(), viewer, func(_ context.Context, prompt review.Prompt) bool {
		seen = prompt
		if prompt.Kind != review.Commit || prompt.Summary != `Sign this commit on "main"?` {
			t.Errorf("unexpected prompt kind %q or summary %q", prompt.Kind, prompt.Summary)
		}
		if prompt.DiffViewer.Label != "opendiff" ||
			len(prompt.DiffViewer.Command) != 3 || prompt.DiffViewer.Command[1] != review.BeforePlaceholder ||
			prompt.DiffViewer.Before == "" || filepath.Dir(prompt.DiffViewer.Before) != filepath.Dir(prompt.DiffViewer.After) {
			t.Errorf("unexpected diff viewer: %+v", prompt.DiffViewer)
		}
		if len(prompt.Sections) != 3 {
			t.Fatalf("unexpected sections: %+v", prompt.Sections)
		}
		messageSection, signing, changes := prompt.Sections[0], prompt.Sections[1], prompt.Sections[2]
		if messageSection.Title != "Commit message" || messageSection.Text != message ||
			len(messageSection.Fields) != 0 {
			t.Errorf("unexpected message section: %+v", messageSection)
		}
		if signing.Title != "Signing details" || len(signing.Fields) != 6 ||
			signing.Fields[0] != (review.Field{Label: "Signing key", Value: `"key for fixture"`}) ||
			signing.Fields[2] != (review.Field{Label: "Branch", Value: `"refs/heads/main"`}) {
			t.Errorf("unexpected signing section: %+v", signing)
		}
		if changes.Title != "Changes" ||
			!strings.Contains(changes.Text, "Changed files (1)") || !strings.Contains(changes.Text, `Added "note.txt"`) ||
			strings.Contains(changes.Text, "+reviewed content") {
			t.Errorf("unexpected changes section: %+v", changes)
		}
		// The unborn branch has no parent, so the added file exists only on the after side.
		if _, err := os.Stat(filepath.Join(prompt.DiffViewer.Before, "note.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("parent side unexpectedly holds the added file: %v", err)
		}
		if data, err := os.ReadFile(filepath.Join(prompt.DiffViewer.After, "note.txt")); err != nil || string(data) != "reviewed content\n" {
			t.Errorf("unexpected viewer tree content %q: %v", data, err)
		}
		write("note.txt", "changed while dialog was open\n")
		write(".git/COMMIT_EDITMSG", "replacement message\n")
		git("add", "--", "note.txt")
		return true
	})
	ctx := context.Background()
	if w := post(ctx, h, dir+"-missing"); w.Code != http.StatusBadRequest {
		t.Fatalf("accepted a nonexistent worktree: %d", w.Code)
	}
	if w := post(ctx, Handler(filepath.Join(dir, ".git"), review.DiffViewer{}, nil), dir); w.Code != http.StatusBadRequest {
		t.Fatalf("accepted a worktree containing the approver's directory: %d", w.Code)
	}
	w := post(ctx, h, dir)
	var decision struct{ Decision, SHA256 string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &decision) != nil ||
		decision.Decision != "granted" || decision.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(body))) {
		t.Fatalf("did not bind approval to original bytes: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Dir(seen.DiffViewer.Before)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("viewer trees survived the finished review: %v", err)
	}

	dropped, disconnect := context.WithCancel(ctx)
	defer disconnect()
	h = Handler(t.TempDir(), review.DiffViewer{}, func(context.Context, review.Prompt) bool {
		disconnect()
		return true
	})
	if w := post(dropped, h, dir); w.Code == http.StatusOK {
		t.Fatal("returned a grant after the signer disconnected")
	}

	h = Handler(t.TempDir(), review.DiffViewer{}, func(context.Context, review.Prompt) bool {
		// Both branches are unborn, so comparing commit IDs alone misses this.
		git("symbolic-ref", "HEAD", "refs/heads/other")
		return true
	})
	if w := post(ctx, h, dir); w.Code != http.StatusConflict {
		t.Fatalf("accepted a branch switch: %d %s", w.Code, w.Body.String())
	}
}
