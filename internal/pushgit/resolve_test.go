package pushgit

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func newPushRepo(t *testing.T) (string, func(...string) string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("/usr/bin/git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSuffix(string(out), "\n")
	}
	git("init", "--quiet", "--initial-branch=feature")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--quiet", "--allow-empty", "-m", "fixture")
	remote := filepath.Join(dir, "origin.git")
	git("init", "--quiet", "--bare", remote)
	git("config", "remote.origin.url", remote)
	return dir, git
}

func TestResolveExplicitBranch(t *testing.T) {
	dir, git := newPushRepo(t)
	pushURL := filepath.Join(dir, "push.git")
	git("init", "--quiet", "--bare", pushURL)
	git("config", "remote.origin.pushurl", pushURL)
	subdir := filepath.Join(dir, "subdir")
	if err := os.Mkdir(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, refspec := range []string{"feature:main", "refs/heads/feature:refs/heads/main", "HEAD:main"} {
		got, err := resolve(context.Background(), subdir, []string{"push", "origin", refspec})
		want := intent{
			Worktree: dir, Objects: filepath.Join(dir, ".git", "objects"),
			Destination: pushURL, Remote: "origin",
			SourceRef: "refs/heads/feature", DestinationRef: "refs/heads/main", NewOID: git("rev-parse", "HEAD"),
		}
		if err != nil || got != want {
			t.Fatalf("%s: got %+v, %v; want %+v", refspec, got, err, want)
		}
	}
}

func TestResolvePushDefault(t *testing.T) {
	dir, git := newPushRepo(t)
	git("config", "branch.feature.remote", "origin")
	git("config", "branch.feature.merge", "refs/heads/feature")
	for _, args := range [][]string{{"push"}, {"push", "origin"}} {
		got, err := resolve(context.Background(), dir, args)
		if err != nil || got.Remote != "origin" || got.DestinationRef != "refs/heads/feature" {
			t.Fatalf("git %v: %+v, %v", args, got, err)
		}
	}
	git("config", "branch.feature.merge", "refs/heads/main")
	if _, err := resolve(context.Background(), dir, []string{"push"}); err == nil {
		t.Fatal("simple push accepted a mismatched upstream")
	}
	git("config", "push.default", "upstream")
	got, err := resolve(context.Background(), dir, []string{"push"})
	if err != nil || got.Remote != "origin" || got.DestinationRef != "refs/heads/main" {
		t.Fatalf("upstream push: %+v, %v", got, err)
	}
	git("config", "push.default", "simple")
	git("config", "remote.fork.url", filepath.Join(dir, "origin.git"))
	git("config", "branch.feature.pushRemote", "fork")
	got, err = resolve(context.Background(), dir, []string{"push"})
	if err != nil || got.Remote != "fork" || got.DestinationRef != "refs/heads/feature" {
		t.Fatalf("triangular simple push: %+v, %v", got, err)
	}
}

func TestResolveLinkedWorktreeAndPushURLRewrite(t *testing.T) {
	dir, git := newPushRepo(t)
	linked := filepath.Join(dir, "linked")
	git("worktree", "add", "--quiet", "-b", "linked", linked)
	git("config", "remote.origin.url", "https://alias.example.invalid/origin.git")
	git("config", "url."+dir+"/.pushInsteadOf", "https://alias.example.invalid/")
	got, err := resolve(context.Background(), linked, []string{"push", "origin", "HEAD"})
	if err != nil || got.Worktree != linked || got.Objects != filepath.Join(dir, ".git", "objects") ||
		got.SourceRef != "refs/heads/linked" || got.Destination != filepath.Join(dir, "origin.git") {
		t.Fatalf("linked worktree: %+v, %v", got, err)
	}
}

func TestResolveRefusesUnsupportedPush(t *testing.T) {
	dir, git := newPushRepo(t)
	for _, args := range [][]string{
		{"push", "--force", "origin"},
		{"push", "origin", "+feature"},
		{"push", "origin", ":main"},
		{"push", "origin", "feature:"},
		{"push", "origin", "feature:refs/tags/main"},
		{"push", "origin", "refs/heads/*"},
		{"push", "origin", "feature", "main"},
		{"push", "https://example.invalid/repo.git", "feature"},
	} {
		if _, err := resolve(context.Background(), dir, args); err == nil {
			t.Fatalf("accepted git %v", args)
		}
	}
	git("tag", "feature")
	if _, err := resolve(context.Background(), dir, []string{"push", "origin", "feature"}); err == nil {
		t.Fatal("accepted a source name shared by a branch and tag")
	}
	git("config", "remote.origin.pushurl", "https://primary.example.invalid/repo.git")
	git("config", "--add", "remote.origin.pushurl", "https://backup.example.invalid/repo.git")
	if _, err := resolve(context.Background(), dir, []string{"push", "origin", "refs/heads/feature"}); err == nil {
		t.Fatal("accepted multiple push URLs")
	}
}

func TestResolveDoesNotDisplayURLCredentials(t *testing.T) {
	dir, git := newPushRepo(t)
	git("config", "remote.origin.pushurl", "https://test-user:fixture-secret@example.invalid/repo.git")
	_, err := resolve(context.Background(), dir, []string{"push", "origin", "feature"})
	if err == nil || strings.Contains(err.Error(), "fixture-secret") || strings.Contains(err.Error(), "test-user") {
		t.Fatalf("credential URL: %v", err)
	}
}

func TestResolveRefusesSkippedPrePushHook(t *testing.T) {
	dir, git := newPushRepo(t)
	hook := filepath.Join(dir, ".git", "hooks", "pre-push")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	args := []string{"push", "origin", "feature"}
	if _, err := resolve(context.Background(), dir, args); err == nil || !strings.Contains(err.Error(), "pre-push hook") {
		t.Fatalf("pre-push hook: %v", err)
	}
	git("config", "core.hooksPath", os.DevNull)
	if _, err := resolve(context.Background(), dir, args); err != nil {
		t.Fatalf("disabled hook: %v", err)
	}
}

func TestResolveRefusesConfiguredExtraUpdates(t *testing.T) {
	dir, git := newPushRepo(t)
	args := []string{"push", "origin", "feature"}
	for key, value := range map[string]string{
		"remote.origin.push":     "refs/heads/*:refs/heads/*",
		"remote.origin.mirror":   "true",
		"push.followTags":        "true",
		"push.recurseSubmodules": "on-demand",
	} {
		git("config", key, value)
		if _, err := resolve(context.Background(), dir, args); err == nil {
			t.Fatalf("accepted %s", key)
		}
		git("config", "--unset", key)
	}
}

func TestResolveRefusesEnvironmentSelectionAndCancellation(t *testing.T) {
	dir, _ := newPushRepo(t)
	args := []string{"push", "origin", "feature"}
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(dir, "another-store"))
	if _, err := resolve(context.Background(), dir, args); err == nil || !strings.Contains(err.Error(), "GIT_OBJECT_DIRECTORY") {
		t.Fatalf("object directory override: %v", err)
	}
	t.Setenv("GIT_OBJECT_DIRECTORY", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := resolve(ctx, dir, args); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}
