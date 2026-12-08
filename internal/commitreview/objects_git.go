package commitreview

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	reviewObjectLimit = 1 << 20
	reviewObjectTotal = 16 << 20
	reviewPackTotal   = 128 << 20
	reviewPackEntries = 128
)

// All source files are read under the registered repository's object-store handle.
type reviewObjects struct {
	ctx        context.Context
	dir        string
	viewDir    string
	in         io.WriteCloser
	out        *bufio.Reader
	total      int
	reads      int
	looseBytes int64
	root       *os.Root
}

func openReviewObjects(ctx context.Context, commonRoot *os.Root, scratchDir string) (*reviewObjects, func(), error) {
	if scratchDir == "" || !filepath.IsAbs(scratchDir) {
		return nil, nil, errors.New("commit review requires a private absolute scratch directory")
	}
	dirInfo, err := commonRoot.Lstat("objects")
	if err != nil || !dirInfo.IsDir() {
		return nil, nil, errors.New("Git object directory is not a physical directory")
	}
	objectsRoot, err := commonRoot.OpenRoot("objects")
	if err != nil {
		return nil, nil, errors.New("Git object directory is not a physical directory")
	}
	if st, err := objectsRoot.Stat("."); err != nil || !os.SameFile(dirInfo, st) {
		_ = objectsRoot.Close()
		return nil, nil, errors.New("Git object directory is not a physical directory")
	}
	dir, err := os.MkdirTemp(scratchDir, "nono-review-")
	if err != nil {
		_ = objectsRoot.Close()
		return nil, nil, errors.New("cannot create private Git review directory")
	}
	remove := func() { _ = os.RemoveAll(dir) }
	for _, name := range []string{"objects/pack", "refs"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0700); err != nil {
			remove()
			_ = objectsRoot.Close()
			return nil, nil, errors.New("cannot create private Git review layout")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "HEAD"), []byte("ref: refs/heads/review\n"), 0600); err != nil {
		remove()
		_ = objectsRoot.Close()
		return nil, nil, errors.New("cannot initialize private Git review layout")
	}
	o := &reviewObjects{ctx: ctx, dir: dir, root: objectsRoot}
	if err := o.copyPacks(); err != nil {
		remove()
		_ = objectsRoot.Close()
		return nil, nil, err
	}
	childCtx, stop := context.WithCancel(ctx)
	cmd := o.git(childCtx, "cat-file", "--batch-command")
	o.in, err = cmd.StdinPipe()
	if err == nil {
		var pipe io.ReadCloser
		pipe, err = cmd.StdoutPipe()
		if err == nil {
			o.out = bufio.NewReader(pipe)
			err = cmd.Start()
		}
	}
	if err != nil {
		stop()
		remove()
		_ = objectsRoot.Close()
		return nil, nil, errors.New("cannot start trusted Git object reader")
	}
	return o, func() {
		stop()
		_ = o.in.Close()
		_ = cmd.Wait()
		remove()
		_ = objectsRoot.Close()
	}, nil
}

func (o *reviewObjects) git(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/usr/bin/git", append([]string{"--no-replace-objects",
		"-c", "protocol.allow=never", "-c", "core.deltaBaseCacheLimit=4m"}, args...)...)
	cmd.Dir = o.dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "GIT_DIR=" + o.dir, "HOME=" + o.dir,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1", "GIT_NO_LAZY_FETCH=1"}
	return cmd
}

// Only copy named data files. The reader never sees the source config, refs,
// grafts, attributes, alternates, multi-pack index, or promisor markers.
func (o *reviewObjects) copyPacks() error {
	if err := o.ctx.Err(); err != nil {
		return err
	}
	st, err := o.root.Lstat("pack")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("cannot open physical Git pack directory")
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return errors.New("cannot open physical Git pack directory")
	}
	f, err := o.root.OpenFile("pack", metadataReadFlags|syscall.O_DIRECTORY, 0)
	if err != nil {
		return errors.New("cannot open physical Git pack directory")
	}
	defer f.Close()
	es, err := f.ReadDir(reviewPackEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return errors.New("cannot enumerate Git packs within review limits")
	}
	if len(es) > reviewPackEntries {
		return errors.New("cannot enumerate Git packs within review limits")
	}
	packs, indexes := map[string]bool{}, map[string]bool{}
	for _, e := range es {
		name := e.Name()
		base, ext, ok := strings.Cut(name, ".")
		if !ok || !strings.HasPrefix(base, "pack-") || !reviewOID(base[5:]) {
			continue
		}
		if ext != "pack" && ext != "idx" {
			continue
		}
		lst, err := o.root.Lstat(filepath.Join("pack", name))
		if err != nil {
			continue
		}
		if lst.Mode()&os.ModeSymlink != 0 {
			return errors.New("cannot open physical Git pack directory")
		}
		if !lst.Mode().IsRegular() {
			continue
		}
		switch ext {
		case "pack":
			packs[base] = true
		case "idx":
			indexes[base] = true
		}
	}
	remaining := int64(reviewPackTotal)
	for name := range packs {
		if !indexes[name] {
			return errors.New("Git pack is missing its index")
		}
		for _, ext := range []string{".pack", ".idx"} {
			n, err := o.copyObjectFile(filepath.Join("pack", name+ext), remaining)
			if err != nil {
				return errors.New("cannot copy Git pack within review limits")
			}
			remaining -= n
		}
	}
	return nil
}

type reviewCopyReader struct {
	ctx context.Context
	src io.Reader
}

func (r reviewCopyReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

func (o *reviewObjects) copyObjectFile(name string, max int64) (int64, error) {
	if err := o.ctx.Err(); err != nil {
		return 0, err
	}
	st, err := o.root.Lstat(name)
	if err != nil {
		return 0, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() || st.Size() > max {
		return 0, errors.New("Git object file is not an ordinary file within review limits")
	}
	src, err := o.root.OpenFile(name, metadataReadFlags, 0)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	fst, err := src.Stat()
	if err != nil || !os.SameFile(st, fst) || !fst.Mode().IsRegular() || fst.Size() != st.Size() {
		return 0, errors.New("Git object file is not an ordinary file within review limits")
	}
	dstPath := filepath.Join(o.dir, "objects", name)
	if err := os.MkdirAll(filepath.Dir(dstPath), 0700); err != nil {
		return 0, err
	}
	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(dst, io.LimitReader(reviewCopyReader{o.ctx, src}, max+1))
	closeErr := dst.Close()
	if err != nil || closeErr != nil || n != st.Size() || n > max {
		return 0, errors.New("cannot copy stable Git object data within review limits")
	}
	return n, nil
}

func reviewOID(s string) bool {
	if len(s) != 40 || s == "0000000000000000000000000000000000000000" {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (o *reviewObjects) read(oid, kind string) ([]byte, error) {
	o.reads++
	if o.reads > 2048 || !reviewOID(oid) {
		return nil, errors.New("Git object ID or count exceeds review limits")
	}
	prefix := oid[:2]
	st, err := o.root.Lstat(prefix)
	if err == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return nil, errors.New("loose Git object prefix is not a physical directory")
		}
		if err := os.MkdirAll(filepath.Join(o.dir, "objects", prefix), 0700); err != nil {
			return nil, errors.New("cannot create private loose-object directory")
		}
		name := filepath.Join(prefix, oid[2:])
		if _, err := os.Stat(filepath.Join(o.dir, "objects", name)); errors.Is(err, os.ErrNotExist) {
			n, err := o.copyObjectFile(name, min(int64(reviewObjectLimit+(64<<10)), int64(2*reviewObjectTotal)-o.looseBytes))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, errors.New("cannot copy loose Git object within review limits")
			}
			o.looseBytes += n
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("cannot inspect loose Git object directory")
	}
	size, err := o.header("info", oid, kind)
	if err != nil {
		return nil, err
	}
	o.total += size
	if o.total > reviewObjectTotal {
		return nil, errors.New("Git object data exceeds review limits")
	}
	if actual, err := o.header("contents", oid, kind); err != nil || actual != size {
		return nil, errors.New("inconsistent Git object response")
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(o.out, data); err != nil {
		return nil, errors.New("incomplete Git object data")
	}
	if end, err := o.out.ReadByte(); err != nil || end != '\n' {
		return nil, errors.New("invalid Git object framing")
	}
	// Hardened verification via isolated /usr/bin/git hash-object (private verified bytes only).
	cmd := o.git(o.ctx, "hash-object", "-t", kind, "--literally", "--stdin")
	digest := &reviewOutput{limit: 41}
	cmd.Stdin, cmd.Stdout = bytes.NewReader(data), digest
	if err := cmd.Run(); err != nil || digest.buf.String() != oid+"\n" {
		return nil, errors.New("Git object failed hardened hash verification")
	}
	return data, nil
}

func (o *reviewObjects) header(command, oid, kind string) (int, error) {
	if _, err := fmt.Fprintf(o.in, "%s %s\n", command, oid); err != nil {
		return 0, errors.New("Git object reader stopped")
	}
	line, err := o.out.ReadSlice('\n')
	if err != nil {
		return 0, errors.New("invalid Git object response")
	}
	fields := strings.Split(strings.TrimSuffix(string(line), "\n"), " ")
	if len(fields) != 3 || fields[0] != oid || fields[1] != kind {
		return 0, errors.New("missing Git object or unexpected object type")
	}
	n, err := strconv.Atoi(fields[2])
	if err != nil || n < 0 || n > reviewObjectLimit {
		return 0, errors.New("Git object exceeds review size limit")
	}
	return n, nil
}
