package commitreview

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/osmman/nono-approver/internal/review"
)

type viewerEntry struct {
	Label   string   `json:"label"`
	Command []string `json:"command"`
}

type viewerConfig struct {
	DiffViewer *viewerEntry `json:"diff_viewer"`
}

// LoadDiffViewer reads <privateDir>/config.json. A missing file configures
// no viewer; a malformed file is reported so the caller can log it and keep
// serving reviews with the embedded diff.
func LoadDiffViewer(privateDir string) (review.DiffViewer, error) {
	raw, err := os.ReadFile(filepath.Join(privateDir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return review.DiffViewer{}, nil
	}
	if err != nil {
		return review.DiffViewer{}, err
	}
	var config viewerConfig
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return review.DiffViewer{}, errors.New("diff viewer config is not a valid configuration")
	}
	if config.DiffViewer == nil {
		return review.DiffViewer{}, nil
	}
	return newDiffViewer(config.DiffViewer.Label, config.DiffViewer.Command)
}

func newDiffViewer(label string, command []string) (review.DiffViewer, error) {
	if len(command) == 0 {
		return review.DiffViewer{}, errors.New("diff viewer command is empty")
	}
	placed := false
	for _, argument := range command {
		if argument == "" {
			return review.DiffViewer{}, errors.New("diff viewer command has an empty argument")
		}
		if argument == review.BeforePlaceholder || argument == review.AfterPlaceholder {
			placed = true
		}
	}
	viewer := review.DiffViewer{Label: label, Command: command}
	if viewer.Label == "" {
		viewer.Label = filepath.Base(command[0])
	}
	if !placed {
		// Without placeholders the tool gets both directories as trailing arguments.
		viewer.Command = append(append([]string{}, command...), review.BeforePlaceholder, review.AfterPlaceholder)
	}
	return viewer, nil
}
