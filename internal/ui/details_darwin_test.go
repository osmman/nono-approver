package ui

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/foundation"
)

func TestReviewDetailsKeepsLiteralBodyAndDiffMarkers(t *testing.T) {
	const message = "File: literal commit message 😀\n\n@@ -2 +2 @@\n+literal\n"
	const file = "File: Modified \"😀\"\n"
	const headers = "--- before\n+++ after\n@@ -2 +2,2 @@\n"
	const removed = "--- before\n"
	const added = "+++ after\n+more 😀\n"
	prompt := approval.Prompt{Sections: []approval.Section{
		{Title: "Metadata", Fields: []approval.Field{{Label: "Path", Value: "🌿\x00"}}},
		{Title: "Commit message", Text: message},
		{Title: "Diff", Text: file + headers + removed + added, Diff: true},
	}}
	content, runs := reviewDetails(prompt)
	type part struct {
		text  string
		style detailStyle
	}
	parts := []part{
		{"Metadata\n", headingDetail},
		{"Path\t🌿\\x00\n", rowsDetail},
		{"Commit message\n", headingDetail},
		{message, bodyDetail},
		{"\n", plainDetail},
		{"Diff\n", headingDetail},
		{file, fileDetail},
		{headers, diffHeader},
		{removed, removedDetail},
		{added, addedDetail},
	}
	var wantText strings.Builder
	var wantRuns []detailRun
	var offset uint
	for _, part := range parts {
		wantText.WriteString(part.text)
		length := uint(len(utf16.Encode([]rune(part.text))))
		if part.style == rowsDetail {
			wantRuns = append(wantRuns, detailRun{labelDetail, foundation.NSRange{Location: offset, Length: 4}})
		}
		if part.style != plainDetail {
			wantRuns = append(wantRuns, detailRun{part.style, foundation.NSRange{Location: offset, Length: length}})
		}
		offset += length
	}
	if content != wantText.String() || !slices.Equal(runs, wantRuns) {
		t.Fatalf("review details = %q, %#v\nwant %q, %#v", content, runs, wantText.String(), wantRuns)
	}
}

func TestReviewDetailsCapsStylingWithoutDroppingText(t *testing.T) {
	fields := make([]approval.Field, 512)
	for i := range fields {
		fields[i] = approval.Field{Label: "Label", Value: "value"}
	}
	diff := "File: Modified \"file\"\n--- before\n+++ after\n@@ -1,40000 +1,40000 @@\n" + strings.Repeat("-old\n+new\n", 40000)
	content, runs := reviewDetails(approval.Prompt{Sections: []approval.Section{{Fields: fields}, {Text: diff, Diff: true}}})
	if want := strings.Repeat("Label\tvalue\n", len(fields)) + diff; content != want {
		t.Fatal("review text changed at the styling limit")
	}
	if len(runs) != 128+1+512 {
		t.Fatalf("got %d runs for %d fields and %d bytes of diff", len(runs), len(fields), len(diff))
	}
}
