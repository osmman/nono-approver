// Package pushgit handles a mediated git push inside the caller's command sandbox.
package pushgit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/osmman/nono-approver/internal/commitreview"
	"github.com/osmman/nono-approver/internal/pushreview"
)

// Run pins the two object IDs and the destination independently of mutable Git
// configuration. Only the host approver can verify the history and grant it.
func Run(ctx context.Context, cwd, home, template string, args []string, out io.Writer) error {
	p, err := resolve(ctx, cwd, args)
	if err != nil {
		return err
	}
	advertisement, err := p.transport(ctx, template, "ls-remote", "--refs", "--exit-code", "--", p.Destination, p.DestinationRef)
	if err != nil {
		return fmt.Errorf("cannot read the existing destination branch: %w", err)
	}
	old, ref, ok := strings.Cut(strings.TrimSuffix(advertisement, "\n"), "\t")
	if !ok || ref != p.DestinationRef || !commitreview.ValidPushOID(old) {
		return errors.New("remote did not advertise one exact destination branch")
	}
	if old == p.NewOID {
		_, err := fmt.Fprintln(out, "Everything up-to-date")
		return err
	}
	update := pushreview.Update{
		Worktree: p.Worktree, Destination: p.Destination, SourceRef: p.SourceRef,
		DestinationRef: p.DestinationRef, OldOID: old, NewOID: p.NewOID,
	}
	if err := pushreview.Authorize(ctx, home, update); err != nil {
		return err
	}
	current, err := resolve(ctx, cwd, args)
	if err != nil || current != p {
		return errors.New("source branch or push destination changed during review")
	}
	// The host proved old..new is a fast-forward. The lease additionally requires
	// the receiver to match the reviewed old tip, even if it moved to another ancestor.
	result, err := p.transport(ctx, template, "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no",
		"--force-with-lease="+p.DestinationRef+":"+old, "--", p.Destination, p.NewOID+":"+p.DestinationRef)
	if err != nil {
		return fmt.Errorf("reviewed push failed: %w", err)
	}
	// Git can report success for an already-up-to-date ref despite a stale lease.
	// That means someone else installed this commit during the review.
	updated := false
	for line := range strings.SplitSeq(result, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) == 1 {
			continue
		}
		if len(fields) != 3 || fields[0] != " " || fields[1] != p.NewOID+":"+p.DestinationRef || updated {
			return errors.New("remote did not report the reviewed fast-forward update")
		}
		updated = true
	}
	if !updated {
		return errors.New("remote did not confirm the reviewed update")
	}
	_, err = fmt.Fprintf(out, "Pushed %s to %s at %s\n", p.NewOID, p.DestinationRef, p.Destination)
	return err
}

func (p intent) transport(ctx context.Context, template string, args ...string) (string, error) {
	// The bundle contains an empty bare repository. Only objects come from the
	// checkout, so remotes, URL rewrites, hooks and tracking refs cannot redirect this push.
	env := []string{
		"LC_ALL=C", "GIT_OBJECT_DIRECTORY=" + p.Objects,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_NO_REPLACE_OBJECTS=1",
		"GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file:ssh",
	}
	if !strings.HasPrefix(p.Destination, "/") {
		// nono puts its SSH shim on the trusted command PATH. Git invokes it
		// directly, allowing the configured SSH policy to own authentication.
		ssh, err := exec.LookPath("ssh")
		if err != nil {
			return "", err
		}
		env = append(env, "GIT_SSH="+ssh, "GIT_SSH_VARIANT=ssh")
		if agent := os.Getenv("SSH_AUTH_SOCK"); agent != "" {
			env = append(env, "SSH_AUTH_SOCK="+agent)
		}
	}
	argv := append([]string{"--no-replace-objects", "--git-dir=" + template, "-c", "core.bare=true"}, args...)
	cmd := gitCommand(ctx, p.Worktree, env, argv...)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr transportOutput
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w (git: %.1024q)", err, strings.TrimSpace(stderr.String()))
	}
	if stdout.truncated {
		return "", errors.New("oversized Git transport response")
	}
	return stdout.String(), nil
}

// The matched command sandbox grants read/execute access to system Git.
func gitCommand(ctx context.Context, cwd string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/usr/bin/git", args...)
	cmd.Dir, cmd.Env = cwd, append(env, "PATH=/usr/bin:/bin")
	return cmd
}

type transportOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (w *transportOutput) String() string { return w.buf.String() }

func (w *transportOutput) Write(b []byte) (int, error) {
	n := min(len(b), (16<<10)-w.buf.Len())
	_, _ = w.buf.Write(b[:n])
	w.truncated = w.truncated || n < len(b)
	return len(b), nil
}
