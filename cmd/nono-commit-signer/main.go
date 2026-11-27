// nono-commit-signer implements Git's OpenPGP signing invocation only.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/osmman/nono-approver/internal/socket"
)

const maxPayload = 128 << 10

// approverHome is set only by the e2e build (-ldflags -X); a caller cannot
// change it at run time. Release builds use the account's home directory.
var approverHome string

func main() {
	home, err := approverHome, error(nil)
	if home == "" {
		home, err = socket.AccountHome()
	}
	if err == nil {
		err = run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, func(cwd, key string, payload []byte) error {
			return review(home, cwd, key, payload)
		}, trustedGPG)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "nono-commit-signer:", err)
		os.Exit(1)
	}
}

// These installations (including symlink targets) must be protected from the caller.
func trustedGPG() (string, error) {
	for _, path := range []string{"/opt/homebrew/bin/gpg", "/usr/local/bin/gpg", "/usr/bin/gpg"} {
		if _, err := exec.LookPath(path); err == nil {
			return path, nil
		}
	}
	return "", errors.New("no GPG executable in a supported installation")
}

func run(args []string, in io.Reader, out, status io.Writer, review func(string, string, []byte) error, gpg func() (string, error)) error {
	// git/gpg-interface.c: sign_buffer_gpg. Never forward arbitrary options or filenames.
	if len(args) != 3 || args[0] != "--status-fd=2" || args[1] != "-bsau" {
		return errors.New("expected Git's OpenPGP signing arguments")
	}
	key := args[2]
	if key == "" || len(key) > 512 || !utf8.ValidString(key) || strings.TrimSpace(key) != key || key[0] == '-' || strings.IndexFunc(key, unicode.IsControl) >= 0 {
		return errors.New("invalid signing key selector")
	}
	payload, err := io.ReadAll(io.LimitReader(in, maxPayload+1))
	if err != nil {
		return err
	}
	if len(payload) == 0 || len(payload) > maxPayload {
		return errors.New("empty or oversized unsigned commit")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(cwd) || !utf8.ValidString(cwd) {
		return errors.New("worktree path must be absolute UTF-8")
	}
	if err := review(cwd, key, payload); err != nil {
		return err
	}
	path, err := gpg()
	if err != nil {
		return err
	}
	cmd := exec.Command(path, "--no-textmode", "--status-fd=2", "-bsau", key)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(payload), out, status
	return cmd.Run()
}

func review(home, cwd, key string, payload []byte) error {
	dir := filepath.Join(home, ".nono-approver")
	sockPath := filepath.Join(dir, socket.CommitSocket)
	if !filepath.IsAbs(home) {
		return errors.New("expected absolute account home")
	}
	// Give an app that is just starting a moment to create its socket.
	for i := 0; i < 30; i++ {
		if _, err := os.Lstat(sockPath); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := os.Lstat(sockPath); err != nil {
		return errors.New("nono-approver is not running")
	}
	for _, entry := range []struct {
		path string
		mode os.FileMode
	}{{dir, os.ModeDir | 0700}, {sockPath, os.ModeSocket | 0600}} {
		info, err := os.Lstat(entry.path)
		if err != nil {
			return err
		}
		if info.Mode() != entry.mode || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
			return errors.New("approval socket must be private and owned by the current user")
		}
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
		},
		DisableCompression:     true,
		MaxResponseHeaderBytes: 8192,
	}
	defer transport.CloseIdleConnections()
	return requestGrant(transport, cwd, key, payload)
}

func requestGrant(transport http.RoundTripper, cwd, key string, payload []byte) error {
	client := &http.Client{
		Transport:     transport,
		Timeout:       2 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequest(http.MethodPost, "http://localhost/commit-review", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Nono-Worktree", base64.RawURLEncoding.EncodeToString([]byte(cwd)))
	selector := base64.RawURLEncoding.EncodeToString([]byte(key))
	req.Header.Set("X-Nono-Key", selector)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("signing review refused (HTTP %d); see the host approver for details", resp.StatusCode)
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return errors.New("approval service did not return a JSON grant")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(body) > 4096 || !validGrant(body, fmt.Sprintf("%x", sha256.Sum256(payload)), selector) {
		return errors.New("commit approval denied or digest mismatch")
	}
	return nil
}

func validGrant(body []byte, digest, selector string) bool {
	if !json.Valid(body) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if tok, _ := d.Token(); tok != json.Delim('{') {
		return false
	}
	want := map[string]string{"decision": "granted", "sha256": digest, "key": selector}
	for d.More() {
		tok, _ := d.Token()
		key, ok := tok.(string)
		expected, exists := want[key]
		var value string
		if !ok || !exists || d.Decode(&value) != nil || value != expected {
			return false
		}
		delete(want, key) // Duplicate and unknown fields both fail closed.
	}
	return len(want) == 0
}
