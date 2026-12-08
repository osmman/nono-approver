package commitreview

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/osmman/nono-approver/internal/review"
)

// Handler serves POST /commit-review for nono-commit-signer. The worktree
// comes from the signer's working directory; it only selects where to look
// up objects, which are verified by hash, and the branch shown in the dialog.
// scratchDir must be private to the app (not writable by any sandbox). A
// configured viewer adds a button that opens an external diff tool on the
// verified file trees; without one the dialog's embedded diff stands alone.
func Handler(scratchDir string, viewer review.DiffViewer, decide func(context.Context, review.Prompt) bool) http.Handler {
	// One review at a time; a second signer gets a clear refusal, not a queue.
	busy := make(chan struct{}, 1)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/commit-review" || r.Header.Get("Content-Type") != "application/octet-stream" {
			http.Error(w, "expected a commit signing request", http.StatusBadRequest)
			return
		}
		root, err := worktree(r.Header.Get("X-Nono-Worktree"), scratchDir)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		selector := r.Header.Get("X-Nono-Key")
		key, err := base64.RawURLEncoding.DecodeString(selector)
		if err != nil || len(key) == 0 || len(key) > 512 || !utf8.Valid(key) {
			http.Error(w, "invalid signing key selector", http.StatusBadRequest)
			return
		}
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		default:
			http.Error(w, "another commit review is open", http.StatusServiceUnavailable)
			return
		}
		deadline := time.Now().Add(1795 * time.Second) // Reply within the signer's thirty-minute budget.
		ctx, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPayloadBytes))
		if err != nil {
			http.Error(w, "invalid or oversized commit payload", http.StatusBadRequest)
			return
		}
		prompt, recheck, done, err := previewAt(ctx, root, scratchDir, viewer, string(key), body)
		if err != nil {
			// Git details stay in the host log, not in the sandboxed caller's output.
			log.Printf("commit review refused: %.240q", err.Error())
			http.Error(w, "unsupported or unverifiable commit; see the approver log", http.StatusUnprocessableEntity)
			return
		}
		defer done()
		digest := fmt.Sprintf("%x", sha256.Sum256(body))
		if !decide(ctx, prompt) {
			http.Error(w, "commit signing was not approved", http.StatusForbidden)
			return
		}
		if recheck(ctx) != nil || ctx.Err() != nil || !time.Now().Before(deadline) {
			http.Error(w, "branch changed or review expired", http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"decision": "granted", "sha256": digest, "key": selector})
	})
}

func worktree(hint, scratchDir string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(hint)
	path := string(raw)
	if err != nil || !utf8.ValidString(path) || !filepath.IsAbs(path) {
		return "", errors.New("invalid worktree")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != filepath.Clean(path) {
		return "", errors.New("worktree must be an existing physical path")
	}
	if rel, err := filepath.Rel(resolved, scratchDir); err == nil && filepath.IsLocal(rel) {
		return "", errors.New("worktree must not contain the approver's directory")
	}
	return resolved, nil
}

// previewAt opens the worktree's Git directories once; all reads, including
// the recheck after the dialog, go through these handles. With a configured
// viewer it also materializes the verified file trees into a private
// per-review directory that is removed when the review finishes.
func previewAt(ctx context.Context, root, scratchDir string, viewer review.DiffViewer, key string, payload []byte) (prompt review.Prompt, recheck func(context.Context) error, done func(), err error) {
	gitDir, commonDir, err := gitDirs(root)
	if err != nil {
		return review.Prompt{}, nil, nil, err
	}
	meta, err := os.OpenRoot(gitDir)
	if err != nil {
		return review.Prompt{}, nil, nil, err
	}
	store, err := os.OpenRoot(commonDir)
	if err != nil {
		meta.Close()
		return review.Prompt{}, nil, nil, err
	}
	done = func() { meta.Close(); store.Close() }
	if len(viewer.Command) > 0 {
		viewDir, err := os.MkdirTemp(scratchDir, "nono-view-")
		if err != nil {
			done()
			return review.Prompt{}, nil, nil, errors.New("cannot create private diff viewer directory")
		}
		viewer.Before, viewer.After = filepath.Join(viewDir, "before"), filepath.Join(viewDir, "after")
		cleanup := done
		done = func() { cleanup(); _ = os.RemoveAll(viewDir) }
	}
	prompt, recheck, err = preview(ctx, root, meta, store, scratchDir, viewer, key, payload)
	if err != nil {
		done()
		return review.Prompt{}, nil, nil, err
	}
	return prompt, recheck, done, nil
}
