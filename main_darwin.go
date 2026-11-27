package main

import (
	"log"
	"net/http"
	"os"
	"runtime"
	"time"

	"github.com/osmman/nono-approver/internal/socket"
	"github.com/osmman/nono-approver/internal/ui"
	"github.com/osmman/nono-approver/internal/webhook"
)

// AppKit must run on the process's initial thread.
func init() { runtime.LockOSThread() }

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	l, err := socket.Listen(home)
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{
		Handler:           webhook.Handler(ui.Review),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		IdleTimeout:       5 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		if err := server.Serve(l); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	ui.Run()
	server.Close()
	l.Close()
}
