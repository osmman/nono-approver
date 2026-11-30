package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/osmman/nono-approver/internal/review"
)

const (
	maxBodyBytes      = 1 << 20
	maxRequestTimeout = 10 * time.Minute       // Bound reviews even if the client hint is longer.
	timeoutMargin     = 100 * time.Millisecond // Leave room for the client to receive the response.
	maxPendingReviews = 32
	queueCapacity     = maxPendingReviews - 1 // One more request can be under review.
)

// Handler implements the unsigned nono approval webhook v1 endpoint.
// review must honor ctx cancellation; a decision returned after the deadline
// is discarded.
func Handler(decide func(context.Context, review.Prompt) bool) http.Handler {
	h := &handler{review: decide, queue: make(chan *pendingReview, queueCapacity)}
	go h.run()
	return h
}

type handler struct {
	review func(context.Context, review.Prompt) bool
	queue  chan *pendingReview
}

type pendingReview struct {
	ctx      context.Context
	deadline time.Time
	prompt   review.Prompt
	result   chan bool
}

func (h *handler) run() {
	for req := range h.queue {
		if req.ctx.Err() != nil || !time.Now().Before(req.deadline) {
			continue
		}
		approved := h.review != nil && h.review(req.ctx, req.prompt)
		if req.ctx.Err() != nil || !time.Now().Before(req.deadline) {
			approved = false
		}
		req.result <- approved
	}
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	arrivedAt := time.Now()
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if !isJSON(r.Header.Get("Content-Type")) {
		http.Error(w, "expected application/json", http.StatusUnsupportedMediaType)
		return
	}
	deadline, ok := requestDeadline(arrivedAt, r.Header.Get("X-Nono-Timeout-Secs"))
	if !ok {
		http.Error(w, "invalid X-Nono-Timeout-Secs", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithDeadline(r.Context(), deadline)
	defer cancel()

	env, err := decodeEnvelope(w, r)
	if expired(deadline) {
		writeTimeout(w, r)
		return
	}
	if err != nil || env.Backend == nil || *env.Backend == "" {
		http.Error(w, "malformed approval request", http.StatusBadRequest)
		return
	}
	prompt, supported, err := renderRequest(env.Request)
	if expired(deadline) {
		writeTimeout(w, r)
		return
	}
	if err != nil {
		http.Error(w, "malformed approval request", http.StatusBadRequest)
		return
	}
	if !supported {
		writeDecision(w, "denied", "unsupported capability_type")
		return
	}

	job := &pendingReview{
		ctx:      ctx,
		deadline: deadline,
		prompt:   prompt,
		result:   make(chan bool, 1),
	}
	if expired(deadline) {
		writeTimeout(w, r)
		return
	}
	select {
	case h.queue <- job:
	default:
		http.Error(w, "approval queue full", http.StatusServiceUnavailable)
		return
	}

	select {
	case approved := <-job.result:
		if r.Context().Err() != nil {
			return
		}
		if expired(deadline) {
			writeTimeout(w, r)
			return
		}
		if approved {
			writeDecision(w, "granted", "")
		} else {
			writeDecision(w, "denied", "")
		}
	case <-ctx.Done():
		writeTimeout(w, r)
	}
}

func requestDeadline(arrivedAt time.Time, value string) (time.Time, bool) {
	secs, err := strconv.ParseInt(value, 10, 64)
	if err != nil || secs < 1 {
		return time.Time{}, false
	}
	budget := maxRequestTimeout
	if secs <= int64(maxRequestTimeout/time.Second) {
		budget = time.Duration(secs)*time.Second - timeoutMargin
	}
	return arrivedAt.Add(budget), true
}

func expired(deadline time.Time) bool {
	return !time.Now().Before(deadline)
}

func isJSON(value string) bool {
	mediaType, _, err := mime.ParseMediaType(value)
	return err == nil && strings.EqualFold(mediaType, "application/json")
}

type envelope struct {
	Backend *string         `json:"backend"`
	Request json.RawMessage `json:"request"`
}

func decodeEnvelope(w http.ResponseWriter, r *http.Request) (envelope, error) {
	var env envelope
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err := dec.Decode(&env); err != nil {
		return env, err
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return env, errors.New("multiple JSON values")
		}
		return env, err
	}
	if len(env.Request) == 0 || bytes.Equal(bytes.TrimSpace(env.Request), []byte("null")) {
		return env, errors.New("missing request")
	}
	return env, nil
}

type requestCommon struct {
	CapabilityType *string         `json:"capability_type"`
	RequestID      *string         `json:"request_id"`
	SessionID      *string         `json:"session_id"`
	Reason         json.RawMessage `json:"reason"`
	ChildPID       *int64          `json:"child_pid"`
}

type networkRequest struct {
	requestCommon
	Host        *string   `json:"host"`
	Port        *int      `json:"port"`
	Protocol    *string   `json:"protocol"`
	ResolvedIPs []*string `json:"resolved_ips"`
}

type commandRequest struct {
	requestCommon
	Command       *string   `json:"command"`
	Args          []*string `json:"args"`
	Caller        *string   `json:"caller"`
	InterceptRule *string   `json:"intercept_rule"`
}

func (r requestCommon) details() ([]string, error) {
	if r.CapabilityType == nil || r.RequestID == nil || *r.RequestID == "" ||
		r.SessionID == nil || *r.SessionID == "" || r.ChildPID == nil || *r.ChildPID < 0 ||
		len(r.Reason) == 0 {
		return nil, errors.New("missing or invalid common request field")
	}
	var reason string
	if !bytes.Equal(bytes.TrimSpace(r.Reason), []byte("null")) {
		if err := json.Unmarshal(r.Reason, &reason); err != nil {
			return nil, errors.New("invalid reason")
		}
	}
	lines := []string{
		"Session: " + strconv.QuoteToASCII(*r.SessionID),
		"Request ID: " + strconv.QuoteToASCII(*r.RequestID),
		fmt.Sprintf("Child PID: %d", *r.ChildPID),
	}
	if reason != "" {
		lines = append(lines, "Reason: "+strconv.QuoteToASCII(reason))
	}
	return lines, nil
}

func renderRequest(raw json.RawMessage) (prompt review.Prompt, supported bool, err error) {
	var kind struct {
		CapabilityType *string `json:"capability_type"`
	}
	if err = json.Unmarshal(raw, &kind); err != nil || kind.CapabilityType == nil {
		if err == nil {
			err = errors.New("missing capability_type")
		}
		return
	}
	var lines []string
	switch *kind.CapabilityType {
	case "network":
		var req networkRequest
		if err = json.Unmarshal(raw, &req); err != nil {
			return
		}
		lines, err = req.requestCommon.details()
		if err != nil {
			return
		}
		if req.Host == nil || *req.Host == "" || req.Port == nil || *req.Port < 1 ||
			*req.Port > 65535 || req.Protocol == nil || *req.Protocol == "" {
			err = errors.New("invalid network request")
			return
		}
		prompt.Summary = "Destination: host " + strconv.QuoteToASCII(*req.Host) +
			", port " + strconv.Itoa(*req.Port) + ", protocol " + strconv.QuoteToASCII(*req.Protocol)
		lines = append(lines, prompt.Summary)
		if len(req.ResolvedIPs) > 0 {
			addresses := make([]string, len(req.ResolvedIPs))
			for i, address := range req.ResolvedIPs {
				if address == nil {
					err = errors.New("resolved_ips contains null")
					return
				}
				addresses[i] = strconv.QuoteToASCII(*address)
			}
			lines = append(lines, "Resolved addresses: "+strings.Join(addresses, ", "))
		}
		prompt.Title, supported = "Network approval", true
	case "command":
		var req commandRequest
		if err = json.Unmarshal(raw, &req); err != nil {
			return
		}
		lines, err = req.requestCommon.details()
		if err != nil {
			return
		}
		if req.Command == nil || *req.Command == "" || req.Args == nil ||
			req.Caller == nil || req.InterceptRule == nil {
			err = errors.New("invalid command request")
			return
		}
		prompt.Summary = "Command: " + strconv.QuoteToASCII(*req.Command)
		lines = append(lines, prompt.Summary)
		for i, arg := range req.Args {
			if arg == nil {
				err = errors.New("args contains null")
				return
			}
			lines = append(lines, fmt.Sprintf("argv[%d]: %s", i, strconv.QuoteToASCII(*arg)))
		}
		if *req.Caller != "" {
			lines = append(lines, "Caller: "+strconv.QuoteToASCII(*req.Caller))
		}
		if *req.InterceptRule != "" {
			lines = append(lines, "Intercept rule: "+strconv.QuoteToASCII(*req.InterceptRule))
		}
		prompt.Title, supported = "Command approval", true
	default:
		return review.Prompt{}, false, nil
	}
	prompt.Details = strings.Join(lines, "\n")
	return
}

func writeDecision(w http.ResponseWriter, decision, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason,omitempty"`
	}{Decision: decision, Reason: reason})
}

func writeTimeout(w http.ResponseWriter, r *http.Request) {
	if r.Context().Err() != nil {
		return
	}
	writeDecision(w, "timeout", "")
}
