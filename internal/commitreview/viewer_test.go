package commitreview

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/osmman/nono-approver/internal/review"
)

func TestLoadDiffViewer(t *testing.T) {
	dir := t.TempDir()
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if viewer, err := LoadDiffViewer(dir); err != nil || viewer.Command != nil || viewer.Label != "" {
		t.Fatalf("missing config = %+v, %v; want no viewer", viewer, err)
	}
	write(`{"diff_viewer":{"label":"Kaleidoscope","command":["/usr/local/bin/ksdiff","{before}","{after}"]}}`)
	viewer, err := LoadDiffViewer(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := review.DiffViewer{Label: "Kaleidoscope", Command: []string{"/usr/local/bin/ksdiff", "{before}", "{after}"}}
	if viewer.Label != want.Label || len(viewer.Command) != 3 || viewer.Command[2] != review.AfterPlaceholder {
		t.Fatalf("configured viewer = %+v, want %+v", viewer, want)
	}
	write(`{"diff_viewer":{"command":["/usr/bin/opendiff"]}}`)
	if viewer, err := LoadDiffViewer(dir); err != nil || viewer.Label != "opendiff" ||
		len(viewer.Command) != 3 || viewer.Command[1] != review.BeforePlaceholder || viewer.Command[2] != review.AfterPlaceholder {
		t.Fatalf("placeholder-less viewer = %+v, %v; want appended trees", viewer, err)
	}
	for name, content := range map[string]string{
		"invalid JSON":   `{`,
		"unknown key":    `{"diff_viewer":{"command":["/bin/true"],"editor":"vi"}}`,
		"empty command":  `{"diff_viewer":{"command":[]}}`,
		"empty argument": `{"diff_viewer":{"command":["/bin/true",""]}}`,
	} {
		write(content)
		if viewer, err := LoadDiffViewer(dir); err == nil || viewer.Command != nil {
			t.Fatalf("%s: accepted config: %+v, %v", name, viewer, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, "config.json")); err != nil {
		t.Fatal(err)
	}
	if viewer, err := LoadDiffViewer(dir); err != nil || viewer.Command != nil {
		t.Fatalf("removed config = %+v, %v; want no viewer", viewer, err)
	}
}
