package pushgit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/osmman/nono-approver/internal/commitreview"
)

type intent struct {
	Worktree       string
	Objects        string
	Destination    string
	SourceRef      string
	DestinationRef string
	NewOID         string
	Remote         string
}

func resolve(ctx context.Context, cwd string, args []string) (intent, error) {
	var proposal intent
	if len(args) == 0 || len(args) > 3 || args[0] != "push" {
		return proposal, errors.New("push review accepts git push [remote [branch[:destination]]]")
	}
	if len(args) > 1 {
		proposal.Remote = args[1]
		if !validPushRemote(proposal.Remote) {
			return proposal, errors.New("push review requires a configured remote name")
		}
	}

	source, target := "HEAD", ""
	if len(args) == 3 {
		var hasTarget bool
		source, target, hasTarget = strings.Cut(args[2], ":")
		if args[2] == "tag" || pushBranchRef(source) == "" || hasTarget && pushBranchRef(target) == "" {
			return proposal, errors.New("push review requires one named branch refspec")
		}
	}

	env, err := resolveEnvironment()
	if err != nil {
		return proposal, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	git := func(args ...string) (string, error) {
		return resolveGit(ctx, cwd, env, args...)
	}

	layout, err := git("rev-parse", "--path-format=absolute", "--show-toplevel",
		"--git-common-dir", "--git-path", "objects", "--show-object-format")
	if err != nil {
		return proposal, err
	}
	paths := strings.Split(strings.TrimSuffix(layout, "\n"), "\n")
	if len(paths) != 4 || paths[3] != "sha1" {
		return proposal, errors.New("push review requires a SHA-1 Git worktree")
	}
	proposal.Worktree, proposal.Objects, err = resolvePaths(cwd, paths[0], paths[1], paths[2])
	if err != nil {
		return proposal, err
	}
	cwd = proposal.Worktree

	ref, err := git("rev-parse", "--symbolic-full-name", "--verify", "--end-of-options", source)
	if err != nil {
		return proposal, err
	}
	proposal.SourceRef = strings.TrimSuffix(ref, "\n")
	if !commitreview.ValidPushBranch(proposal.SourceRef) ||
		source != "HEAD" && proposal.SourceRef != pushBranchRef(source) {
		return proposal, errors.New("push source must resolve to one local branch")
	}
	oid, err := git("show-ref", "--verify", "--hash", "--", proposal.SourceRef)
	if err != nil {
		return proposal, err
	}
	proposal.NewOID = strings.TrimSuffix(oid, "\n")
	if !commitreview.ValidPushOID(proposal.NewOID) {
		return proposal, errors.New("push source must have a full SHA-1 object ID")
	}

	out, err := git("config", "--null", "--list")
	if err != nil {
		return proposal, err
	}
	config := make(pushConfig)
	for entry := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		key, value, hasValue := strings.Cut(entry, "\n")
		if !hasValue {
			value = "true"
		}
		config[key] = append(config[key], value)
	}

	proposal.DestinationRef = proposal.SourceRef
	if len(args) < 3 {
		fetchRemote, err := defaultFetchRemote(config, proposal.SourceRef, git)
		if err != nil {
			return proposal, err
		}
		if proposal.Remote == "" {
			proposal.Remote = config.last(branchConfig(proposal.SourceRef, "pushremote"))
			if proposal.Remote == "" {
				proposal.Remote = config.last("remote.pushdefault")
			}
			if proposal.Remote == "" {
				proposal.Remote = fetchRemote
			}
		}
		proposal.DestinationRef, err = defaultPushRef(config, proposal.SourceRef, proposal.Remote, fetchRemote)
		if err != nil {
			return proposal, err
		}
	} else if target != "" {
		proposal.DestinationRef = pushBranchRef(target)
	}

	if !validPushRemote(proposal.Remote) {
		return proposal, errors.New("push review requires a configured remote name")
	}
	if err := config.checkPush(proposal.Remote); err != nil {
		return proposal, err
	}
	if err := checkPrePushHook(config, git); err != nil {
		return proposal, err
	}
	urls, err := git("remote", "get-url", "--push", "--all", "--", proposal.Remote)
	if err != nil {
		return proposal, err
	}
	raw := strings.TrimSuffix(urls, "\n")
	if raw == "" || strings.ContainsAny(raw, "\r\n\x00") {
		return proposal, errors.New("push review requires exactly one push URL")
	}
	proposal.Destination, err = canonicalDestination(cwd, raw)
	if err != nil {
		return proposal, err
	}
	return proposal, ctx.Err()
}

func resolvePaths(cwd, worktree, common, objects string) (string, string, error) {
	errLayout := errors.New("push review requires a physical worktree and its normal Git object directory")
	for _, path := range []string{cwd, worktree, common, objects} {
		if !filepath.IsAbs(path) || !utf8.ValidString(path) || strings.ContainsAny(path, "\r\n\x00") {
			return "", "", errLayout
		}
	}
	cwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", "", errLayout
	}
	worktree, err = filepath.EvalSymlinks(worktree)
	if err != nil {
		return "", "", errLayout
	}
	relative, err := filepath.Rel(worktree, cwd)
	if err != nil || relative == ".." || strings.HasPrefix(relative, "../") {
		return "", "", errLayout
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return "", "", errLayout
	}
	info, err := os.Lstat(objects)
	if err != nil || !info.IsDir() {
		return "", "", errLayout
	}
	objects, err = filepath.EvalSymlinks(objects)
	if err != nil || objects != filepath.Join(common, "objects") {
		return "", "", errLayout
	}
	return worktree, objects, nil
}

func pushBranchRef(name string) string {
	if name == "" || strings.HasPrefix(name, "-") || strings.HasPrefix(name, "+") {
		return ""
	}
	if !strings.HasPrefix(name, "refs/") {
		name = "refs/heads/" + name
	}
	if !commitreview.ValidPushBranch(name) {
		return ""
	}
	return name
}

func validPushRemote(name string) bool {
	if name == "" || name == "." || strings.HasPrefix(name, "-") || len(name) > 512 {
		return false
	}
	for _, c := range name {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' || c == '.' || c == '/') {
			return false
		}
	}
	return commitreview.ValidPushBranch("refs/heads/" + name)
}

type pushConfig map[string][]string

func (c pushConfig) last(key string) string {
	values := c[key]
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}

func branchConfig(ref, key string) string {
	return "branch." + strings.TrimPrefix(ref, "refs/heads/") + "." + key
}

func defaultFetchRemote(c pushConfig, source string, git func(...string) (string, error)) (string, error) {
	if remote := c.last(branchConfig(source, "remote")); remote != "" {
		return remote, nil
	}
	out, err := git("remote")
	if err != nil {
		return "", err
	}
	remotes := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(remotes) == 1 && remotes[0] != "" {
		return remotes[0], nil
	}
	return "origin", nil
}

func defaultPushRef(c pushConfig, source, selectedRemote, fetchRemote string) (string, error) {
	upstreams := c[branchConfig(source, "merge")]
	if len(upstreams) == 0 && !gitDisabled(c.last("push.autosetupremote")) {
		return "", errors.New("automatic push upstream setup is unsupported")
	}
	switch c.last("push.default") {
	case "current":
		return source, nil
	case "", "simple":
		if selectedRemote != fetchRemote ||
			c.last(branchConfig(source, "remote")) != "" && len(upstreams) == 1 && upstreams[0] == source {
			return source, nil
		}
		return "", errors.New("simple push requires a matching upstream branch")
	case "upstream", "tracking":
		if selectedRemote == fetchRemote && c.last(branchConfig(source, "remote")) != "" &&
			len(upstreams) == 1 && commitreview.ValidPushBranch(upstreams[0]) {
			return upstreams[0], nil
		}
		return "", errors.New("upstream push requires one branch on the upstream remote")
	default:
		return "", errors.New("configured push.default is unsupported")
	}
}

func (c pushConfig) checkPush(remote string) error {
	key := "remote." + remote + "."
	if len(c[key+"url"])+len(c[key+"pushurl"]) == 0 || len(c["remotes."+strings.ToLower(remote)]) != 0 {
		return errors.New("push review requires a configured remote, not a remote group")
	}
	if len(c[key+"push"]) != 0 || !gitDisabled(c.last(key+"mirror")) ||
		len(c[key+"vcs"]) != 0 || len(c[key+"receivepack"]) != 0 ||
		len(c["core.sshcommand"]) != 0 {
		return errors.New("custom push refspecs, mirror mode and custom transports are unsupported")
	}
	if !gitDisabled(c.last("push.followtags")) || !gitDisabled(c.last("push.gpgsign")) ||
		len(c["push.pushoption"]) != 0 {
		return errors.New("automatic push tags, signing or push options are unsupported")
	}
	switch c.last("push.recursesubmodules") {
	case "no":
	case "":
		if gitDisabled(c.last("submodule.recurse")) {
			break
		}
		fallthrough
	default:
		return errors.New("automatic submodule push is unsupported")
	}
	return nil
}

func checkPrePushHook(c pushConfig, git func(...string) (string, error)) error {
	for key, values := range c {
		if strings.HasPrefix(key, "hook.") && strings.HasSuffix(key, ".event") {
			for _, event := range values {
				if event == "pre-push" {
					return errors.New("configured pre-push hooks are unsupported")
				}
			}
		}
	}
	if c.last("core.hookspath") == "/dev/null" {
		return nil
	}
	out, err := git("rev-parse", "--path-format=absolute", "--git-path", "hooks/pre-push")
	if err != nil {
		return err
	}
	path := strings.TrimSuffix(out, "\n")
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n\x00") {
		return errors.New("cannot resolve pre-push hook path")
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("cannot inspect pre-push hook")
	}
	if info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
		return errors.New("executable pre-push hooks are unsupported")
	}
	return nil
}

func gitDisabled(value string) bool {
	switch strings.ToLower(value) {
	case "", "false", "no", "off", "0":
		return true
	default:
		return false
	}
}

func resolveEnvironment() ([]string, error) {
	env := []string{"LC_ALL=C", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0"}
	for _, variable := range os.Environ() {
		name, value, _ := strings.Cut(variable, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			"GIT_NAMESPACE", "GIT_QUARANTINE_PATH", "GIT_INDEX_FILE", "GIT_REPLACE_REF_BASE", "GIT_GRAFT_FILE",
			"GIT_SHALLOW_FILE", "GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM", "GIT_CONFIG",
			"GIT_CONFIG_PARAMETERS", "GIT_EXEC_PATH", "GIT_SSH", "GIT_SSH_COMMAND", "GIT_SSH_VARIANT":
			if value != "" {
				return nil, fmt.Errorf("push review does not support %s", name)
			}
		case "GIT_CONFIG_COUNT":
			if value != "" && value != "0" {
				return nil, errors.New("push review does not support GIT_CONFIG_COUNT")
			}
		case "HOME", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM":
			env = append(env, variable)
		}
	}
	return env, nil
}

type resolveOutput struct{ buffer bytes.Buffer }

func (output *resolveOutput) Write(p []byte) (int, error) {
	if output.buffer.Len()+len(p) > 128<<10 {
		return 0, errors.New("Git metadata exceeds the push review limit")
	}
	return output.buffer.Write(p)
}

func resolveGit(ctx context.Context, cwd string, env []string, args ...string) (string, error) {
	var output resolveOutput
	cmd := gitCommand(ctx, cwd, env, append([]string{"--no-replace-objects"}, args...)...)
	cmd.Stdout = &output
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("cannot resolve push metadata with git %s", args[0])
	}
	return output.buffer.String(), nil
}
