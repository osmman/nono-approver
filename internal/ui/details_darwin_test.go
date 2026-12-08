package ui

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	approval "github.com/osmman/nono-approver/internal/review"
	"github.com/tmc/apple/foundation"
)

func TestReviewDetailsKeepsLiteralBodyText(t *testing.T) {
	const message = "File: literal commit message 😀\n"
	const list = "Changed files (2)\nAdded \"empty.txt\"\nModified \"😀\"\n"
	prompt := approval.Prompt{Sections: []approval.Section{
		{Title: "Metadata", Fields: []approval.Field{{Label: "Path", Value: "🌿\x00"}}},
		{Title: "Commit message", Text: message},
		{Title: "Changes", Text: list},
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
		{"Changes\n", headingDetail},
		{list, bodyDetail},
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

func TestReviewDetailsMarksEdgeWhitespace(t *testing.T) {
	const message = "  subject  \nplain line\n  \n"
	prompt := approval.Prompt{Sections: []approval.Section{{Title: "Commit message", Text: message}}}
	content, runs := reviewDetails(prompt)
	if want := "Commit message\n" + message; content != want {
		t.Fatalf("content = %q, want %q", content, want)
	}
	wantRuns := []detailRun{
		{headingDetail, foundation.NSRange{Location: 0, Length: 15}},
		{bodyDetail, foundation.NSRange{Location: 15, Length: 26}},
		{whitespaceDetail, foundation.NSRange{Location: 15, Length: 2}},
		{whitespaceDetail, foundation.NSRange{Location: 24, Length: 2}},
		{whitespaceDetail, foundation.NSRange{Location: 38, Length: 2}},
	}
	if !slices.Equal(runs, wantRuns) {
		t.Fatalf("runs = %#v\nwant %#v", runs, wantRuns)
	}
}

func TestReviewDetailsCapsStylingWithoutDroppingText(t *testing.T) {
	fields := make([]approval.Field, 512)
	for i := range fields {
		fields[i] = approval.Field{Label: "Label", Value: "value"}
	}
	body := strings.Repeat("  edge  \n", 600)
	content, runs := reviewDetails(approval.Prompt{Sections: []approval.Section{{Fields: fields}, {Text: body}}})
	if want := strings.Repeat("Label\tvalue\n", len(fields)) + body; content != want {
		t.Fatal("review text changed at the styling limit")
	}
	if len(runs) != 128+1+512+1 {
		t.Fatalf("got %d runs for %d fields and 600 edge-whitespace lines", len(runs), len(fields))
	}
}
