package commitreview

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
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
	body := fmt.Sprintf("tree %s\nauthor %s\ncommitter %s\n\nReviewed subject\n\nComplete message body\n", git("write-tree"), identity, identity)
	post := func(ctx context.Context, h http.Handler, hint string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/commit-review", strings.NewReader(body)).WithContext(ctx)
		r.Header.Set("Content-Type", "application/octet-stream")
		r.Header.Set("X-Nono-Worktree", base64.RawURLEncoding.EncodeToString([]byte(hint)))
		r.Header.Set("X-Nono-Key", base64.RawURLEncoding.EncodeToString([]byte("key for fixture")))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	h := Handler(t.TempDir(), func(_ context.Context, prompt review.Prompt) bool {
		details := prompt.Details
		if prompt.Title != "Sign this Git commit?" || prompt.Summary != `Branch: "refs/heads/main" · Requested OpenPGP key: "key for fixture"` {
			t.Errorf("unexpected prompt title %q or summary %q", prompt.Title, prompt.Summary)
		}
		for _, want := range []string{"key for fixture", "note.txt", "reviewed content", "Reviewed subject", "Complete message body", "main"} {
			if !strings.Contains(details, want) {
				t.Fatalf("preview missing %q: %s", want, details)
			}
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
	if w := post(ctx, Handler(filepath.Join(dir, ".git"), nil), dir); w.Code != http.StatusBadRequest {
		t.Fatalf("accepted a worktree containing the approver's directory: %d", w.Code)
	}
	w := post(ctx, h, dir)
	var decision struct{ Decision, SHA256 string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &decision) != nil ||
		decision.Decision != "granted" || decision.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(body))) {
		t.Fatalf("did not bind approval to original bytes: %d %s", w.Code, w.Body.String())
	}

	dropped, disconnect := context.WithCancel(ctx)
	defer disconnect()
	h = Handler(t.TempDir(), func(context.Context, review.Prompt) bool {
		disconnect()
		return true
	})
	if w := post(dropped, h, dir); w.Code == http.StatusOK {
		t.Fatal("returned a grant after the signer disconnected")
	}

	h = Handler(t.TempDir(), func(context.Context, review.Prompt) bool {
		// Both branches are unborn, so comparing commit IDs alone misses this.
		git("symbolic-ref", "HEAD", "refs/heads/other")
		return true
	})
	if w := post(ctx, h, dir); w.Code != http.StatusConflict {
		t.Fatalf("accepted a branch switch: %d %s", w.Code, w.Body.String())
	}
}
