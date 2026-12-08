package ui

import (
	"log"
	"os/exec"

	approval "github.com/osmman/nono-approver/internal/review"
)

// launchDiffViewer starts the configured external diff tool on the review's
// materialized file trees. Launching never decides anything: failures are
// logged and the dialog stays open.
func launchDiffViewer(viewer approval.DiffViewer) {
	argv := make([]string, 0, len(viewer.Command))
	for _, argument := range viewer.Command {
		switch argument {
		case approval.BeforePlaceholder:
			argument = viewer.Before
		case approval.AfterPlaceholder:
			argument = viewer.After
		}
		argv = append(argv, argument)
	}
	if err := exec.Command(argv[0], argv[1:]...).Run(); err != nil {
		log.Printf("diff viewer %q: %v", viewer.Label, err)
	}
}
