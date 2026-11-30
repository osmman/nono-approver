package pushgit

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCanonicalDestinationKeepsSSHPathSemantics(t *testing.T) {
	for _, raw := range []string{
		"git@forge.example:team/repo.git",
		"forge-alias:/var/git/repo.git",
		"git@forge.example:22/team/repo.git",
		"forge.example:literal%20space.git",
		"ssh://git@forge.example:2222/~git/repo.git",
		"ssh://git@forge.example/repo%20dir%2Fproject.git",
		"ssh://git@[2001:db8::1]:2222/project.git",
		"git@[2001:db8::1]:team/repo.git",
		"[::1]:/var/git/repo.git",
	} {
		if got, err := canonicalDestination("/worktree", raw); err != nil || got != raw {
			t.Errorf("destination %q = %q, %v", raw, got, err)
		}
	}
}

func TestCanonicalDestinationRejectsAmbiguousOrDangerousOperands(t *testing.T) {
	for _, raw := range []string{
		"", "--force", "git@host:-repo.git", "git@host:", "ext::git-receive-pack a",
		"https://host/repo.git", "git://host/repo.git", "file://some-other-host/repo.git",
		"ssh://-host/repo.git", "ssh://git:password@host/repo.git", "ssh://%2Dhost/repo.git",
		"ssh://git%40host/repo.git", "ssh://host:0/repo.git", "ssh://host:+22/repo.git",
		"ssh://host:65536/repo.git", "ssh://host:/repo.git", "ssh://host:22x/repo.git",
		"ssh://git@[not-an-ip]:22/repo.git", "ssh://git@[::1]extra/repo.git", "git@[::1]extra:repo.git",
		"ssh://git@[fe80::1%25en0]/repo.git", "ssh://git@2001:db8::1/repo.git",
		"ssh://host/repo.git?x", "ssh://host/repo.git#fragment", "ssh://host/repo%00.git",
		"ssh://host/repo%0A.git", "ssh://host/repo%FF.git", "ssh://host/repo%GG.git", "host:repo\tname.git",
	} {
		if got, err := canonicalDestination("/worktree", raw); err == nil {
			t.Errorf("accepted %q as %q", raw, got)
		}
	}
}

func TestCanonicalDestinationResolvesPhysicalBareRepository(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(root, "repo with spaces.git")
	initDestination(t, bare, true)
	link := filepath.Join(root, "remote.git")
	if err := os.Symlink(bare, link); err != nil {
		t.Fatal(err)
	}
	fileURL := (&url.URL{Scheme: "file", Path: link}).String()
	localhost := (&url.URL{Scheme: "file", Host: "localhost", Path: bare}).String()
	for _, raw := range []string{bare, link, "./remote.git", fileURL, localhost} {
		if got, err := canonicalDestination(root, raw); err != nil || got != bare {
			t.Errorf("local destination %q = %q, %v, want %q", raw, got, err, bare)
		}
	}
	worktree := filepath.Join(root, "worktree")
	initDestination(t, worktree, false)
	for _, raw := range []string{worktree, filepath.Join(worktree, ".git"), filepath.Join(root, "missing.git")} {
		if got, err := canonicalDestination(root, raw); err == nil {
			t.Errorf("accepted non-bare destination %q as %q", raw, got)
		}
	}
	initDestination(t, filepath.Join(bare, ".git"), true)
	if got, err := canonicalDestination(root, bare); err == nil {
		t.Errorf("accepted ambiguous bare destination %q as %q", bare, got)
	}
}

func initDestination(t *testing.T, path string, bare bool) {
	t.Helper()
	args := []string{"init"}
	if bare {
		args = append(args, "--bare")
	}
	cmd := exec.CommandContext(t.Context(), "/usr/bin/git", append(args, "--", path)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
}
