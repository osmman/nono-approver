package main

import (
	"log"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"time"

	"github.com/osmman/nono-approver/internal/commitreview"
	"github.com/osmman/nono-approver/internal/socket"
	"github.com/osmman/nono-approver/internal/ui"
	"github.com/osmman/nono-approver/internal/webhook"
)

// AppKit must run on the process's initial thread.
func init() { runtime.LockOSThread() }

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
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
	defer serve(l, webhook.Handler(ui.Review)).Close()
	defer serve(cl, commitreview.Handler(filepath.Dir(cl.Addr().String()), ui.Review)).Close()
	ui.Run()
	return nil
}

func serve(l net.Listener, h http.Handler) *http.Server {
	server := &http.Server{
		Handler:           h,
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
