//go:build e2e && darwin

package e2e

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestPushReviewSSH(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("loopback SSH fixture requires a normal user")
	}
	if _, err := os.Stat("/usr/sbin/sshd"); err != nil {
		t.Skip("system sshd is unavailable")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skip("loopback listener unavailable in the current sandbox")
	}
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	f := newPushHarness(t).fixture(t)
	dir := filepath.Dir(f.repo)
	hostKey, identity := filepath.Join(dir, "host"), filepath.Join(dir, "identity")
	for _, key := range []string{hostKey, identity} {
		must(t)(execIn(dir, f.harness.env, "/usr/bin/ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key))
	}
	account, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	startLoopbackSSHD(t, f, addr, port, account.Username, hostKey, identity+".pub")
	destination := (&url.URL{Scheme: "ssh", User: url.User(account.Username), Host: addr, Path: f.remote}).String()
	must(t)(f.git(f.repo, "remote", "set-url", "origin", destination))

	knownHosts := filepath.Join(dir, "known_hosts")
	installPushSSHPolicy(t, f, knownHosts, identity)
	f.setDecision(func() bool { return true })
	writePinnedHost(t, knownHosts, port, identity+".pub")
	if out, err := f.run("push", "origin", "feature:main"); err == nil || !strings.Contains(out, "REMOTE HOST IDENTIFICATION HAS CHANGED") {
		t.Fatalf("push with a wrong host key should fail during discovery: %v\n%s", err, out)
	}
	if got := f.prompts(); len(got) != 0 {
		t.Fatalf("unverified SSH remote reached the approval dialog: %+v", got)
	}
	f.assertRemote(t, f.base)

	writePinnedHost(t, knownHosts, port, hostKey+".pub")
	out, err := f.run("push", "origin", "feature:main")
	must(t)(out, err)
	f.assertRemote(t, f.tip)
	prompts := f.prompts()
	if len(prompts) != 1 || !strings.Contains(prompts[0].Details(), destination) {
		t.Fatalf("expected one review for the authenticated SSH destination: %+v", prompts)
	}
}

func startLoopbackSSHD(t *testing.T, f *pushFixture, addr string, port int, account, hostKey, authorizedKeys string) {
	t.Helper()
	dir := filepath.Dir(f.repo)
	service := filepath.Join(dir, "serve-git")
	repo := sshShellQuote(f.remote)
	script := fmt.Sprintf(`case "$SSH_ORIGINAL_COMMAND" in
%s) exec /usr/bin/git upload-pack %s ;;
%s) exec /usr/bin/git receive-pack %s ;;
*) exit 126 ;;
esac
`, sshShellQuote("git-upload-pack "+repo), repo, sshShellQuote("git-receive-pack "+repo), repo)
	if err := os.WriteFile(service, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sshd_config")
	config := fmt.Sprintf(`AddressFamily inet
ListenAddress 127.0.0.1
Port %d
HostKey %q
AuthorizedKeysFile %q
PidFile %q
UsePAM no
UseDNS no
PasswordAuthentication no
KbdInteractiveAuthentication no
PubkeyAuthentication yes
PermitRootLogin no
StrictModes no
AllowUsers %q
DisableForwarding yes
PermitTTY no
PermitUserRC no
SetEnv %q BASH_ENV=/dev/null ENV=/dev/null GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
ForceCommand /bin/sh %s
`, port, hostKey, authorizedKeys, filepath.Join(dir, "sshd.pid"), account, "ZDOTDIR="+dir, sshShellQuote(service))
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	logFile, err := os.Create(filepath.Join(dir, "sshd.log"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/sbin/sshd", "-D", "-e", "-f", path)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, f.harness.env, logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		_ = logFile.Close()
	})
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp4", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return
		}
		select {
		case <-done:
			log, _ := os.ReadFile(logFile.Name())
			t.Fatalf("isolated sshd exited during startup:\n%s", log)
		case <-time.After(20 * time.Millisecond):
		}
	}
	log, _ := os.ReadFile(logFile.Name())
	t.Fatalf("isolated sshd did not open its loopback listener:\n%s", log)
}

func sshShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func writePinnedHost(t *testing.T, knownHosts string, port int, publicKey string) {
	t.Helper()
	key, err := os.ReadFile(publicKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(knownHosts, fmt.Appendf(nil, "[127.0.0.1]:%d %s", port, key), 0600); err != nil {
		t.Fatal(err)
	}
}

func installPushSSHPolicy(t *testing.T, f *pushFixture, knownHosts, identity string) {
	t.Helper()
	raw, err := os.ReadFile(f.profile)
	if err != nil {
		t.Fatal(err)
	}
	var profile map[string]any
	if err := json.Unmarshal(raw, &profile); err != nil {
		t.Fatal(err)
	}
	commands := sshPolicyObject(t, profile, "command_policies", "commands")
	git := sshPolicyObject(t, commands, "git")
	git["can_use"] = []string{"ssh"}
	contents := filepath.Dir(filepath.Dir(f.harness.app))
	transport := filepath.Join(contents, "Resources", "push-transport")
	commands["ssh"] = map[string]any{
		"executable": "/usr/bin/ssh",
		"from": map[string]any{
			"session": "deny",
			"git": map[string]any{
				"fs_read":      []string{transport},
				"fs_read_file": []string{knownHosts, identity, identity + ".pub"},
				"network":      map[string]any{"allow_all": true},
				"argv_prepend": []string{
					"-F", "/dev/null", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
					"-o", "GlobalKnownHostsFile=/dev/null", "-o", "UserKnownHostsFile=" + knownHosts,
					"-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-i", identity,
				},
			},
		},
	}
	raw, err = json.Marshal(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.profile, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func sshPolicyObject(t *testing.T, m map[string]any, keys ...string) map[string]any {
	t.Helper()
	for _, key := range keys {
		child, ok := m[key].(map[string]any)
		if !ok {
			t.Fatalf("expected object at %q in the fixture policy", key)
		}
		m = child
	}
	return m
}
