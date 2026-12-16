package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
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
func Handler(decide func(context.Context, review.Prompt) review.Decision) http.Handler {
	return HandlerWithQueue(decide, nil)
}

// HandlerWithQueue lets a read-only observer display waiting requests. Its
// cleanup runs once, at dequeue or when the caller stops waiting.
func HandlerWithQueue(decide func(context.Context, review.Prompt) review.Decision, track func(context.Context, review.Prompt) func()) http.Handler {
	h := &handler{review: decide, track: track, queue: make(chan *pendingReview, queueCapacity)}
	go h.run()
	return h
}

type handler struct {
	track  func(context.Context, review.Prompt) func()
	review func(context.Context, review.Prompt) review.Decision
	queue  chan *pendingReview
}

type pendingReview struct {
	observer chan func()
	ctx      context.Context
	deadline time.Time
	prompt   review.Prompt
	result   chan review.Decision
}

func (h *handler) run() {
	for req := range h.queue {
		if req.observer != nil {
			untrack := <-req.observer
			untrack()
		}
		if req.ctx.Err() != nil || !time.Now().Before(req.deadline) {
			continue
		}
		decision := review.Deny
		if h.review != nil {
			decision = h.review(req.ctx, req.prompt)
		}
		if req.ctx.Err() != nil || !time.Now().Before(req.deadline) {
			decision = review.Deny
		}
		req.result <- decision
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
	if req := identifyRequester(r.Context()); req != nil {
		prompt = req.augment(prompt)
	}

	job := &pendingReview{
		ctx:      ctx,
		deadline: deadline,
		prompt:   prompt,
		result:   make(chan review.Decision, 1),
	}
	if expired(deadline) {
		writeTimeout(w, r)
		return
	}
	if h.track != nil {
		job.observer = make(chan func(), 1)
	}
	select {
	case h.queue <- job:
		// Only accepted jobs appear in the sidebar. The worker and caller
		// race to remove a preview on dequeue or disconnection.
		if job.observer != nil {
			untrack := sync.OnceFunc(h.track(ctx, prompt))
			defer untrack()
			job.observer <- untrack
		}
	default:
		http.Error(w, "approval queue full", http.StatusServiceUnavailable)
		return
	}

	select {
	case decision := <-job.result:
		if r.Context().Err() != nil {
			return
		}
		if expired(deadline) {
			writeTimeout(w, r)
			return
		}
		switch {
		case decision == review.AllowOnce:
			writeDecision(w, "granted", "")
		case decision == review.AllowForRun && prompt.Kind == review.Network:
			writeDecision(w, "allow_session", "")
		case decision == review.DenyForRun && prompt.Kind == review.Network:
			writeDecision(w, "deny_session", "")
		default:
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

type endpointRequest struct {
	requestCommon
	RouteID         *string `json:"route_id"`
	CredentialRoute *string `json:"credential_route"` // null when the request carries no credential
	Upstream        *string `json:"upstream"`
	Method          *string `json:"method"`
	Path            *string `json:"path"`
	RuleLabel       *string `json:"rule_label"`
	Operation       *string `json:"operation"` // AWS operation name, null elsewhere
}

func (r requestCommon) fields() ([]review.Field, error) {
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
	fields := []review.Field{
		{Label: "Session", Value: strconv.QuoteToASCII(*r.SessionID)},
		{Label: "Request ID", Value: strconv.QuoteToASCII(*r.RequestID)},
		{Label: "Child PID", Value: strconv.FormatInt(*r.ChildPID, 10)},
	}
	if reason != "" {
		fields = append(fields, review.Field{Label: "Reason", Value: strconv.QuoteToASCII(reason)})
	}
	return fields, nil
}

func renderRequest(raw json.RawMessage) (review.Prompt, bool, error) {
	var kind struct {
		CapabilityType *string `json:"capability_type"`
	}
	if err := json.Unmarshal(raw, &kind); err != nil || kind.CapabilityType == nil {
		if err == nil {
			err = errors.New("missing capability_type")
		}
		return review.Prompt{}, false, err
	}
	switch *kind.CapabilityType {
	case "network":
		var req networkRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return review.Prompt{}, false, err
		}
		contextFields, err := req.requestCommon.fields()
		if err != nil {
			return review.Prompt{}, false, err
		}
		if req.Host == nil || *req.Host == "" || req.Port == nil || *req.Port < 1 ||
			*req.Port > 65535 || req.Protocol == nil || *req.Protocol == "" {
			return review.Prompt{}, false, errors.New("invalid network request")
		}
		host := strconv.QuoteToASCII(*req.Host)
		port := strconv.Itoa(*req.Port)
		fields := []review.Field{
			{Label: "Host", Value: host},
			{Label: "Port", Value: port},
			{Label: "Protocol", Value: strconv.QuoteToASCII(*req.Protocol)},
		}
		if len(req.ResolvedIPs) > 0 {
			addresses := make([]string, len(req.ResolvedIPs))
			for i, address := range req.ResolvedIPs {
				if address == nil {
					return review.Prompt{}, false, errors.New("resolved_ips contains null")
				}
				addresses[i] = strconv.QuoteToASCII(*address)
			}
			fields = append(fields, review.Field{Label: "Resolved addresses", Value: strings.Join(addresses, ", ")})
		}
		summary := "Connect to " + host + " on port " + port + "?"
		if hostname.MatchString(*req.Host) {
			summary = "Connect to " + *req.Host + "?"
		}
		return review.Prompt{
			Kind:        review.Network,
			Target:      "CONNECT " + displayToken(net.JoinHostPort(*req.Host, port)),
			NoticeTitle: "The URL path is unavailable",
			Notice:      "This opens a tunnel to the host and port. One connection can carry several requests.",
			Summary:     summary,
			Sections: []review.Section{
				{Title: "Connection", Fields: fields},
				{Title: "Request context", Fields: contextFields},
			},
		}, true, nil
	case "command":
		var req commandRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return review.Prompt{}, false, err
		}
		contextFields, err := req.requestCommon.fields()
		if err != nil {
			return review.Prompt{}, false, err
		}
		if req.Command == nil || *req.Command == "" || req.Args == nil ||
			req.Caller == nil || req.InterceptRule == nil {
			return review.Prompt{}, false, errors.New("invalid command request")
		}
		executable := strconv.QuoteToASCII(*req.Command)
		fields := []review.Field{{Label: "Executable", Value: executable}}
		if len(req.Args) == 0 {
			fields = append(fields, review.Field{Label: "Arguments", Value: "(none)"})
		}
		for i, arg := range req.Args {
			if arg == nil {
				return review.Prompt{}, false, errors.New("args contains null")
			}
			fields = append(fields, review.Field{Label: fmt.Sprintf("Argument %d", i+1), Value: strconv.QuoteToASCII(*arg)})
		}
		if *req.Caller != "" {
			contextFields = append(contextFields, review.Field{Label: "Caller", Value: strconv.QuoteToASCII(*req.Caller)})
		}
		if *req.InterceptRule != "" {
			contextFields = append(contextFields, review.Field{Label: "Intercept rule", Value: strconv.QuoteToASCII(*req.InterceptRule)})
		}
		return review.Prompt{
			Kind:    review.Command,
			Summary: "Run " + executable + "?",
			Sections: []review.Section{
				{Title: "Command", Fields: fields},
				{Title: "Request context", Fields: contextFields},
			},
		}, true, nil
	case "endpoint":
		var req endpointRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return review.Prompt{}, false, err
		}
		contextFields, err := req.requestCommon.fields()
		if err != nil {
			return review.Prompt{}, false, err
		}
		if req.RouteID == nil || *req.RouteID == "" || req.Upstream == nil || *req.Upstream == "" ||
			req.Method == nil || *req.Method == "" || req.Path == nil || *req.Path == "" ||
			req.RuleLabel == nil || *req.RuleLabel == "" {
			return review.Prompt{}, false, errors.New("invalid endpoint request")
		}
		credentialRoute := "(none)"
		if req.CredentialRoute != nil {
			if *req.CredentialRoute == "" {
				return review.Prompt{}, false, errors.New("invalid endpoint request")
			}
			credentialRoute = strconv.QuoteToASCII(*req.CredentialRoute)
		}
		fields := []review.Field{
			{Label: "Method", Value: strconv.QuoteToASCII(*req.Method)},
			{Label: "Path", Value: strconv.QuoteToASCII(*req.Path)},
			{Label: "Upstream", Value: strconv.QuoteToASCII(*req.Upstream)},
			{Label: "Rule", Value: strconv.QuoteToASCII(*req.RuleLabel)},
			{Label: "Route", Value: strconv.QuoteToASCII(*req.RouteID)},
			{Label: "Credential route", Value: credentialRoute},
		}
		if req.Operation != nil {
			if *req.Operation == "" {
				return review.Prompt{}, false, errors.New("invalid endpoint request")
			}
			fields = append(fields, review.Field{Label: "Operation", Value: strconv.QuoteToASCII(*req.Operation)})
		}
		// The pack gives each selected context a kubeN credential route.
		// Paths such as /api/v1/events also occur on unrelated services.
		kubernetes := req.CredentialRoute != nil && *req.CredentialRoute == *req.RouteID && kubeRoute.MatchString(*req.RouteID)
		prompt := endpointDescription(*req.Method, *req.Upstream, *req.Path, kubernetes)
		prompt.Sections = append(prompt.Sections,
			review.Section{Title: "Request", Fields: fields},
			review.Section{Title: "Request context", Fields: contextFields},
		)
		return prompt, true, nil
	default:
		return review.Prompt{}, false, nil
	}
}

var hostname = regexp.MustCompile(`^[a-zA-Z0-9.-]+$`)
var pullsPath = regexp.MustCompile(`^/repos/([a-zA-Z0-9-]+/[a-zA-Z0-9_.-]+)/pulls$`)

func displayToken(s string) string {
	quoted := strconv.QuoteToASCII(s)
	if strings.ContainsAny(quoted[1:len(quoted)-1], " \\") {
		return quoted
	}
	return s
}

func endpointDescription(method, upstream, path string, kubernetes bool) review.Prompt {
	p := review.Prompt{Kind: review.Endpoint}
	p.Summary = "Send " + strconv.QuoteToASCII(method+" "+path) + " to " + strconv.QuoteToASCII(upstream) + "?"
	p.Target = displayToken(method) + "  " + displayToken(upstream+path)
	if !strings.HasPrefix(path, "/") {
		p.Target = displayToken(method) + "  " + strconv.QuoteToASCII(upstream) + "  " + strconv.QuoteToASCII(path)
	}
	p.NoticeTitle = "The request body is unavailable"
	p.Notice = "You can review the method and destination. Nono does not send the request body."
	resource, _, _ := strings.Cut(path, "?")
	if method == "POST" && (upstream == "https://api.github.com" || upstream == "api.github.com") {
		if resource == "/graphql" {
			p.Subject = "GitHub GraphQL"
			p.Summary = "Send a GitHub GraphQL request?"
			p.NoticeTitle = "This could read or change data"
			p.Notice = "A search and a request to create a pull request look identical here. Nono does not send the GraphQL operation or body."
		} else if match := pullsPath.FindStringSubmatch(resource); match != nil {
			p.Subject = "Create pull request"
			p.Summary = "Create a pull request in " + match[1] + "?"
			p.NoticeTitle = "Pull request details are unavailable"
			p.Notice = "The title, branches and description are in the request body, which nono does not send."
		}
	} else if kubernetes && clusterURL.MatchString(upstream) {
		if target, ok := parseKubernetesPath(resource); ok {
			target.describe(&p, method, upstream, path)
		}
	}
	return p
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
