package pushreview

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/osmman/nono-approver/internal/commitreview"
	"github.com/osmman/nono-approver/internal/review"
	"github.com/osmman/nono-approver/internal/socket"
)

const (
	endpoint        = "/push-review"
	requestType     = "application/json"
	grantType       = "text/plain; charset=utf-8"
	maxRequestBytes = 32 << 10
	reviewTimeout   = 115 * time.Second
	clientTimeout   = 2 * time.Minute
)

// Update identifies one proposed update of an existing remote branch.
type Update struct {
	Worktree       string `json:"worktree"`
	Destination    string `json:"destination"`
	SourceRef      string `json:"source_ref"`
	DestinationRef string `json:"destination_ref"`
	OldOID         string `json:"old_oid"`
	NewOID         string `json:"new_oid"`
}

func (u Update) validate() error {
	if len(u.Worktree) > 4096 || !filepath.IsAbs(u.Worktree) || filepath.Clean(u.Worktree) != u.Worktree || !printable(u.Worktree) {
		return errors.New("push worktree must be an absolute physical path")
	}
	if u.Destination == "" || len(u.Destination) > 4096 || strings.TrimSpace(u.Destination) == "" || !printable(u.Destination) {
		return errors.New("invalid push destination")
	}
	if !commitreview.ValidPushBranch(u.SourceRef) || !commitreview.ValidPushBranch(u.DestinationRef) {
		return errors.New("push source and destination must name fully qualified branches")
	}
	if !commitreview.ValidPushOID(u.OldOID) || !commitreview.ValidPushOID(u.NewOID) || u.OldOID == u.NewOID {
		return errors.New("push requires two different exact lowercase SHA-1 commit IDs")
	}
	return nil
}

func printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) == -1
}

// Handler serves push reviews on the private socket. decide must honor context cancellation.
func Handler(scratchDir string, decide func(context.Context, review.Prompt) bool) http.Handler {
	busy := make(chan struct{}, 1)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != endpoint || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.Header.Get("Content-Type") != requestType {
			http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), reviewTimeout)
		defer cancel()
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
		var update Update
		if err != nil || json.Unmarshal(body, &update) != nil {
			http.Error(w, "malformed or oversized push review request", http.StatusBadRequest)
			return
		}
		// Use the client's exact encoding so duplicate keys and substituted bytes fail closed.
		canonical, _ := json.Marshal(update)
		if !bytes.Equal(body, canonical) {
			http.Error(w, "malformed push review request", http.StatusBadRequest)
			return
		}
		if err := update.validate(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		default:
			http.Error(w, "another push review is open", http.StatusServiceUnavailable)
			return
		}
		commits, recheck, err := commitreview.PreparePushHistory(ctx, update.Worktree, scratchDir, update.SourceRef, update.OldOID, update.NewOID)
		if err != nil {
			log.Printf("push review refused: %.240q", err.Error())
			http.Error(w, "unsupported or unverifiable push; see the approver log", http.StatusUnprocessableEntity)
			return
		}
		if ctx.Err() != nil || decide == nil || !decide(ctx, pushPrompt(update, commits)) {
			http.Error(w, "push was not approved", http.StatusForbidden)
			return
		}
		deadline, _ := ctx.Deadline()
		if recheck() != nil || ctx.Err() != nil || !time.Now().Before(deadline) {
			http.Error(w, "source branch changed or push review expired", http.StatusConflict)
			return
		}
		w.Header().Set("Content-Type", grantType)
		_, _ = io.WriteString(w, digest(body))
	})
}

func pushPrompt(update Update, commits []commitreview.PushCommit) review.Prompt {
	var outgoing strings.Builder
	for _, commit := range commits {
		fmt.Fprintf(&outgoing, "%s  %s\n", commit.OID, commit.Subject)
	}
	return review.Prompt{
		Kind:    review.Push,
		Summary: "Fast-forward branch update",
		Sections: []review.Section{
			{Title: "Branch update", Fields: []review.Field{
				{Label: "Destination", Value: strconv.QuoteToASCII(update.Destination)},
				{Label: "Destination ref", Value: strconv.QuoteToASCII(update.DestinationRef)},
				{Label: "Remote tip", Value: update.OldOID},
				{Label: "Worktree", Value: strconv.QuoteToASCII(update.Worktree)},
				{Label: "Source ref", Value: strconv.QuoteToASCII(update.SourceRef)},
				{Label: "New tip", Value: update.NewOID},
			}},
			{Title: "Outgoing commits", Text: outgoing.String()},
		},
	}
}

// Authorize waits for a grant bound to this request over the approver's private socket.
func Authorize(ctx context.Context, home string, update Update) error {
	if err := update.validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	transport, err := socket.PrivateTransport(home, socket.PushSocket)
	if err != nil {
		return err
	}
	defer transport.CloseIdleConnections()
	return requestGrant(ctx, transport, update)
}

func requestGrant(ctx context.Context, transport http.RoundTripper, update Update) error {
	client := &http.Client{
		Transport:     transport,
		Timeout:       clientTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	body, _ := json.Marshal(update)
	if len(body) > maxRequestBytes {
		return errors.New("push review request exceeds size limit")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", requestType)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		return errors.New("push was not approved")
	case http.StatusUnprocessableEntity:
		return errors.New("unsupported or unverifiable push; see the approver log")
	case http.StatusConflict:
		return errors.New("source branch changed or push review expired")
	case http.StatusServiceUnavailable:
		return errors.New("another push review is open")
	default:
		return fmt.Errorf("push review refused (HTTP %d)", resp.StatusCode)
	}
	expected := digest(body)
	grant, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(expected)+1)))
	if err != nil || resp.Header.Get("Content-Type") != grantType || string(grant) != expected {
		return errors.New("invalid push approval or digest mismatch")
	}
	return ctx.Err()
}

func digest(body []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(body))
}
