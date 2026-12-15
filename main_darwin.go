package main

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/osmman/nono-approver/internal/commitreview"
	"github.com/osmman/nono-approver/internal/pushgit"
	"github.com/osmman/nono-approver/internal/pushreview"
	"github.com/osmman/nono-approver/internal/review"
	"github.com/osmman/nono-approver/internal/socket"
	"github.com/osmman/nono-approver/internal/ui"
	"github.com/osmman/nono-approver/internal/webhook"
)

// AppKit must run on the process's initial thread.
func init() { runtime.LockOSThread() }

// Set only in the isolated e2e build. Production always uses the login account.
var pushTestHome string

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--review-push" {
		if err := runPush(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func runPush(args []string) error {
	home := pushTestHome
	if home == "" {
		var err error
		home, err = socket.AccountHome()
		if err != nil {
			return err
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	template := filepath.Join(filepath.Dir(exe), "..", "Resources", "push-transport")
	return pushgit.Run(ctx, cwd, home, template, args, os.Stdout)
}

func run() error {
	// The account's home, not $HOME, so the signer and the app always agree.
	home, err := socket.AccountHome()
	if err != nil {
		return err
	}
	l, err := socket.Listen(home)
	if err != nil {
		return err
	}
	defer l.Close()
	cl, err := socket.ListenCommit(home)
	if err != nil {
		return err
	}
	defer cl.Close()
	pl, err := socket.ListenPush(home)
	if err != nil {
		return err
	}
	defer pl.Close()
	reviewOnce := func(ctx context.Context, prompt review.Prompt) bool {
		return ui.Review(ctx, prompt) == review.AllowOnce
	}
	privateDir := filepath.Dir(cl.Addr().String())
	viewer, err := commitreview.LoadDiffViewer(privateDir)
	if err != nil {
		log.Printf("diff viewer disabled: %v", err)
	}
	// The listener refused to start next to a running instance, so no review
	// is active; viewer trees still on disk are leftovers from a crash.
	if stale, err := filepath.Glob(filepath.Join(privateDir, "nono-view-*")); err == nil {
		for _, dir := range stale {
			_ = os.RemoveAll(dir)
		}
	}
	defer serve(l, webhook.HandlerWithQueue(ui.Review, ui.Track), webhook.ConnContext).Close()
	defer serve(cl, commitreview.Handler(privateDir, viewer, reviewOnce), nil).Close()
	defer serve(pl, pushreview.Handler(filepath.Dir(pl.Addr().String()), reviewOnce), nil).Close()
	ui.Run()
	return nil
}

func serve(l net.Listener, h http.Handler, connContext func(context.Context, net.Conn) context.Context) *http.Server {
	server := &http.Server{
		Handler:           h,
		ConnContext:       connContext,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		IdleTimeout:       5 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		if err := server.Serve(l); err != nil && err != http.ErrServerClosed {
			log.Print(err) // Requests then fail closed; the app keeps running.
		}
	}()
	return server
}
