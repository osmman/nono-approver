package commitreview

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func reviewTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("/usr/bin/git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Test Author",
		"GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test Author", "GIT_COMMITTER_EMAIL=test@example.com"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %v: %v: %.512s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func reviewTestWrite(t *testing.T, dir, filename string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filename), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func reviewTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	reviewTestGit(t, dir, "init", "-q", "--object-format=sha1")
	return dir
}

func TestTreeDiffUsesImmutableObjects(t *testing.T) {
	dir := reviewTestRepo(t)
	reviewTestWrite(t, dir, "note.txt", []byte("before\n"))
	reviewTestWrite(t, dir, "old.txt", []byte("deleted\r\n"))
	reviewTestWrite(t, dir, "mode.txt", []byte("mode only\n"))
	reviewTestGit(t, dir, "add", ".")
	first := reviewTestGit(t, dir, "write-tree")
	parent := reviewTestGit(t, dir, "commit-tree", first, "-m", "first")

	initial, err := treeDiff(context.Background(), dir, t.TempDir(), "", first)
	if err != nil || !strings.Contains(initial, "Added \"note.txt\"") || !strings.Contains(initial, "+before\n") {
		t.Fatalf("initial tree review: %v, %.512q", err, initial)
	}

	reviewTestWrite(t, dir, "note.txt", []byte("staged"))
	reviewTestWrite(t, dir, "empty.txt", nil)
	if err := os.Remove(filepath.Join(dir, "old.txt")); err != nil {
		t.Fatal(err)
	}
	reviewTestGit(t, dir, "add", ".")
	reviewTestGit(t, dir, "update-index", "--chmod=+x", "mode.txt")
	proposed := reviewTestGit(t, dir, "write-tree")

	reviewTestWrite(t, dir, "note.txt", []byte("different index\n"))
	reviewTestGit(t, dir, "add", "note.txt")
	reviewTestWrite(t, dir, "note.txt", []byte("different worktree\n"))
	reviewTestWrite(t, dir, ".gitattributes", []byte("*.txt -diff\n"))
	reviewTestGit(t, dir, "config", "diff.external", "/bin/false")
	t.Setenv("GIT_EXTERNAL_DIFF", "/bin/false")
	t.Setenv("GIT_OBJECT_DIRECTORY", filepath.Join(dir, "bogus"))

	out, err := treeDiff(context.Background(), dir, t.TempDir(), parent, proposed)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Changed files (4)", `Added "empty.txt"`, `Deleted "old.txt"`,
		`Modified "mode.txt" (mode 100644 -> 100755)`, "-before\n", "+staged\n",
		`\ No newline at end of file`, "-deleted\n\\ CRLF line ending\n", "Empty file; no text lines.",
		"Content unchanged (mode change only)."} {
		if !strings.Contains(out, text) {
			t.Errorf("review is missing %q: %.1024q", text, out)
		}
	}
	if strings.Contains(out, "different") || strings.Contains(out, "\r") {
		t.Errorf("review included live or deceptive content: %.1024q", out)
	}
}

func TestTreeDiffLinkedWorktreeAndPack(t *testing.T) {
	main := reviewTestRepo(t)
	reviewTestWrite(t, main, "file", []byte("packed parent\n"))
	reviewTestGit(t, main, "add", "file")
	first := reviewTestGit(t, main, "write-tree")
	parent := reviewTestGit(t, main, "commit-tree", first, "-m", "first")
	reviewTestGit(t, main, "update-ref", "HEAD", parent)
	linked := filepath.Join(t.TempDir(), "linked")
	reviewTestGit(t, main, "worktree", "add", "--detach", linked, parent)
	reviewTestGit(t, main, "gc", "--prune=now")
	reviewTestWrite(t, linked, "file", []byte("loose proposed\n"))
	reviewTestGit(t, linked, "add", "file")
	proposed := reviewTestGit(t, linked, "write-tree")
	out, err := treeDiff(context.Background(), linked, t.TempDir(), parent, proposed)
	if err != nil || !strings.Contains(out, "-packed parent\n+loose proposed\n") {
		t.Fatalf("pack / linked review: %v, %.512q", err, out)
	}
}

func TestTreeDiffRejectsForgedObjectAndAlternates(t *testing.T) {
	dir := reviewTestRepo(t)
	reviewTestWrite(t, dir, "file", []byte("original\n"))
	reviewTestGit(t, dir, "add", "file")
	tree := reviewTestGit(t, dir, "write-tree")
	blob := reviewTestGit(t, dir, "rev-parse", ":file")
	reviewTestWrite(t, dir, "file", []byte("forged\n"))
	other := reviewTestGit(t, dir, "hash-object", "-w", "file")
	store := filepath.Join(dir, ".git", "objects")
	fake, err := os.ReadFile(filepath.Join(store, other[:2], other[2:]))
	if err != nil {
		t.Fatal(err)
	}

	alternate := reviewTestRepo(t)
	reviewTestWrite(t, filepath.Join(alternate, ".git", "objects", "info"), "alternates", []byte(store+"\n"))
	if out, err := treeDiff(context.Background(), alternate, t.TempDir(), "", tree); err == nil || out != "" {
		t.Fatalf("alternate was used: %v, %.512q", err, out)
	}
	if err := os.Remove(filepath.Join(store, blob[:2], blob[2:])); err != nil {
		t.Fatal(err)
	}
	reviewTestWrite(t, filepath.Join(store, blob[:2]), blob[2:], fake)
	if out, err := treeDiff(context.Background(), dir, t.TempDir(), "", tree); err == nil || out != "" {
		t.Fatalf("forged blob was accepted: %v, %.512q", err, out)
	}
}

func TestTreeDiffRejectsUnsafeContentAndOutputOverflow(t *testing.T) {
	dir := reviewTestRepo(t)
	for _, tc := range []struct {
		text []byte
		want string
	}{
		{[]byte("pre\x00post"), "binary"},
		{[]byte("pre\u202epost"), "deceptive"},
		{bytes.Repeat([]byte("\r\n"), 200000), "output limit"},
	} {
		reviewTestWrite(t, dir, "file", tc.text)
		reviewTestGit(t, dir, "add", "file")
		tree := reviewTestGit(t, dir, "write-tree")
		if out, err := treeDiff(context.Background(), dir, t.TempDir(), "", tree); err == nil || !strings.Contains(err.Error(), tc.want) || out != "" {
			t.Fatalf("wanted denial for %q; got %v, %.512q", tc.want, err, out)
		}
	}
	reviewTestGit(t, dir, "update-index", "--add", "--cacheinfo",
		"120000,"+reviewTestGit(t, dir, "rev-parse", ":file")+",symlink")
	tree := reviewTestGit(t, dir, "write-tree")
	if out, err := treeDiff(context.Background(), dir, t.TempDir(), "", tree); err == nil || !strings.Contains(err.Error(), "mode") || out != "" {
		t.Fatalf("wanted denial for symlink; got %v, %.512q", err, out)
	}
}

func TestParseReviewTreeRejectsMalformedEntries(t *testing.T) {
	entry := func(mode, name string) string {
		return mode + " " + name + "\x00" + strings.Repeat("a", 20)
	}
	for _, tree := range []string{
		entry("100644", "a") + entry("100644", "a"),
		entry("100644", "b") + entry("100644", "a"),
		entry("100644", "../hidden"),
		entry("100644", "a\u202e.txt"),
		entry("100644", "a")[:18],
	} {
		if _, err := parseReviewTree([]byte(tree)); err == nil {
			t.Errorf("accepted malformed Git tree %q", tree)
		}
	}
}

func TestTreeDiffRejectsObjectDirectoryRedirect(t *testing.T) {
	dir := reviewTestRepo(t)
	reviewTestWrite(t, dir, "file", []byte("original\n"))
	reviewTestGit(t, dir, "add", "file")
	tree := reviewTestGit(t, dir, "write-tree")
	blob := reviewTestGit(t, dir, "rev-parse", ":file")

	// Prefix directory replaced by symlink to outside store.
	objs := filepath.Join(dir, ".git", "objects")
	prefixPath := filepath.Join(objs, blob[:2])
	if err := os.RemoveAll(prefixPath); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, prefixPath); err != nil {
		t.Fatal(err)
	}
	if out, err := treeDiff(context.Background(), dir, t.TempDir(), "", tree); err == nil {
		t.Fatalf("object prefix symlink redirect was not rejected: %.512q", out)
	}

	// Leaf file replaced by symlink to outside file (fresh repo).
	dir2 := reviewTestRepo(t)
	reviewTestWrite(t, dir2, "file", []byte("original\n"))
	reviewTestGit(t, dir2, "add", "file")
	tree2 := reviewTestGit(t, dir2, "write-tree")
	blob2 := reviewTestGit(t, dir2, "rev-parse", ":file")
	leaf := filepath.Join(dir2, ".git", "objects", blob2[:2], blob2[2:])
	if err := os.Remove(leaf); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(t.TempDir(), "outside-blob")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, leaf); err != nil {
		t.Fatal(err)
	}
	if out, err := treeDiff(context.Background(), dir2, t.TempDir(), "", tree2); err == nil {
		t.Fatalf("object leaf symlink redirect was not rejected: %.512q", out)
	}

	// Empty or non-absolute scratchDir must be rejected.
	if _, err := treeDiff(context.Background(), dir2, "", "", tree2); err == nil {
		t.Fatalf("empty scratchDir was not rejected")
	}
	if _, err := treeDiff(context.Background(), dir2, "relative/path", "", tree2); err == nil {
		t.Fatalf("relative scratchDir was not rejected")
	}
}
