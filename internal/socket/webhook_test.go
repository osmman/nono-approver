package socket_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/osmman/nono-approver/internal/review"
	"github.com/osmman/nono-approver/internal/socket"
	"github.com/osmman/nono-approver/internal/webhook"
)

// Exercise the actual transport: a supervisor dropping a pending HTTP/1.1
// exchange must dismiss the review even when its advertised timeout is long.
func TestSupervisorDisconnectCancelsReview(t *testing.T) {
	home, err := os.MkdirTemp("", "na")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	l, err := socket.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	dismissed := make(chan struct{})
	server := &http.Server{Handler: webhook.Handler(func(ctx context.Context, _ review.Prompt) review.Decision {
		close(started)
		<-ctx.Done()
		close(dismissed)
		return review.Deny
	})}
	defer server.Close()
	go server.Serve(l)
	conn, err := net.Dial("unix", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	body := `{"backend":"review","request":{"capability_type":"network","session_id":"one","request_id":"req-1","child_pid":0,"reason":null,"host":"example.org","protocol":"tcp","port":443,"resolved_ips":[]}}`
	_, err = fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nUser-Agent: nono-cli/0.82.0\r\nContent-Type: application/json\r\nX-Nono-Timeout-Secs: 60\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request never reached review")
	}
	conn.Close()
	select {
	case <-dismissed:
	case <-time.After(5 * time.Second):
		t.Fatal("closing the Unix peer did not cancel review")
	}
}
