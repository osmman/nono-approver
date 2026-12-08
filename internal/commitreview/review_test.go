package commitreview

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/osmman/nono-approver/internal/review"
)

func treeDiff(ctx context.Context, worktree, scratchDir, parent, tree string) (string, error) {
	_, common, err := gitDirs(worktree)
	if err != nil {
		return "", err
	}
	store, err := os.OpenRoot(common)
	if err != nil {
		return "", err
	}
	defer store.Close()
	return diffFromCommon(ctx, store, scratchDir, parent, tree, "")
}

func readWorktreeState(t *testing.T, worktree string) (worktreeState, error) {
	t.Helper()
	gitDir, common, err := gitDirs(worktree)
	if err != nil {
		return worktreeState{}, err
	}
	return readRegisteredState(worktree, testRoot(t, gitDir), testRoot(t, common))
}

func testRoot(t *testing.T, path string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}

func TestParseCommitPayloadRejectsUnsupportedHeadersAndText(t *testing.T) {
	tree := strings.Repeat("a", 40)
	parent := strings.Repeat("b", 40)
	base := "tree " + tree + "\nparent " + parent +
		"\nauthor Test User <test@example.org> 1 +0000" +
		"\ncommitter Test User <test@example.org> 1 +0000\n\nmessage\n"
	for name, payload := range map[string][]byte{
		"signature": []byte(strings.Replace(base, "\n\n", "\ngpgsig signature\n\n", 1)),
		"merge":     []byte(strings.Replace(base, "\nparent "+parent, "\nparent "+parent+"\nparent "+parent, 1)),
		"bad utf8":  append([]byte(base[:len(base)-8]), 0xff, '\n'),
		"NUL":       []byte(base + "\x00"),
		"oversized": bytes.Repeat([]byte{'x'}, maxPayloadBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseCommitPayload(payload); err == nil {
				t.Fatal("accepted unsupported payload")
			}
		})
	}

	parsed, err := parseCommitPayload([]byte(base))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.tree != tree || parsed.parent != parent || parsed.message != "message\n" {
		t.Fatalf("unexpected parse result: %#v", parsed)
	}
}

func TestDisplayMessageMakesAmbiguousTextVisible(t *testing.T) {
	got := displayMessage("  subject  \nnext\tline\r\nx\\x20\u202e")
	want := "  subject  \n" + `next\tline\r` + "\n" + `x\\x20\u202e`
	if got != want {
		t.Fatalf("displayMessage() = %q, want %q", got, want)
	}
}

// A parser that ignores a header or normalizes a message could describe bytes
// other than the ones Git asked to sign. Every accepted input must round-trip.
func FuzzCommitPayload(f *testing.F) {
	tree := "tree " + strings.Repeat("a", 40) + "\n"
	ident := "User <test@example.org> 1700000000 +0000"
	fields := "author " + ident + "\ncommitter " + ident + "\n\n"
	f.Add([]byte(tree + fields + "first\n"))
	f.Add([]byte(tree + "parent " + strings.Repeat("b", 40) + "\n" + fields + "line 1\n\nline 2"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		p, err := parseCommitPayload(raw)
		if err != nil {
			return
		}
		headers := "tree " + p.tree + "\n"
		if p.parent != "" {
			headers += "parent " + p.parent + "\n"
		}
		if headers+"author "+p.author+"\ncommitter "+p.committer+"\n\n"+p.message != string(raw) {
			t.Fatal("accepted bytes not represented by the parsed commit")
		}
	})
}

func TestGitDirsAcceptsOrdinaryAndRegisteredLinkedWorktrees(t *testing.T) {
	repo := newGitRepo(t)
	runGit(t, repo, "commit", "--allow-empty", "-m", "first")

	gitDir, commonDir, err := gitDirs(repo)
	if err != nil {
		t.Fatal(err)
	}
	if gitDir != filepath.Join(repo, ".git") || commonDir != gitDir {
		t.Fatalf("ordinary git dirs = %q, %q", gitDir, commonDir)
	}

	linked := filepath.Join(filepath.Dir(repo), "linked")
	runGit(t, repo, "worktree", "add", "--quiet", "-b", "linked-branch", linked, "HEAD")
	t.Cleanup(func() { _ = os.RemoveAll(linked) })
	gitDir, commonDir, err = gitDirs(linked)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(filepath.Dir(gitDir)) != commonDir {
		t.Fatalf("linked gitdir %q does not lead to common dir %q", gitDir, commonDir)
	}
}

func TestPreviewRecheckDetectsBranchSwitchWithSameTip(t *testing.T) {
	repo := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("first\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "tracked.txt")
	runGit(t, repo, "commit", "-m", "first")
	parent := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD")))

	linked := filepath.Join(filepath.Dir(repo), "linked")
	runGit(t, repo, "worktree", "add", "--quiet", "-b", "review-branch", linked, parent)
	t.Cleanup(func() { _ = os.RemoveAll(linked) })

	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("second\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "tracked.txt")
	runGit(t, repo, "commit", "-m", "second")
	tree := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD^{tree}")))
	payload := []byte("tree " + tree + "\nparent " + parent +
		"\nauthor Test User <test@example.org> 1 +0000" +
		"\ncommitter Test User <test@example.org> 1 +0000\n\n  subject  \nnext\tline\r\n")

	gitDir, common, err := gitDirs(linked)
	if err != nil {
		t.Fatal(err)
	}
	prompt, recheck, err := preview(context.Background(), linked, testRoot(t, gitDir), testRoot(t, common), t.TempDir(), review.DiffViewer{}, "fixture key", payload)
	if err != nil {
		t.Fatal(err)
	}
	details := prompt.Details()
	if !strings.Contains(details, `Branch: "refs/heads/review-branch"`) ||
		!strings.Contains(details, "\n  subject  \n") ||
		!strings.Contains(details, "tracked.txt") {
		t.Fatalf("preview omitted branch, message, or changed file:\n%s", details)
	}
	if err := recheck(context.Background()); err != nil {
		t.Fatalf("unchanged worktree did not recheck: %v", err)
	}

	runGit(t, repo, "branch", "same-tip", parent)
	runGit(t, linked, "switch", "--quiet", "same-tip")
	if err := recheck(context.Background()); err == nil {
		t.Fatal("recheck accepted a different branch with the same tip")
	}
}

func TestPreviewMaterializesViewerTrees(t *testing.T) {
	repo := newGitRepo(t)
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("old.txt", "old\n", 0600)
	write(filepath.Join("nested", "file.txt"), "before\n", 0600)
	runGit(t, repo, "add", "--", ".")
	runGit(t, repo, "commit", "--quiet", "-m", "first")
	parent := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD")))

	// Stage the commit under review without committing it, as git commit -S would.
	write(filepath.Join("nested", "file.txt"), "after\n", 0600)
	write("added.txt", "added\n", 0600)
	write("script.sh", "#!/bin/sh\n", 0755)
	runGit(t, repo, "rm", "--quiet", "old.txt")
	runGit(t, repo, "add", "--", ".")
	tree := strings.TrimSpace(string(runGit(t, repo, "write-tree")))
	identity := "User <test@example.org> 1700000000 +0000"
	payload := []byte("tree " + tree + "\nparent " + parent +
		"\nauthor " + identity + "\ncommitter " + identity + "\n\nsecond\n")

	viewDir := t.TempDir()
	viewer := review.DiffViewer{Label: "test", Command: []string{"/bin/true", review.BeforePlaceholder, review.AfterPlaceholder},
		Before: filepath.Join(viewDir, "before"), After: filepath.Join(viewDir, "after")}
	gitDir, common, err := gitDirs(repo)
	if err != nil {
		t.Fatal(err)
	}
	prompt, _, err := preview(context.Background(), repo, testRoot(t, gitDir), testRoot(t, common), t.TempDir(), viewer, "fixture key", payload)
	if err != nil {
		t.Fatal(err)
	}
	if prompt.DiffViewer.Label != viewer.Label || prompt.DiffViewer.Before != viewer.Before ||
		prompt.DiffViewer.After != viewer.After || len(prompt.DiffViewer.Command) != 3 {
		t.Fatalf("prompt viewer = %+v, want %+v", prompt.DiffViewer, viewer)
	}
	content := func(side, name string) (string, error) {
		data, err := os.ReadFile(filepath.Join(viewDir, side, name))
		return string(data), err
	}
	if text, err := content("before", filepath.Join("nested", "file.txt")); err != nil || text != "before\n" {
		t.Errorf("parent side of modified file = %q, %v", text, err)
	}
	if text, err := content("after", filepath.Join("nested", "file.txt")); err != nil || text != "after\n" {
		t.Errorf("commit side of modified file = %q, %v", text, err)
	}
	if text, err := content("before", "old.txt"); err != nil || text != "old\n" {
		t.Errorf("parent side of deleted file = %q, %v", text, err)
	}
	if _, err := os.Stat(filepath.Join(viewDir, "after", "old.txt")); !os.IsNotExist(err) {
		t.Errorf("commit side unexpectedly holds the deleted file: %v", err)
	}
	if text, err := content("after", "added.txt"); err != nil || text != "added\n" {
		t.Errorf("commit side of added file = %q, %v", text, err)
	}
	if _, err := os.Stat(filepath.Join(viewDir, "before", "added.txt")); !os.IsNotExist(err) {
		t.Errorf("parent side unexpectedly holds the added file: %v", err)
	}
	info, err := os.Stat(filepath.Join(viewDir, "after", "script.sh"))
	if err != nil || info.Mode().Perm() != 0755 {
		t.Errorf("executable bit lost in viewer tree: %v, %v", info, err)
	}
}

func TestReadWorktreeStateRejectsDetachedAndDeletedBranch(t *testing.T) {
	repo := newGitRepo(t)
	runGit(t, repo, "commit", "--allow-empty", "-m", "first")
	runGit(t, repo, "checkout", "--quiet", "--detach")
	if _, err := readWorktreeState(t, repo); err == nil {
		t.Fatal("accepted detached HEAD")
	}

	runGit(t, repo, "checkout", "--quiet", "-b", "deleted-branch")
	branchRef := filepath.Join(repo, ".git", "refs", "heads", "deleted-branch")
	logPath := filepath.Join(repo, ".git", "logs", "refs", "heads", "deleted-branch")
	if err := os.MkdirAll(filepath.Dir(logPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("branch existed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(branchRef); err != nil {
		t.Fatal(err)
	}
	if _, err := readWorktreeState(t, repo); err == nil {
		t.Fatal("accepted a branch with a reflog but missing ref")
	}
}

func TestRefuseAmendOfInitialCommit(t *testing.T) {
	repo := newGitRepo(t)
	runGit(t, repo, "commit", "--allow-empty", "-m", "first")
	tree := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD^{tree}")))
	gitDir, common, err := gitDirs(repo)
	if err != nil {
		t.Fatal(err)
	}
	const who = "Reviewer <r@example.org> 1700000000 +0000"
	unsigned := []byte("tree " + tree + "\nauthor " + who + "\ncommitter " + who + "\n\namended message\n")
	if _, grant, err := preview(context.Background(), repo, testRoot(t, gitDir), testRoot(t, common), t.TempDir(), review.DiffViewer{}, "fixture key", unsigned); err == nil || grant != nil {
		t.Fatal("accepted parentless amendment on an existing branch")
	}
}

func TestReadWorktreeStateResolvesPackedBranchRef(t *testing.T) {
	repo := newGitRepo(t)
	runGit(t, repo, "commit", "--allow-empty", "-m", "first")
	tip := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD")))
	runGit(t, repo, "pack-refs", "--all", "--prune")
	if _, err := os.Lstat(filepath.Join(repo, ".git", "refs", "heads", "main")); !os.IsNotExist(err) {
		t.Fatalf("branch ref was not packed: %v", err)
	}
	state, err := readWorktreeState(t, repo)
	if err != nil {
		t.Fatal(err)
	}
	if state.tip != tip {
		t.Fatalf("packed branch tip = %q, want %q", state.tip, tip)
	}
}

func TestUnchangedSymlinkDoesNotHideTextChange(t *testing.T) {
	repo := newGitRepo(t)
	if err := os.Symlink("file", filepath.Join(repo, "link")); err != nil {
		t.Fatal(err)
	}
	reviewTestWrite(t, repo, "file", []byte("original\n"))
	runGit(t, repo, "add", "--", "link", "file")
	runGit(t, repo, "commit", "-m", "base")
	parent := strings.TrimSpace(string(runGit(t, repo, "rev-parse", "HEAD")))
	reviewTestWrite(t, repo, "file", []byte("updated\n"))
	runGit(t, repo, "add", "--", "file")
	tree := strings.TrimSpace(string(runGit(t, repo, "write-tree")))
	diff, err := treeDiff(context.Background(), repo, t.TempDir(), parent, tree)
	if err != nil || !strings.Contains(diff, "-original\n+updated\n") || strings.Contains(diff, `"link"`) {
		t.Fatalf("change next to an unchanged symlink: %v, %.512q", err, diff)
	}
}

func TestGitDirsRejectsUnverifiedGitfile(t *testing.T) {
	repo := newGitRepo(t)
	runGit(t, repo, "commit", "--allow-empty", "-m", "first")
	linked := filepath.Join(filepath.Dir(repo), "linked")
	runGit(t, repo, "worktree", "add", "--quiet", "-b", "linked-branch", linked, "HEAD")
	t.Cleanup(func() { _ = os.RemoveAll(linked) })
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := gitDirs(linked); err == nil {
		t.Fatal("accepted an unrelated gitdir without a verified backlink")
	}
}

func TestGitDirsRequiresHostSelectedAbsolutePath(t *testing.T) {
	if _, _, err := gitDirs("."); err == nil {
		t.Fatal("accepted a relative, caller-cwd-dependent worktree")
	}
}

func newGitRepo(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(base, "repo")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("git", "-C", repo, "init", "--quiet", "-b", "main")
	command.Env = gitTestEnv(home)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
	runGit(t, repo, "config", "user.name", "Test User")
	runGit(t, repo, "config", "user.email", "test@example.org")
	runGit(t, repo, "config", "core.hooksPath", "/dev/null")
	return repo
}

func runGit(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	commandArgs := append([]string{"-C", dir}, args...)
	command := exec.Command("git", commandArgs...)
	command.Env = gitTestEnv(filepath.Join(filepath.Dir(dir), "home"))
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return output
}

func gitTestEnv(home string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Test User",
		"GIT_AUTHOR_EMAIL=test@example.org",
		"GIT_COMMITTER_NAME=Test User",
		"GIT_COMMITTER_EMAIL=test@example.org",
	}
}
