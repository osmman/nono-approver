package webhook

import (
	"context"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/osmman/nono-approver/internal/review"
)

// A requester is the process that connected to the approval socket and sent
// the request. Identification is display-only: when it fails the review
// simply shows no requester fields, and it never changes a decision.
type requester struct {
	pid     int
	command string
	cwd     string
}

type connKey struct{}

// ConnContext stores each webhook connection in its request context so the
// handler can identify the asking process. Set it on the http.Server that
// serves Handler.
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
}

func identifyRequester(ctx context.Context) *requester {
	conn, _ := ctx.Value(connKey{}).(net.Conn)
	if conn == nil {
		return nil
	}
	pid := peerPID(conn)
	if pid <= 0 {
		return nil
	}
	return &requester{
		pid:     pid,
		command: processCommand(ctx, pid),
		cwd:     processDirectory(ctx, pid),
	}
}

// augment appends the requester to the last section so every review kind
// shows which session asked, not just an opaque session ID.
func (r *requester) augment(prompt review.Prompt) review.Prompt {
	if len(prompt.Sections) == 0 {
		return prompt
	}
	value := r.command
	if r.pid > 0 {
		value += fmt.Sprintf(" (pid %d)", r.pid)
	}
	fields := make([]review.Field, 0, 2)
	if value != "" {
		fields = append(fields, review.Field{Label: "Requester", Value: strconv.QuoteToASCII(value)})
	}
	if r.cwd != "" {
		fields = append(fields, review.Field{Label: "Requester directory", Value: strconv.QuoteToASCII(r.cwd)})
	}
	last := len(prompt.Sections) - 1
	prompt.Sections[last].Fields = append(prompt.Sections[last].Fields, fields...)
	return prompt
}

func processCommand(ctx context.Context, pid int) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func processDirectory(ctx context.Context, pid int) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "n/") {
			return strings.TrimPrefix(line, "n")
		}
	}
	return ""
}
