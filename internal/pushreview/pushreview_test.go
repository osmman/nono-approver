package pushreview

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/osmman/nono-approver/internal/review"
)

func TestPushGrantDisplaysVerifiedUpdate(t *testing.T) {
	update, first := pushFixture(t)
	h := Handler(t.TempDir(), func(_ context.Context, prompt review.Prompt) bool {
		if prompt.Kind != review.Push {
			t.Errorf("kind = %q", prompt.Kind)
		}
		for _, want := range []string{`Destination: "ssh://git@example.com/project.git"`, `Source ref: "refs/heads/source"`,
			`Destination ref: "refs/heads/target"`, "Worktree: \"" + update.Worktree + "\"", "Remote tip: " + update.OldOID,
			"New tip: " + update.NewOID, first + `  "first"`, update.NewOID + `  "second\tline"`} {
			if !strings.Contains(prompt.Details(), want) {
				t.Errorf("prompt does not display %q in %q", want, prompt.Details())
			}
		}
		return true
	})
	if err := requestGrant(t.Context(), handlerTransport(h.ServeHTTP), update); err != nil {
		t.Fatal(err)
	}
}

func TestPushGrantRechecksRefAfterApproval(t *testing.T) {
	update, _ := pushFixture(t)
	h := Handler(t.TempDir(), func(_ context.Context, _ review.Prompt) bool {
		fixtureGit(t, update.Worktree, "update-ref", update.SourceRef, update.OldOID)
		return true
	})
	body, _ := json.Marshal(update)
	if got := recordRequest(t.Context(), h, body).Code; got != http.StatusConflict {
		t.Fatalf("response status = %d, want %d", got, http.StatusConflict)
	}
}

func TestPushReviewRefusesParallelReviewAndExpiredGrant(t *testing.T) {
	update, _ := pushFixture(t)
	arrived := make(chan struct{})
	h := Handler(t.TempDir(), func(ctx context.Context, _ review.Prompt) bool {
		close(arrived)
		<-ctx.Done()
		return true
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := make(chan int, 1)
	body, _ := json.Marshal(update)
	go func() { first <- recordRequest(ctx, h, body).Code }()
	select {
	case <-arrived:
	case status := <-first:
		t.Fatalf("first request finished before review started (HTTP %d)", status)
	case <-time.After(5 * time.Second):
		t.Fatal("review did not start")
	}
	if got := recordRequest(t.Context(), h, body).Code; got != http.StatusServiceUnavailable {
		t.Errorf("parallel request status = %d", got)
	}
	cancel()
	select {
	case got := <-first:
		if got != http.StatusConflict {
			t.Errorf("canceled request status = %d", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("review did not honor cancellation")
	}
}

func TestPushReviewRefusesInvalidUpdate(t *testing.T) {
	update := Update{
		Worktree: "/worktree", Destination: "/remote.git", SourceRef: "refs/heads/source", DestinationRef: "refs/heads/target",
		OldOID: strings.Repeat("1", 40), NewOID: strings.Repeat("2", 40),
	}
	encoded, _ := json.Marshal(update)
	h := Handler(t.TempDir(), func(context.Context, review.Prompt) bool {
		t.Error("invalid update opened review")
		return true
	})
	for name, body := range map[string][]byte{
		"duplicate":   append([]byte(`{"destination":"other",`), encoded[1:]...),
		"trailing":    append(bytes.Clone(encoded), []byte(`{}`)...),
		"oversized":   bytes.Repeat([]byte{' '}, maxRequestBytes+1),
		"new branch":  bytes.Replace(encoded, []byte(update.OldOID), bytes.Repeat([]byte{'0'}, 40), 1),
		"delete":      bytes.Replace(encoded, []byte(update.NewOID), bytes.Repeat([]byte{'0'}, 40), 1),
		"no-op":       bytes.Replace(encoded, []byte(update.OldOID), []byte(update.NewOID), 1),
		"tag":         bytes.Replace(encoded, []byte(update.DestinationRef), []byte("refs/tags/target"), 1),
		"control":     bytes.Replace(encoded, []byte(update.Destination), []byte(`host\nother`), 1),
		"invalid utf": bytes.Replace(encoded, []byte(update.Destination), []byte{0xff}, 1),
	} {
		t.Run(name, func(t *testing.T) {
			if got := recordRequest(t.Context(), h, body).Code; got != http.StatusBadRequest {
				t.Fatalf("response status = %d, want %d", got, http.StatusBadRequest)
			}
		})
	}
}

func TestPushClientRejectsDifferentOrMalformedGrant(t *testing.T) {
	update := Update{Destination: "/remote.git"}
	other := Update{Destination: "/other.git"}
	wrongBody, _ := json.Marshal(other)
	for name, respond := range map[string]func(string) (string, string){
		"different destination": func(string) (string, string) { return grantType, digest(wrongBody) },
		"extra data":            func(expected string) (string, string) { return grantType, expected + "\n" },
		"wrong type":            func(expected string) (string, string) { return requestType, expected },
	} {
		t.Run(name, func(t *testing.T) {
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				mime, grant := respond(digest(body))
				w.Header().Set("Content-Type", mime)
				_, _ = io.WriteString(w, grant)
			})
			if err := requestGrant(t.Context(), handlerTransport(h), update); err == nil {
				t.Fatal("accepted invalid grant")
			}
		})
	}
}

type handlerTransport http.HandlerFunc

func (h handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	h(w, r)
	return w.Result(), nil
}

func recordRequest(ctx context.Context, h http.Handler, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	r.Header.Set("Content-Type", requestType)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func pushFixture(t *testing.T) (Update, string) {
	t.Helper()
	worktree, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, worktree, "init", "--initial-branch=source")
	fixtureGit(t, worktree, "commit", "--allow-empty", "-m", "base")
	old := fixtureGit(t, worktree, "rev-parse", "HEAD")
	fixtureGit(t, worktree, "commit", "--allow-empty", "-m", "first")
	first := fixtureGit(t, worktree, "rev-parse", "HEAD")
	fixtureGit(t, worktree, "commit", "--allow-empty", "-m", "second\tline")
	return Update{
		Worktree: worktree, Destination: "ssh://git@example.com/project.git", SourceRef: "refs/heads/source", DestinationRef: "refs/heads/target",
		OldOID: old, NewOID: fixtureGit(t, worktree, "rev-parse", "HEAD"),
	}, first
}

func fixtureGit(t *testing.T, worktree string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "/usr/bin/git", append([]string{"-c", "user.name=Push Test", "-c", "user.email=test@example.com"}, args...)...)
	cmd.Dir = worktree
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + worktree, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}
