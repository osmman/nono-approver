package commitreview

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxPushCommits = 128
	maxPushText    = 64 << 10
)

// PushCommit identifies a verified outgoing commit. Subject is quoted and
// escaped for display.
type PushCommit struct {
	OID     string
	Subject string
}

// ValidPushBranch checks the supported fully qualified local branch syntax.
func ValidPushBranch(ref string) bool {
	return len(ref) < maxPointerBytes && strings.HasPrefix(ref, "refs/heads/") && validRefName(ref)
}

// ValidPushOID checks for a full, nonzero lowercase SHA-1 object ID.
func ValidPushOID(oid string) bool {
	return reviewOID(oid)
}

// PreparePushHistory verifies a named source branch and returns every commit
// in the linear oldOID..newOID range, oldest first. scratchDir must be private
// to the approver. Call recheck after approval, before granting the push.
func PreparePushHistory(ctx context.Context, worktree, scratchDir, sourceRef, oldOID, newOID string) ([]PushCommit, func() error, error) {
	if !ValidPushBranch(sourceRef) {
		return nil, nil, errors.New("push source must name a valid local branch")
	}
	if !ValidPushOID(oldOID) || !ValidPushOID(newOID) || oldOID == newOID {
		return nil, nil, errors.New("push requires two different exact lowercase SHA-1 commit IDs")
	}
	if !filepath.IsAbs(worktree) || !utf8.ValidString(worktree) {
		return nil, nil, errors.New("push worktree must be an absolute physical path")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	gitDir, store, err := openPushMetadata(worktree, scratchDir)
	if err != nil {
		return nil, nil, err
	}
	defer store.Close()
	originalStore, err := store.Stat(".")
	if err != nil {
		return nil, nil, err
	}
	commonDir := store.Name()
	if err := checkPushSource(store, sourceRef, newOID); err != nil {
		return nil, nil, err
	}

	buildCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	commits, err := collectPushHistory(buildCtx, store, scratchDir, oldOID, newOID)
	if err != nil {
		return nil, nil, err
	}
	recheck := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		currentGitDir, current, err := openPushMetadata(worktree, scratchDir)
		if err != nil {
			return err
		}
		defer current.Close()
		st, err := current.Stat(".")
		if err != nil || gitDir != currentGitDir || commonDir != current.Name() || !os.SameFile(st, originalStore) {
			return errors.New("push repository changed during review")
		}
		if err := checkPushSource(current, sourceRef, newOID); err != nil {
			return err
		}
		return ctx.Err()
	}
	if err := recheck(); err != nil {
		return nil, nil, err
	}
	return commits, recheck, nil
}

func openPushMetadata(worktree, scratchDir string) (string, *os.Root, error) {
	resolved, err := filepath.EvalSymlinks(worktree)
	if err != nil || resolved != filepath.Clean(worktree) {
		return "", nil, errors.New("push worktree must be an existing physical path")
	}
	if !filepath.IsAbs(scratchDir) {
		return "", nil, errors.New("push review requires a private absolute scratch directory")
	}
	scratch, err := pushDirectoryAncestors(scratchDir)
	if err != nil {
		return "", nil, err
	}
	if err := checkPushIsolation(resolved, scratch); err != nil {
		return "", nil, err
	}
	gitDir, commonDir, err := gitDirs(resolved)
	if err != nil {
		return "", nil, err
	}
	if err := checkPushIsolation(gitDir, scratch); err != nil {
		return "", nil, err
	}
	if gitDir != commonDir {
		if err := checkPushIsolation(commonDir, scratch); err != nil {
			return "", nil, err
		}
	}
	st, err := os.Lstat(commonDir)
	if err != nil || !st.IsDir() {
		return "", nil, errors.New("push Git directory is not a physical directory")
	}
	root, err := os.OpenRoot(commonDir)
	if err != nil {
		return "", nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(st, opened) {
		root.Close()
		return "", nil, errors.New("push Git directory changed while opening")
	}
	return gitDir, root, nil
}

// Compare directory identities as well as paths because macOS volumes can
// treat differently spelled paths as the same directory.
func checkPushIsolation(path string, scratch []os.FileInfo) error {
	repo, err := pushDirectoryAncestors(path)
	if err != nil {
		return err
	}
	for _, ancestor := range repo {
		if os.SameFile(ancestor, scratch[0]) {
			return errors.New("push repository overlaps the approver's directory")
		}
	}
	for _, ancestor := range scratch {
		if os.SameFile(ancestor, repo[0]) {
			return errors.New("push repository overlaps the approver's directory")
		}
	}
	return nil
}

func pushDirectoryAncestors(path string) ([]os.FileInfo, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	var ancestors []os.FileInfo
	for {
		st, err := os.Stat(path)
		if err != nil || !st.IsDir() {
			return nil, errors.New("push review path is not a directory")
		}
		ancestors = append(ancestors, st)
		parent := filepath.Dir(path)
		if parent == path {
			return ancestors, nil
		}
		path = parent
	}
}

func checkPushSource(store *os.Root, sourceRef, newOID string) error {
	tip, err := resolveBranch(store, sourceRef)
	if err != nil {
		return err
	}
	if tip != newOID {
		return errors.New("push source branch no longer matches the proposed commit")
	}
	return nil
}

func collectPushHistory(ctx context.Context, store *os.Root, scratchDir, oldOID, newOID string) ([]PushCommit, error) {
	objects, closeObjects, err := openReviewObjects(ctx, store, scratchDir)
	if err != nil {
		return nil, err
	}
	defer closeObjects()

	// Following one verified parent per outgoing commit proves the full range
	// without reading the history already reachable from the remote tip.
	var commits []PushCommit
	textSize := 0
	for oid := newOID; ; {
		data, err := objects.read(oid, "commit")
		if err != nil {
			return nil, err
		}
		commit, err := parseReviewCommit(data)
		if err != nil {
			return nil, err
		}
		if oid == oldOID {
			break
		}
		if commit.merge {
			return nil, errors.New("push history contains an outgoing merge commit")
		}
		if commit.parent == "" {
			return nil, errors.New("push is not a fast-forward from the remote tip")
		}
		subject := pushSubject(commit.message)
		textSize += len(oid) + len(subject)
		if len(commits) == maxPushCommits || textSize > maxPushText {
			return nil, errors.New("outgoing commit history exceeds push review limits")
		}
		commits = append(commits, PushCommit{OID: oid, Subject: subject})
		oid = commit.parent
	}
	slices.Reverse(commits)
	return commits, ctx.Err()
}

func pushSubject(message []byte) string {
	var subject strings.Builder
	for len(message) > 0 {
		line, rest, _ := bytes.Cut(message, []byte{'\n'})
		message = rest
		line = bytes.TrimRight(line, " \t\r")
		if len(line) == 0 {
			if subject.Len() != 0 {
				break
			}
			continue
		}
		if subject.Len() != 0 {
			subject.WriteByte(' ')
		}
		subject.Write(line)
	}
	return strconv.QuoteToASCII(subject.String())
}
