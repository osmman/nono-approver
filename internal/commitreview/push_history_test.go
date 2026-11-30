package commitreview

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPreparePushHistoryPackedLinkedWorktree(t *testing.T) {
	repo := newGitRepo(t)
	runGit(t, repo, "commit", "--allow-empty", "-m", "base")
	old := pushTestRev(t, repo, "HEAD")
	linked := filepath.Join(filepath.Dir(repo), "linked")
	runGit(t, repo, "worktree", "add", "--quiet", "-b", "checked-out", linked, old)
	tree := pushTestRev(t, repo, "HEAD^{tree}")
	first := strings.TrimSpace(string(runGit(t, repo, "commit-tree", tree, "-p", old, "-m", "one\ncontinued\n\nDetails")))
	second := strings.TrimSpace(string(runGit(t, repo, "commit-tree", tree, "-p", first, "-m", "two\u202e\t\\")))
	const branch = "refs/heads/topic/review"
	runGit(t, repo, "update-ref", branch, second)
	runGit(t, repo, "pack-refs", "--all", "--prune")
	runGit(t, repo, "repack", "-ad")

	overlap := filepath.Join(repo, ".git", "review")
	if err := os.Mkdir(overlap, 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := PreparePushHistory(context.Background(), linked, overlap, branch, old, second); err == nil || !strings.Contains(err.Error(), "overlaps") {
		t.Fatalf("linked common Git directory overlaps protected scratch: %v", err)
	}

	scratch := t.TempDir()
	commits, recheck, err := PreparePushHistory(context.Background(), linked, scratch, branch, old, second)
	want := []PushCommit{{first, `"one continued"`}, {second, `"two\u202e\t\\"`}}
	if err != nil || !reflect.DeepEqual(commits, want) {
		t.Fatalf("outgoing commits = %#v, %v, want %#v", commits, err, want)
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 0 {
		t.Fatalf("preview left scratch data behind: %v, %v", entries, err)
	}
	if err := recheck(); err != nil {
		t.Fatalf("unchanged branch: %v", err)
	}
	runGit(t, repo, "update-ref", branch, first, second)
	if err := recheck(); err == nil {
		t.Fatal("branch movement was accepted after approval")
	}
	if commits, recheck, err := PreparePushHistory(context.Background(), linked, scratch, branch, old, second); err == nil || commits != nil || recheck != nil {
		t.Fatalf("mismatched source was accepted: %v", err)
	}
}

func TestPreparePushHistoryRequiresCompleteLinearRange(t *testing.T) {
	repo := newGitRepo(t)
	runGit(t, repo, "commit", "--allow-empty", "-m", "base")
	base := pushTestRev(t, repo, "HEAD")
	tree := pushTestRev(t, repo, "HEAD^{tree}")
	left := strings.TrimSpace(string(runGit(t, repo, "commit-tree", tree, "-p", base, "-m", "left")))
	right := strings.TrimSpace(string(runGit(t, repo, "commit-tree", tree, "-p", base, "-m", "right")))
	merge := strings.TrimSpace(string(runGit(t, repo, "commit-tree", tree, "-p", left, "-p", right, "-m", "merge")))
	next := strings.TrimSpace(string(runGit(t, repo, "commit-tree", tree, "-p", merge, "-m", "next")))
	oversize := strings.TrimSpace(string(runGit(t, repo, "commit-tree", tree, "-p", left, "-m", strings.Repeat("a", maxPushText))))
	const branch = "refs/heads/topic"
	scratch := t.TempDir()
	for _, tc := range []struct{ name, old, tip, reason string }{
		{"diverged", left, right, "fast-forward"},
		{"outgoing merge", left, merge, "outgoing merge commit"},
		{"oversized subject", left, oversize, "exceeds push review limits"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runGit(t, repo, "update-ref", branch, tc.tip)
			commits, recheck, err := PreparePushHistory(context.Background(), repo, scratch, branch, tc.old, tc.tip)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || commits != nil || recheck != nil {
				t.Fatalf("history result = %#v, %v, want refusal containing %q", commits, err, tc.reason)
			}
		})
	}
	runGit(t, repo, "update-ref", branch, next)
	commits, _, err := PreparePushHistory(context.Background(), repo, scratch, branch, merge, next)
	if err != nil || !reflect.DeepEqual(commits, []PushCommit{{next, `"next"`}}) {
		t.Fatalf("merge at remote tip: %#v, %v", commits, err)
	}
	if err := os.Remove(filepath.Join(repo, ".git", "objects", merge[:2], merge[2:])); err != nil {
		t.Fatal(err)
	}
	if commits, recheck, err := PreparePushHistory(context.Background(), repo, scratch, branch, merge, next); err == nil || commits != nil || recheck != nil {
		t.Fatalf("missing boundary commit: %#v, %v", commits, err)
	}
}

func pushTestRev(t *testing.T, repo, revision string) string {
	t.Helper()
	return strings.TrimSpace(string(runGit(t, repo, "rev-parse", revision)))
}
