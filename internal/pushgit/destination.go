package pushgit

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// SSH operands keep their spelling because changing the form can change the
// meaning of a relative path or a percent escape. Local paths become physical.
func canonicalDestination(cwd, raw string) (string, error) {
	invalid := errors.New("invalid push destination")
	if !validDestinationText(raw) || strings.HasPrefix(raw, "-") {
		return "", invalid
	}
	if scheme, rest, found := strings.Cut(raw, "://"); found {
		if scheme != "ssh" && scheme != "file" {
			return "", errors.New("push review supports only SSH and local bare repositories")
		}
		slash := strings.IndexByte(rest, '/')
		if slash < 0 || strings.ContainsAny(rest, "?#") {
			return "", invalid
		}
		authority := rest[:slash]
		path, err := url.PathUnescape(rest[slash:])
		if err != nil || !validDestinationText(path) {
			return "", invalid
		}
		if scheme == "file" {
			if authority != "" && !strings.EqualFold(authority, "localhost") {
				return "", errors.New("push review requires a local file URL")
			}
			return localDestination(cwd, path)
		}
		if !validSSHAuthority(authority, true) {
			return "", invalid
		}
		return raw, nil
	}
	colon, slash := strings.IndexByte(raw, ':'), strings.IndexByte(raw, '/')
	if colon < 0 || slash >= 0 && slash < colon {
		return localDestination(cwd, raw)
	}
	if opening := strings.IndexByte(raw[:colon], '['); opening >= 0 {
		// A bracketed IPv6 literal contains colons before the path separator.
		closing := strings.IndexByte(raw[opening:], ']')
		if closing < 0 || opening+closing+1 >= len(raw) || raw[opening+closing+1] != ':' {
			return "", invalid
		}
		colon = opening + closing + 1
	}
	path := raw[colon+1:]
	if path == "" || path[0] == '-' || path[0] == ':' || !validSSHAuthority(raw[:colon], false) {
		return "", invalid
	}
	return raw, nil
}

func validDestinationText(s string) bool {
	return s != "" && len(s) <= 4096 && strings.TrimSpace(s) != "" && utf8.ValidString(s) &&
		strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func validSSHAuthority(authority string, withPort bool) bool {
	if user, host, found := strings.Cut(authority, "@"); found {
		if !validSSHName(user) {
			return false
		}
		authority = host
	}
	var tail string
	if strings.HasPrefix(authority, "[") {
		addr, rest, found := strings.Cut(authority[1:], "]")
		ip, err := netip.ParseAddr(addr)
		if !found || err != nil || !ip.Is6() || ip.Zone() != "" {
			return false
		}
		tail = rest
	} else {
		host := authority
		if i := strings.IndexByte(authority, ':'); i >= 0 {
			host, tail = authority[:i], authority[i:]
		}
		if !validSSHName(host) {
			return false
		}
	}
	if tail == "" {
		return true
	}
	if !withPort || tail[0] != ':' || len(tail) < 2 || len(tail) > 6 {
		return false
	}
	port, err := strconv.ParseUint(tail[1:], 10, 16)
	return err == nil && port > 0
}

func validSSHName(name string) bool {
	if name == "" || name[0] == '-' {
		return false
	}
	for _, r := range name {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

func localDestination(cwd, path string) (string, error) {
	invalid := errors.New("push review requires a local bare Git repository")
	if !filepath.IsAbs(path) {
		if !filepath.IsAbs(cwd) {
			return "", invalid
		}
		// Preserve the meaning of .. after a symlink until it is resolved.
		path = cwd + "/" + path
	}
	physical, err := filepath.EvalSymlinks(path)
	if err != nil || !validDestinationText(physical) {
		return "", invalid
	}
	// receive-pack tries a nested .git first. A commondir can also redirect writes.
	for _, name := range []string{".git", "commondir"} {
		if _, err := os.Lstat(filepath.Join(physical, name)); !errors.Is(err, os.ErrNotExist) {
			return "", invalid
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := gitCommand(ctx, cwd, []string{"LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"},
		"--no-replace-objects", "--git-dir="+physical, "rev-parse", "--is-bare-repository")
	out, err := cmd.Output()
	if err != nil || string(out) != "true\n" {
		return "", invalid
	}
	return physical, nil
}
