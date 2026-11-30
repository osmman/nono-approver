//go:build uitest

// Command uitest exercises the packaged review UI with local sample requests.
package main

import (
	"flag"

	"github.com/osmman/nono-approver/internal/ui"
)

func main() {
	selfTest := flag.Bool("self-test", false, "run the bounded packaged AppKit checks")
	bannerTest := flag.Bool("test-banner", false, "request permission and verify a real Notification Center click")
	flag.Parse()
	if *bannerTest {
		ui.RunBannerTest()
		return
	}
	ui.RunUITest(*selfTest)
}
