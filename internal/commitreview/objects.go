package commitreview

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const reviewOutputLimit = 2 << 20

type reviewEntry struct{ mode, oid string }

func (e reviewEntry) tree() bool { return e.mode == "40000" }

type reviewChange struct {
	path        string
	before, now reviewEntry
}

func diffFromCommon(ctx context.Context, commonDir *os.Root, scratchDir, oldCommit, newTree, viewDir string) (string, error) {
	if !reviewOID(newTree) || oldCommit != "" && !reviewOID(oldCommit) {
		return "", errors.New("commit review requires exact lowercase SHA-1 object IDs")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	o, close, err := openReviewObjects(ctx, commonDir, scratchDir)
	if err != nil {
		return "", err
	}
	defer close()
	o.viewDir = viewDir

	var oldTree string
	if oldCommit != "" {
		data, err := o.read(oldCommit, "commit")
		if err != nil {
			return "", err
		}
		old, err := parseReviewCommit(data)
		if err != nil {
			return "", err
		}
		oldTree = old.tree
	}
	var changes []reviewChange
	if err := o.walk("", oldTree, newTree, 0, &changes); err != nil {
		return "", err
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].path < changes[j].path })
	body := reviewOutput{limit: reviewOutputLimit}
	fmt.Fprintf(&body, "Changed files (%d)\n", len(changes))
	for _, c := range changes {
		if _, err := fmt.Fprintf(&body, "%s\n", c.label()); err != nil {
			return "", err
		}
	}
	for _, c := range changes {
		if err := o.fileDiff(c, &body); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return body.buf.String(), nil
}

type reviewCommit struct {
	tree, parent string
	merge        bool
	message      []byte
}

// Parse a historical commit after its type and object ID have been verified.
func parseReviewCommit(data []byte) (reviewCommit, error) {
	headers, message, ok := bytes.Cut(data, []byte("\n\n"))
	before, rest, found := bytes.Cut(headers, []byte("\n"))
	tree, treeOK := strings.CutPrefix(string(before), "tree ")
	bad := errors.New("malformed historical Git commit")
	if !ok || !found || !treeOK || !reviewOID(tree) || bytes.IndexByte(data, 0) >= 0 {
		return reviewCommit{}, bad
	}
	commit := reviewCommit{tree: tree, message: message}
	lines := strings.Split(string(rest), "\n")
	for len(lines) > 0 && strings.HasPrefix(lines[0], "parent ") {
		parent := strings.TrimPrefix(lines[0], "parent ")
		if !reviewOID(parent) {
			return reviewCommit{}, bad
		}
		if commit.parent == "" {
			commit.parent = parent
		} else {
			commit.merge = true
		}
		lines = lines[1:]
	}
	if len(lines) < 2 {
		return reviewCommit{}, bad
	}
	author, authorOK := strings.CutPrefix(lines[0], "author ")
	committer, committerOK := strings.CutPrefix(lines[1], "committer ")
	if !authorOK || !committerOK || !validIdentity(author) || !validIdentity(committer) {
		return reviewCommit{}, bad
	}
	extension := false
	for _, line := range lines[2:] {
		if extension && strings.HasPrefix(line, " ") {
			continue
		}
		key, _, ok := strings.Cut(line, " ")
		if !ok || key == "" || key == "tree" || key == "parent" || key == "author" || key == "committer" {
			return reviewCommit{}, bad
		}
		extension = true
	}
	return commit, nil
}

func parseReviewTree(data []byte) (map[string]reviewEntry, error) {
	entries := map[string]reviewEntry{}
	last := ""
	for len(data) != 0 {
		key, tail, found := bytes.Cut(data, []byte{0})
		mode, name, separated := strings.Cut(string(key), " ")
		if !found || !separated || len(tail) < 20 || len(entries) == 4096 || !safeReviewName(name) {
			return nil, errors.New("malformed, deceptive or oversized Git tree")
		}
		switch mode {
		case "40000", "100644", "100755", "120000", "160000":
		default:
			return nil, errors.New("unsupported Git tree entry mode")
		}
		entry := reviewEntry{mode, hex.EncodeToString(tail[:20])}
		order := name
		if entry.tree() {
			order += "/"
		}
		if _, exists := entries[name]; exists || order <= last || !reviewOID(entry.oid) {
			return nil, errors.New("malformed Git tree entries")
		}
		entries[name], last, data = entry, order, tail[20:]
	}
	return entries, nil
}

func safeReviewName(name string) bool {
	if len(name) == 0 || len(name) > 255 || name == "." || name == ".." ||
		strings.EqualFold(name, ".git") || strings.ContainsAny(name, "/\\\t\r\n") {
		return false
	}
	return safeReviewText([]byte(name))
}

func safeReviewText(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for len(data) != 0 {
		r, n := utf8.DecodeRune(data)
		data = data[n:]
		if r == '\t' || r == '\n' || r == '\r' && len(data) > 0 && data[0] == '\n' || r == ' ' {
			continue
		}
		if !unicode.IsGraphic(r) || unicode.In(r, unicode.Zs, unicode.Me, unicode.Other_Default_Ignorable_Code_Point) {
			return false
		}
	}
	return true
}

func (o *reviewObjects) loadTree(oid string, depth int) (map[string]reviewEntry, error) {
	if oid == "" {
		return nil, nil
	}
	data, err := o.read(oid, "tree")
	if err != nil {
		return nil, err
	}
	if len(data) == 0 && depth != 0 {
		return nil, errors.New("unsupported empty subtree")
	}
	return parseReviewTree(data)
}

func (o *reviewObjects) walk(prefix, before, now string, depth int, changes *[]reviewChange) error {
	if err := o.ctx.Err(); err != nil {
		return err
	}
	if depth > 32 || len(prefix) > 1024 {
		return errors.New("Git tree depth or path exceeds review limits")
	}
	oldEntries, err := o.loadTree(before, depth)
	if err != nil || before == now {
		return err
	}
	newEntries, err := o.loadTree(now, depth)
	if err != nil {
		return err
	}
	compare := func(name string, old, new reviewEntry) error {
		if old == new {
			return nil
		}
		if old.mode == "120000" || new.mode == "120000" || old.mode == "160000" || new.mode == "160000" {
			return errors.New("changed symlink or submodule mode is unsupported")
		}
		path := prefix + name
		if len(path) > 1024 {
			return errors.New("Git path exceeds review limits")
		}
		if old.tree() || new.tree() {
			a, b := old, new
			if old.tree() {
				old = reviewEntry{}
			} else {
				a = reviewEntry{}
			}
			if new.tree() {
				new = reviewEntry{}
			} else {
				b = reviewEntry{}
			}
			if err := o.walk(path+"/", a.oid, b.oid, depth+1, changes); err != nil {
				return err
			}
		}
		if old != new {
			if len(*changes) == 256 {
				return errors.New("changed file count exceeds review limits")
			}
			*changes = append(*changes, reviewChange{path, old, new})
		}
		return nil
	}
	for name, old := range oldEntries {
		if err := compare(name, old, newEntries[name]); err != nil {
			return err
		}
	}
	for name, new := range newEntries {
		if _, exists := oldEntries[name]; !exists {
			if err := compare(name, reviewEntry{}, new); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c reviewChange) label() string {
	switch {
	case c.before.oid == "":
		return fmt.Sprintf("Added %+q (mode %s)", c.path, c.now.mode)
	case c.now.oid == "":
		return fmt.Sprintf("Deleted %+q (mode %s)", c.path, c.before.mode)
	default:
		return fmt.Sprintf("Modified %+q (mode %s -> %s)", c.path, c.before.mode, c.now.mode)
	}
}

type reviewOutput struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (b *reviewOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		b.overflow = true
		return 0, errors.New("diff exceeds review output limit")
	}
	return b.buf.Write(p)
}

func (o *reviewObjects) fileDiff(c reviewChange, body *reviewOutput) error {
	if _, err := fmt.Fprintf(body, "\nFile: %s\n", c.label()); err != nil {
		return err
	}
	read := func(e reviewEntry) ([]byte, error) {
		if e.oid == "" {
			return nil, nil
		}
		data, err := o.read(e.oid, "blob")
		if err != nil {
			return nil, err
		}
		if !safeReviewText(data) {
			return nil, errors.New("unsupported binary or deceptive Git blob")
		}
		return data, nil
	}
	before, err := read(c.before)
	if err != nil {
		return err
	}
	after := before
	if c.before.oid != c.now.oid {
		after, err = read(c.now)
		if err != nil {
			return err
		}
	}
	if o.viewDir != "" {
		if err := writeViewBlob(o.viewDir, "before", c.path, c.before, before); err != nil {
			return err
		}
		if err := writeViewBlob(o.viewDir, "after", c.path, c.now, after); err != nil {
			return err
		}
	}
	if bytes.Equal(before, after) {
		note := "  Content unchanged (mode change only).\n"
		if c.before.oid == "" || c.now.oid == "" {
			note = "  Empty file; no text lines.\n"
		}
		_, err := fmt.Fprint(body, note)
		return err
	}
	for i, data := range [][]byte{before, after} {
		if err := os.WriteFile(filepath.Join(o.dir, []string{"before", "after"}[i]), data, 0600); err != nil {
			return errors.New("cannot prepare verified blobs for text diff")
		}
	}
	// Fixed arguments/labels and only private, verified inputs; no Git attributes.
	cmd := exec.CommandContext(o.ctx, "/usr/bin/diff", "-a", "-u", "-L", "before", "-L", "after", "before", "after")
	cmd.Dir, cmd.Env = o.dir, []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	out := reviewOutput{limit: body.limit - body.buf.Len()}
	cmd.Stdout = &out
	var status *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &status) || status.ExitCode() != 1 || out.overflow || out.buf.Len() == 0 {
		return errors.New("cannot compute complete text diff within review limits")
	}
	// Never emit a literal CR into the display. The unprefixed marker cannot
	// be mistaken for source, since unified diff prefixes all source lines.
	crlf, marker := []byte("\r\n"), []byte("\n\\ CRLF line ending\n")
	if out.buf.Len()+bytes.Count(out.buf.Bytes(), crlf)*(len(marker)-len(crlf)) > out.limit {
		return errors.New("diff exceeds review output limit")
	}
	display := bytes.ReplaceAll(out.buf.Bytes(), crlf, marker)
	_, err = body.Write(display)
	return err
}

// writeViewBlob materializes one hash-verified blob for an external diff
// viewer. Absent sides (added or deleted files) are simply skipped.
func writeViewBlob(viewDir, side, path string, entry reviewEntry, data []byte) error {
	if entry.oid == "" {
		return nil
	}
	mode := 0644
	if entry.mode == "100755" {
		mode = 0755
	}
	if err := os.MkdirAll(filepath.Join(viewDir, side, filepath.Dir(path)), 0700); err != nil {
		return errors.New("cannot create diff viewer directory")
	}
	if err := os.WriteFile(filepath.Join(viewDir, side, path), data, os.FileMode(mode)); err != nil {
		return errors.New("cannot write diff viewer file")
	}
	return nil
}
