package commitreview

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"
)

const (
	maxGitMetadataFile = 16 << 20
	maxPointerBytes    = 4096
)

type worktreeState struct {
	worktree string
	ref      string
	tip      string
}

// gitDirs accepts a host-selected worktree and returns its per-worktree and
// common Git directories. Only ordinary .git directories and verified linked
// worktrees are accepted.
func gitDirs(worktree string) (gitDir, commonDir string, err error) {
	if !filepath.IsAbs(worktree) {
		return "", "", errors.New("registered worktree path must be absolute")
	}
	root, err := filepath.Abs(worktree)
	if err != nil {
		return "", "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", fmt.Errorf("resolve registered worktree: %w", err)
	}
	if !directory(root) {
		return "", "", errors.New("registered worktree is not a real directory")
	}
	dotGit := filepath.Join(root, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil {
		return "", "", fmt.Errorf("inspect worktree .git: %w", err)
	}
	switch {
	case info.Mode().IsDir():
		gitDir, err = filepath.EvalSymlinks(dotGit)
		if err != nil || gitDir != dotGit {
			return "", "", errors.New("unsupported or noncanonical .git directory")
		}
		commonDir = gitDir
	case info.Mode().IsRegular():
		gitDir, err = readGitfile(root, dotGit)
		if err != nil {
			return "", "", err
		}
		commonDir, err = linkedCommonDir(dotGit, gitDir)
		if err != nil {
			return "", "", err
		}
	default:
		return "", "", errors.New("unsupported worktree .git layout")
	}
	if !directory(gitDir) || !directory(commonDir) ||
		!directory(filepath.Join(commonDir, "objects")) ||
		!directory(filepath.Join(commonDir, "refs")) ||
		!directory(filepath.Join(commonDir, "refs", "heads")) {
		return "", "", errors.New("incomplete or unsupported Git directory layout")
	}
	if !regular(filepath.Join(gitDir, "HEAD")) {
		return "", "", errors.New("Git HEAD metadata is missing or invalid")
	}
	if _, err := os.Lstat(filepath.Join(commonDir, "reftable")); !errors.Is(err, os.ErrNotExist) {
		return "", "", errors.New("reftable repositories are unsupported")
	}
	return gitDir, commonDir, nil
}

func readGitfile(root, dotGit string) (string, error) {
	data, err := readRegularFile(dotGit, maxPointerBytes)
	if err != nil {
		return "", fmt.Errorf("read linked worktree gitfile: %w", err)
	}
	line, ok := singleLFLine(data)
	if !ok || !strings.HasPrefix(line, "gitdir: ") || len(line) == len("gitdir: ") {
		return "", errors.New("invalid linked worktree gitfile")
	}
	target := strings.TrimPrefix(line, "gitdir: ")
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	target, err = filepath.Abs(target)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil || resolved != target {
		return "", errors.New("linked worktree gitdir is missing or noncanonical")
	}
	if !directory(target) {
		return "", errors.New("linked worktree gitdir is not a real directory")
	}
	return target, nil
}

func linkedCommonDir(dotGit, gitDir string) (string, error) {
	worktrees := filepath.Dir(gitDir)
	common := filepath.Dir(filepath.Dir(gitDir))
	if filepath.Base(worktrees) != "worktrees" || filepath.Base(gitDir) == "" ||
		filepath.Clean(worktrees) != filepath.Join(common, "worktrees") ||
		!directory(worktrees) {
		return "", errors.New("linked worktree gitdir is outside its common worktrees directory")
	}
	backlink, err := readSinglePath(filepath.Join(gitDir, "gitdir"), maxPointerBytes)
	if err != nil {
		return "", fmt.Errorf("linked worktree backlink: %w", err)
	}
	if !filepath.IsAbs(backlink) || filepath.Clean(backlink) != dotGit {
		return "", errors.New("linked worktree backlink does not match the selected worktree")
	}
	if resolved, err := filepath.EvalSymlinks(backlink); err != nil || resolved != dotGit {
		return "", errors.New("linked worktree backlink is not canonical")
	}
	commonValue, err := readSinglePath(filepath.Join(gitDir, "commondir"), maxPointerBytes)
	if err != nil {
		return "", fmt.Errorf("linked worktree common-dir metadata: %w", err)
	}
	if filepath.IsAbs(commonValue) {
		commonValue = filepath.Clean(commonValue)
	} else {
		commonValue = filepath.Clean(filepath.Join(gitDir, commonValue))
	}
	commonValue, err = filepath.EvalSymlinks(commonValue)
	if err != nil || commonValue != common {
		return "", errors.New("linked worktree common-dir metadata is inconsistent")
	}
	if !directory(filepath.Join(common, "worktrees")) {
		return "", errors.New("linked worktree common directory is invalid")
	}
	return common, nil
}

func readSinglePath(path string, limit int64) (string, error) {
	data, err := readRegularFile(path, limit)
	if err != nil {
		return "", err
	}
	value, ok := singleLFLine(data)
	if !ok || value == "" {
		return "", errors.New("invalid path metadata")
	}
	return value, nil
}

func readRegisteredState(root string, gitDir, commonDir *os.Root) (worktreeState, error) {
	var state worktreeState
	head, err := readRootFile(gitDir, "HEAD", maxPointerBytes)
	if err != nil {
		return state, fmt.Errorf("read Git HEAD: %w", err)
	}
	line, ok := singleLFLine(head)
	if !ok || !strings.HasPrefix(line, "ref: ") {
		return state, errors.New("detached or corrupt HEAD is not reviewable")
	}
	ref := strings.TrimPrefix(line, "ref: ")
	if !validRefName(ref) || !strings.HasPrefix(ref, "refs/heads/") {
		return state, errors.New("HEAD does not name a valid local branch")
	}
	tip, err := resolveBranch(commonDir, ref)
	if err != nil {
		return state, err
	}
	if tip == "" {
		if _, err := commonDir.Lstat(filepath.Join("logs", filepath.FromSlash(ref))); err == nil {
			return state, errors.New("branch has a reflog but no ref; unborn state is not provable")
		} else if !errors.Is(err, os.ErrNotExist) {
			return state, err
		}
	}
	state = worktreeState{
		worktree: root,
		ref:      ref,
		tip:      tip,
	}
	return state, nil
}

func resolveBranch(root *os.Root, ref string) (string, error) {
	loose, exists, err := readOptionalRef(root, ref)
	if err != nil {
		return "", err
	}
	packed, packedFound, err := packedRef(root, ref)
	if err != nil {
		return "", err
	}
	if exists {
		if !reviewOID(loose) {
			return "", errors.New("branch reference is corrupt")
		}
		return loose, nil
	}
	if packedFound {
		return packed, nil
	}
	return "", nil
}

func readOptionalRef(root *os.Root, ref string) (value string, exists bool, err error) {
	current := ""
	parts := strings.Split(ref, "/")
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, statErr := root.Lstat(current)
		if errors.Is(statErr, os.ErrNotExist) {
			return "", false, nil
		}
		if statErr != nil {
			return "", false, statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", false, errors.New("symbolic links in branch references are unsupported")
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", false, errors.New("invalid branch reference directory")
		}
		if i == len(parts)-1 {
			if !info.Mode().IsRegular() {
				return "", false, errors.New("branch reference is not a regular file")
			}
			data, readErr := readRootFile(root, current, maxPointerBytes)
			if readErr != nil {
				return "", false, readErr
			}
			value, ok := singleLFLine(data)
			if !ok {
				return "", false, errors.New("branch reference contains invalid data")
			}
			return value, true, nil
		}
	}
	return "", false, nil
}

var packedRefLine = regexp.MustCompile(`^([0-9a-f]{40}) (.+)$`)

func packedRef(root *os.Root, ref string) (string, bool, error) {
	data, err := readRootFile(root, "packed-refs", maxGitMetadataFile)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read packed refs: %w", err)
	}
	if len(data) == 0 || data[len(data)-1] != '\n' || strings.ContainsRune(string(data), '\r') {
		return "", false, errors.New("packed refs metadata is corrupt")
	}
	lines := strings.Split(string(data[:len(data)-1]), "\n")
	found := ""
	previous := ""
	for _, line := range lines {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "^") {
			if !reviewOID(strings.TrimPrefix(line, "^")) || previous == "" {
				return "", false, errors.New("packed refs metadata is corrupt")
			}
			previous = ""
			continue
		}
		match := packedRefLine.FindStringSubmatch(line)
		if match == nil || !reviewOID(match[1]) || !validRefName(match[2]) || previous == match[2] {
			return "", false, errors.New("packed refs metadata is corrupt")
		}
		previous = match[2]
		if match[2] == ref {
			if found != "" {
				return "", false, errors.New("branch appears more than once in packed refs")
			}
			found = match[1]
		}
	}
	return found, found != "", nil
}

func validRefName(ref string) bool {
	if !strings.HasPrefix(ref, "refs/") || strings.HasSuffix(ref, "/") ||
		strings.Contains(ref, "//") || strings.Contains(ref, "..") ||
		strings.Contains(ref, "@{") || ref == "@" {
		return false
	}
	for _, component := range strings.Split(ref, "/") {
		if component == "" || strings.HasPrefix(component, ".") ||
			strings.HasSuffix(component, ".") || strings.HasSuffix(component, ".lock") {
			return false
		}
		for _, r := range component {
			if r <= 0x20 || r == 0x7f || strings.ContainsRune("~^:?*[\\", r) {
				return false
			}
		}
	}
	return utf8.ValidString(ref)
}

func singleLFLine(data []byte) (string, bool) {
	if len(data) == 0 || data[len(data)-1] != '\n' ||
		strings.ContainsAny(string(data[:len(data)-1]), "\r\n") {
		return "", false
	}
	return string(data[:len(data)-1]), true
}

const metadataReadFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK

func readRootFile(root *os.Root, path string, limit int64) ([]byte, error) {
	file, err := root.OpenFile(path, metadataReadFlags, 0)
	if err != nil {
		return nil, err
	}
	return readMetadata(file, limit)
}

func readRegularFile(path string, limit int64) ([]byte, error) {
	file, err := os.OpenFile(path, metadataReadFlags, 0)
	if err != nil {
		return nil, err
	}
	return readMetadata(file, limit)
}

func readMetadata(file *os.File, limit int64) ([]byte, error) {
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() {
		return nil, errors.New("metadata is not a regular file")
	}
	if opened.Size() > limit {
		return nil, errors.New("metadata exceeds the size limit")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("metadata exceeds the size limit")
	}
	return data, nil
}

func regular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

func directory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}
