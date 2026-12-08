package commitreview

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/osmman/nono-approver/internal/review"
)

const maxPayloadBytes = 128 << 10
const maxRenderedBytes = 4 << 20

type commitPayload struct {
	tree      string
	parent    string
	author    string
	committer string
	message   string
}

// preview renders what Git asked to sign. The commit message and object IDs
// come from the payload; the file list and diff come from hash-verified objects.
// recheck confirms the branch and tip did not move while the dialog was open.
func preview(ctx context.Context, worktree string, gitDir, commonDir *os.Root, scratchDir string, viewer review.DiffViewer, key string, payload []byte) (prompt review.Prompt, recheck func(context.Context) error, err error) {
	parsed, err := parseCommitPayload(payload)
	if err != nil {
		return review.Prompt{}, nil, err
	}
	state, err := readRegisteredState(worktree, gitDir, commonDir)
	if err != nil {
		return review.Prompt{}, nil, err
	}
	if parsed.parent != state.tip {
		return review.Prompt{}, nil, errors.New("commit parent is not the current branch tip (merge, amend or stale commit)")
	}
	viewDir := ""
	if viewer.Before != "" {
		viewDir = filepath.Dir(viewer.Before)
	}
	diff, err := diffFromCommon(ctx, commonDir, scratchDir, parsed.parent, parsed.tree, viewDir)
	if err != nil {
		return review.Prompt{}, nil, err
	}
	// The diff text proves the commit is completely reviewable and feeds the
	// external viewer; the dialog shows only the changed-file list. The cut
	// is safe: list lines are app-generated labels, and diff body lines always
	// carry a unified-diff prefix, so content cannot forge "\nFile: ".
	list, _, _ := strings.Cut(diff, "\nFile: ")
	if !utf8.ValidString(list) {
		return review.Prompt{}, nil, errors.New("review is not valid UTF-8")
	}
	list = displayMessage(list)
	message := displayMessage(parsed.message)
	if len(list) > maxRenderedBytes || len(message) > maxRenderedBytes {
		return review.Prompt{}, nil, errors.New("review text exceeds the display limit")
	}
	prompt = review.Prompt{
		Kind:    review.Commit,
		Summary: "Sign this commit on " + strconv.QuoteToASCII(strings.TrimPrefix(state.ref, "refs/heads/")) + "?",
		Sections: []review.Section{
			{Title: "Commit message", Text: message},
			{Title: "Signing details", Fields: []review.Field{
				{Label: "Signing key", Value: strconv.QuoteToASCII(key)},
				{Label: "Worktree", Value: strconv.QuoteToASCII(state.worktree)},
				{Label: "Branch", Value: strconv.QuoteToASCII(state.ref)},
				{Label: "Parent", Value: displayOID(parsed.parent)},
				{Label: "Author", Value: strconv.QuoteToASCII(parsed.author)},
				{Label: "Committer", Value: strconv.QuoteToASCII(parsed.committer)},
			}},
			{Title: "Changes", Text: list},
		},
	}
	if viewDir != "" {
		prompt.DiffViewer = viewer
	}
	return prompt, func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		current, err := readRegisteredState(worktree, gitDir, commonDir)
		if err != nil {
			return err
		}
		if current.ref != state.ref || current.tip != state.tip {
			return errors.New("branch or tip changed during review")
		}
		return nil
	}, nil
}

func parseCommitPayload(payload []byte) (commitPayload, error) {
	var result commitPayload
	if len(payload) == 0 || len(payload) > maxPayloadBytes {
		return result, errors.New("commit payload is empty or exceeds the review limit")
	}
	separator := bytes.Index(payload, []byte("\n\n"))
	if separator < 0 {
		return result, errors.New("commit payload has no header/message separator")
	}
	headers := strings.Split(string(payload[:separator]), "\n")
	message := payload[separator+2:]
	if len(headers) < 3 || len(headers) > 4 {
		return result, errors.New("unsupported commit headers")
	}

	index := 0
	if !strings.HasPrefix(headers[index], "tree ") {
		return result, errors.New("commit must start with a tree header")
	}
	result.tree = strings.TrimPrefix(headers[index], "tree ")
	if !reviewOID(result.tree) {
		return result, errors.New("expected a SHA-1 tree object ID")
	}
	index++
	if index < len(headers) && strings.HasPrefix(headers[index], "parent ") {
		result.parent = strings.TrimPrefix(headers[index], "parent ")
		if !reviewOID(result.parent) {
			return result, errors.New("invalid parent object ID")
		}
		index++
	}
	if index >= len(headers) || !strings.HasPrefix(headers[index], "author ") {
		return result, errors.New("unsupported parent count or author header")
	}
	result.author = strings.TrimPrefix(headers[index], "author ")
	if !validIdentity(result.author) {
		return result, errors.New("invalid author identity")
	}
	index++
	if index >= len(headers) || !strings.HasPrefix(headers[index], "committer ") {
		return result, errors.New("invalid committer header")
	}
	result.committer = strings.TrimPrefix(headers[index], "committer ")
	if !validIdentity(result.committer) {
		return result, errors.New("invalid committer identity")
	}
	index++
	if index != len(headers) {
		return result, errors.New("unsupported signed or extended commit headers")
	}
	if !utf8.Valid(message) || bytes.IndexByte(message, 0) >= 0 {
		return result, errors.New("commit message must be UTF-8 text without NUL bytes")
	}
	result.message = string(message)
	return result, nil
}

func validIdentity(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	open := strings.LastIndex(value, " <")
	close := strings.LastIndex(value, "> ")
	if open <= 0 || close < open+2 {
		return false
	}
	email := value[open+2 : close]
	timeAndZone := value[close+2:]
	fields := strings.Fields(timeAndZone)
	if email == "" || strings.ContainsAny(value[:open]+email, "<>") || len(fields) != 2 || len(fields[1]) != 5 ||
		(fields[1][0] != '+' && fields[1][0] != '-') ||
		strings.Join(fields, " ") != timeAndZone {
		return false
	}
	timestamp, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || strconv.FormatInt(timestamp, 10) != fields[0] {
		return false
	}
	if fields[1][1] < '0' || fields[1][1] > '2' ||
		fields[1][2] < '0' || fields[1][2] > '9' ||
		fields[1][3] < '0' || fields[1][3] > '5' ||
		fields[1][4] < '0' || fields[1][4] > '9' {
		return false
	}
	if fields[1][1] == '2' && fields[1][2] > '3' {
		return false
	}
	for _, r := range value {
		if !unicode.IsPrint(r) && r != ' ' {
			return false
		}
	}
	return true
}

func displayOID(value string) string {
	if value == "" {
		return "(unborn branch; no parent)"
	}
	return value
}

// Preserve line breaks for readability; quote controls, format characters,
// and backslashes so the display is unambiguous and reversible. Edge spaces
// stay literal: the dialog underlines them (details_darwin.go) instead.
func displayMessage(message string) string {
	var out strings.Builder
	for len(message) > 0 {
		line, rest, newline := strings.Cut(message, "\n")
		for _, r := range line {
			switch {
			case r == '\\':
				out.WriteString(`\\`)
			case !unicode.IsPrint(r):
				quoted := strconv.QuoteRune(r)
				out.WriteString(quoted[1 : len(quoted)-1])
			default:
				out.WriteRune(r)
			}
		}
		if newline {
			out.WriteByte('\n')
		}
		message = rest
	}
	return out.String()
}
