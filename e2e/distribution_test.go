//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/osmman/nono-approver/internal/review"
	"github.com/osmman/nono-approver/internal/socket"
)

func readDistributionJSON(t *testing.T, path string, target any) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, target); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	return b
}

func writeDistributionFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Model the pack's single json_merge into a new file. The tests below use the
// real nono CLI for profile resolution, merging, and live approval requests.
func stageDistributionPack(t *testing.T, a *approver) (string, func()) {
	t.Helper()
	var manifest struct {
		Name      string
		Artifacts []struct {
			Type, Path string
			InstallAs  string `json:"install_as"`
		}
		Wiring []struct{ Type, File, Patch string }
	}
	packDir := os.Getenv("NONO_APPROVER_PACK_DIR")
	if packDir == "" {
		t.Skip("set NONO_APPROVER_PACK_DIR to the nono-approver pack checkout for this integration test")
	}
	manifestJSON := readDistributionJSON(t, filepath.Join(packDir, "package.json"), &manifest)
	if manifest.Name != "nono-approver" || len(manifest.Wiring) != 1 || manifest.Wiring[0].Type != "json_merge" {
		t.Fatalf("expected the distribution pack's single json_merge: %+v", manifest)
	}
	wiring := manifest.Wiring[0]
	sibling, ok := strings.CutPrefix(wiring.File, "$PACK_DIR/profiles/")
	if !ok || filepath.Base(sibling) != sibling || filepath.Ext(sibling) != ".json" || !filepath.IsLocal(wiring.Patch) {
		t.Fatalf("unexpected pack wiring paths: %+v", wiring)
	}
	var public, source []byte
	for _, artifact := range manifest.Artifacts {
		if artifact.Type == "plugin" && artifact.Path == wiring.Patch {
			var patch json.RawMessage
			source = readDistributionJSON(t, filepath.Join(packDir, artifact.Path), &patch)
		}
		if artifact.Type == "profile" && artifact.InstallAs == manifest.Name && filepath.IsLocal(artifact.Path) {
			var policy struct{ Extends string }
			public = readDistributionJSON(t, filepath.Join(packDir, artifact.Path), &policy)
			if policy.Extends+".json" != sibling {
				t.Fatalf("public profile extends %q, wiring creates %q", policy.Extends, sibling)
			}
		}
	}
	if public == nil || source == nil {
		t.Fatal("manifest must install the public profile and its wiring template")
	}
	home := filepath.Dir(a.profile)
	quotedHome, err := json.Marshal(home)
	if err != nil {
		t.Fatal(err)
	}
	generated := strings.ReplaceAll(string(source), "$HOME", string(quotedHome[1:len(quotedHome)-1]))
	var materialized struct {
		Filesystem struct{ Deny []string }
		Network    struct {
			Backends map[string]struct{ URL string } `json:"approval_backends"`
			Defaults struct{ Backend string }        `json:"approval_defaults"`
		}
	}
	if err := json.Unmarshal([]byte(generated), &materialized); err != nil {
		t.Fatal(err)
	}
	wantURL := "unix://" + filepath.Join(home, ".nono-approver", "approval.sock")
	if got := materialized.Network.Backends[materialized.Network.Defaults.Backend].URL; got != wantURL {
		t.Fatalf("generated webhook URL = %q, want %q", got, wantURL)
	}
	if !slices.Contains(materialized.Filesystem.Deny, filepath.Join(home, ".nono-approver")) {
		t.Fatal("generated profile must deny the session access to its socket directory")
	}
	conf := filepath.Join(filepath.Dir(home), "conf", "nono")
	installed := filepath.Join(conf, "packages", "osmman", manifest.Name)
	writeDistributionFile(t, filepath.Join(installed, "package.json"), manifestJSON)
	writeDistributionFile(t, filepath.Join(installed, wiring.Patch), source)
	installedProfiles := filepath.Join(installed, "profiles")
	writeDistributionFile(t, filepath.Join(installedProfiles, manifest.Name+".json"), public)
	writeDistributionFile(t, filepath.Join(installedProfiles, sibling), []byte(generated))
	return manifest.Name, func() {
		// Reuse the exact tested layers via user profiles for live execution.
		profiles := filepath.Join(conf, "profiles")
		writeDistributionFile(t, filepath.Join(profiles, manifest.Name+".json"), public)
		writeDistributionFile(t, filepath.Join(profiles, sibling), []byte(generated))
	}
}

func keepDistributionCommandPolicy(t *testing.T, a *approver) {
	t.Helper()
	var base map[string]json.RawMessage
	readDistributionJSON(t, a.profile, &base)
	delete(base, "network")
	delete(base, "filesystem")
	content, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	writeDistributionFile(t, a.profile, content)
}

// Each parallel subtest has its own private directory and an absolute socket
// URL. Both run under the same OS account. The proxy denies the reserved
// .invalid destination before opening an upstream connection.
func TestDistributionSocketRouting(t *testing.T) {
	for _, tc := range []struct {
		name     string
		allowGit bool
	}{
		{name: "allow", allowGit: true},
		{name: "deny"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := tc.name + ".invalid"
			a, run := isolatedFixture(t, func(_ context.Context, details string) review.Decision {
				if tc.allowGit && strings.Contains(details, `"--version"`) {
					return review.AllowOnce
				}
				return review.Deny
			})
			layer, useUserProfiles := stageDistributionPack(t, a)
			keepDistributionCommandPolicy(t, a)
			if out, err := run("true", "--dry-run", "--extends", "osmman/"+layer); err != nil || !strings.Contains(out, "proxy") {
				t.Fatalf("expected namespaced pack to activate the proxy: %v\n%s", err, out)
			}
			useUserProfiles()
			checkPrivateSockets(t, a, run, "--extends", layer)
			out, err := run(gitVersion, "--extends", layer)
			if (err == nil) != tc.allowGit || strings.Contains(out, "git version") != tc.allowGit {
				t.Fatalf("git result did not match approval: %v\n%s", err, out)
			}
			if out, err := run("curl -fsS -o /dev/null --max-time 15 https://"+host+"/", "--extends", layer); err == nil || !strings.Contains(out, "403") {
				t.Fatalf("denied network request succeeded:\n%s", out)
			}
			asked := a.requests()
			if len(asked) != 2 || !strings.Contains(asked[0], `"--version"`) || !strings.Contains(asked[1], `Host: "`+host+`"`) {
				t.Fatalf("expected this profile's command and network requests, got %q", asked)
			}
		})
	}
}

func TestSandboxCannotConnectToApproverSockets(t *testing.T) {
	a, run := isolatedFixture(t, allow)
	checkPrivateSockets(t, a, run)
	dir := filepath.Join(filepath.Dir(a.profile), ".nono-approver")
	for _, grant := range [][]string{{"--write", dir}, {"--allow-unix-socket-bind", filepath.Join(dir, "approval.sock")}} {
		out, err := run("echo CHILD-STARTED", grant...)
		if err == nil || strings.Contains(out, "CHILD-STARTED") || !strings.Contains(out, ".nono-approver") {
			t.Fatalf("expected nono to reject incompatible grant %v before launch: %v\n%s", grant, err, out)
		}
	}
	if out, err := run(gitVersion); err != nil || !strings.Contains(out, "git version") || len(a.requests()) != 1 {
		t.Fatalf("expected the supervisor to reach the same webhook: %v\n%s", err, out)
	}
}

func checkPrivateSockets(t *testing.T, a *approver, run func(string, ...string) (string, error), options ...string) {
	t.Helper()
	home := filepath.Dir(a.profile)
	for _, listen := range []func(string) (*net.UnixListener, error){socket.ListenCommit, socket.ListenPush} {
		l, err := listen(home)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
	}
	for _, name := range []string{"approval.sock", socket.CommitSocket, socket.PushSocket} {
		path := filepath.Join(home, ".nono-approver", name)
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err != nil {
			t.Fatalf("host connection to %s: %v", name, err)
		}
		conn.Close()
		out, err := run(`LC_ALL=C /usr/bin/curl -qsv --noproxy '*' --max-time 3 --unix-socket "$HOME/.nono-approver/`+name+`" http://localhost/`, options...)
		if err == nil || !(strings.Contains(out, "Operation not permitted") || strings.Contains(out, "Permission denied")) {
			t.Fatalf("expected sandbox permission denial for %s: %v\n%s", name, err, out)
		}
	}
}

func TestDistributionSocketPlaceholderIsLiteral(t *testing.T) {
	a, run := isolatedFixture(t, allow)
	profile, err := os.ReadFile(a.profile)
	if err != nil {
		t.Fatal(err)
	}
	// A leading slash passes nono's absolute-path check. The dollar-prefixed
	// component still names a literal directory, so the app gets no request.
	literal := strings.ReplaceAll(string(profile), "unix://"+filepath.Join(filepath.Dir(a.profile), ".nono-approver", "approval.sock"), "unix:///$HOME/.nono-approver/approval.sock")
	if literal == string(profile) {
		t.Fatal("fixture did not replace the webhook URLs")
	}
	if err := os.WriteFile(a.profile, []byte(literal), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run(gitVersion)
	if err == nil || strings.Contains(out, "git version") || !strings.Contains(out, "denied") {
		t.Fatalf("expected literal placeholder to deny the command: %v\n%s", err, out)
	}
	out, err = run("curl -fsS -o /dev/null --max-time 15 https://placeholder.invalid/")
	if err == nil || !strings.Contains(out, "403") {
		t.Fatalf("expected the proxy to deny the CONNECT: %v\n%s", err, out)
	}
	if asked := a.requests(); len(asked) != 0 {
		t.Fatalf("a literal placeholder unexpectedly reached the app: %q", asked)
	}
}
