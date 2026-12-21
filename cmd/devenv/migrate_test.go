package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	legacyTestID   = "env-root-a1b2c3"
	legacyTestPort = 43117
)

// writeLegacyState lays out what a release with the Herdr integration left on
// a Mac for one worktree, and returns the legacy directory.
func writeLegacyState(t *testing.T, cfg config, gitDir string) string {
	t.Helper()
	legacy := filepath.Join(cfg.Root, "herdr")
	reg := &registry{Version: registryVersion, Worktrees: map[string]*worktreeRecord{
		gitDir: {ID: legacyTestID, Port: legacyTestPort, WorktreePath: filepath.Dir(gitDir), GitCommonDir: gitDir},
	}}
	if err := saveRegistry(filepath.Join(legacy, "worktrees.json"), reg); err != nil {
		t.Fatal(err)
	}
	clientKey := filepath.Join(cfg.UserSSHDir, "devenv_herdr_ed25519")
	for path, content := range map[string]string{
		clientKey:                                         "legacy client private\n",
		clientKey + ".pub":                                "legacy client public\n",
		filepath.Join(legacy, "id_ed25519.pub"):           "legacy client public\n",
		filepath.Join(legacy, "known_hosts"):              "[127.0.0.1]:43117 ssh-ed25519 legacy-host\n",
		filepath.Join(legacy, "worktrees.lock"):           "",
		filepath.Join(legacy, "ssh_config"):               "Host devenv-*\n  IdentityFile " + clientKey + "\n",
		filepath.Join(legacy, "ssh_host_ed25519_key"):     "legacy host private\n",
		filepath.Join(legacy, "ssh_host_ed25519_key.pub"): "legacy host public\n",
	} {
		writeFile(t, path, content)
	}
	for _, private := range []string{clientKey, filepath.Join(legacy, "ssh_host_ed25519_key")} {
		if err := os.Chmod(private, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return legacy
}

func legacyIncludeBlock(legacy string) string {
	return "# >>> devenv herdr >>>\nInclude " + filepath.Join(legacy, "ssh_config") + "\n# <<< devenv herdr <<<\n"
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// migrateLikeSetup runs the steps setup and up share. No key may be generated:
// a new key would change what the containers and known_hosts already trust.
func migrateLikeSetup(t *testing.T, cfg config) {
	t.Helper()
	if err := migrateLegacyState(cfg, io.Discard); err != nil {
		t.Fatal(err)
	}
	noKeygen := func(path string) error { return fmt.Errorf("generated %s", path) }
	if err := ensureLoginKeys(cfg, io.Discard, io.Discard, noKeygen); err != nil {
		t.Fatal(err)
	}
	reg, err := loadRegistry(registryPath(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSSHConfigs(cfg, reg, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateLegacyStateKeepsAliasPortAndKeys(t *testing.T) {
	base := t.TempDir()
	cfg := config{Root: filepath.Join(base, "devenv"), UserSSHDir: filepath.Join(base, "ssh"), ContainerUser: "dev"}
	legacy := writeLegacyState(t, cfg, "/repo/.git")
	before := "# personal\nHost github.com\n  User git\n\n"
	after := "\nHost *\n  ServerAliveInterval 30\n"
	writeFile(t, filepath.Join(cfg.UserSSHDir, "config"), before+legacyIncludeBlock(legacy)+after)

	migrateLikeSetup(t, cfg)

	current := filepath.Join(cfg.Root, "login")
	clientKey := filepath.Join(cfg.UserSSHDir, "devenv_login_ed25519")
	for path, want := range map[string]string{
		clientKey:                                          "legacy client private\n",
		clientKey + ".pub":                                 "legacy client public\n",
		filepath.Join(current, "id_ed25519.pub"):           "legacy client public\n",
		filepath.Join(current, "known_hosts"):              "[127.0.0.1]:43117 ssh-ed25519 legacy-host\n",
		filepath.Join(current, "ssh_host_ed25519_key"):     "legacy host private\n",
		filepath.Join(current, "ssh_host_ed25519_key.pub"): "legacy host public\n",
	} {
		if got := readFile(t, path); got != want {
			t.Fatalf("%s = %q, want %q", path, got, want)
		}
	}
	for _, private := range []string{clientKey, filepath.Join(current, "ssh_host_ed25519_key")} {
		info, err := os.Stat(private)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 600", private, info.Mode().Perm())
		}
	}

	reg, err := loadRegistry(filepath.Join(current, "worktrees.json"))
	if err != nil {
		t.Fatal(err)
	}
	rec := reg.Worktrees["/repo/.git"]
	if rec == nil || rec.ID != legacyTestID || rec.Port != legacyTestPort {
		t.Fatalf("migrated record = %+v", rec)
	}
	rendered := readFile(t, filepath.Join(current, "ssh_config"))
	for _, want := range []string{
		"Host devenv-" + legacyTestID + "\n  HostName 127.0.0.1\n  Port 43117\n",
		"  IdentityFile " + clientKey + "\n",
		"  UserKnownHostsFile " + filepath.Join(current, "known_hosts") + "\n",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("ssh_config missing %q:\n%s", want, rendered)
		}
	}

	// The include is rewritten where it was; no other line moves.
	include := "# >>> devenv login >>>\nInclude " + filepath.Join(current, "ssh_config") + "\n# <<< devenv login <<<\n"
	if got := readFile(t, filepath.Join(cfg.UserSSHDir, "config")); got != before+include+after {
		t.Fatalf("~/.ssh/config after migration:\n%s", got)
	}

	// A container started before the migration still bind-mounts the legacy
	// directory and reads its keys there on a restart.
	for _, name := range []string{"ssh_host_ed25519_key", "ssh_host_ed25519_key.pub", "id_ed25519.pub", "worktrees.json", "known_hosts"} {
		if !fileExists(filepath.Join(legacy, name)) {
			t.Fatalf("migration removed %s from the legacy directory", name)
		}
	}
}

func TestMigrateLegacyStateRunsOnce(t *testing.T) {
	base := t.TempDir()
	cfg := config{Root: filepath.Join(base, "devenv"), UserSSHDir: filepath.Join(base, "ssh"), ContainerUser: "dev"}
	legacy := writeLegacyState(t, cfg, "/repo/.git")
	writeFile(t, filepath.Join(cfg.UserSSHDir, "config"), legacyIncludeBlock(legacy))
	migrateLikeSetup(t, cfg)

	// The current state moves on. The legacy copies must not come back.
	reg, err := loadRegistry(registryPath(cfg))
	if err != nil {
		t.Fatal(err)
	}
	reg.Worktrees["/other/.git"] = &worktreeRecord{ID: "other-root-d4e5f6", Port: 43118}
	if err := saveRegistry(registryPath(cfg), reg); err != nil {
		t.Fatal(err)
	}
	writeFile(t, loginKnownHostsPath(cfg), "current known hosts\n")
	userConfig := readFile(t, filepath.Join(cfg.UserSSHDir, "config"))

	migrateLikeSetup(t, cfg)

	reg, err = loadRegistry(registryPath(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if len(reg.Worktrees) != 2 || reg.Worktrees["/repo/.git"].Port != legacyTestPort {
		t.Fatalf("second run replaced the registry: %+v", reg.Worktrees)
	}
	if got := readFile(t, loginKnownHostsPath(cfg)); got != "current known hosts\n" {
		t.Fatalf("second run replaced known_hosts: %q", got)
	}
	// writeSSHConfigs adds the new worktree's alias; the include stays as it is.
	if got := readFile(t, filepath.Join(cfg.UserSSHDir, "config")); got != userConfig {
		t.Fatalf("second run changed ~/.ssh/config:\n%s", got)
	}
}

func TestLegacyIncludeIsRemovedBesideCurrentOne(t *testing.T) {
	// An earlier release run after the migration puts its block back on top.
	base := t.TempDir()
	cfg := config{Root: filepath.Join(base, "devenv"), UserSSHDir: filepath.Join(base, "ssh"), ContainerUser: "dev"}
	legacy := filepath.Join(cfg.Root, "herdr")
	rest := "Host github.com\n  User git\n"
	writeFile(t, filepath.Join(cfg.UserSSHDir, "config"), legacyIncludeBlock(legacy)+"\n"+sshIncludeBlock(cfg)+"\n"+rest)

	if err := writeSSHConfigs(cfg, &registry{Version: registryVersion}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(cfg.UserSSHDir, "config")); got != sshIncludeBlock(cfg)+"\n"+rest {
		t.Fatalf("~/.ssh/config:\n%s", got)
	}
}

func TestDeleteDataRemovesLegacyInclude(t *testing.T) {
	base := t.TempDir()
	cfg := config{Root: filepath.Join(base, "devenv"), UserSSHDir: filepath.Join(base, "ssh")}
	rest := "Host github.com\n  User git\n"
	writeFile(t, filepath.Join(cfg.UserSSHDir, "config"), legacyIncludeBlock(filepath.Join(cfg.Root, "herdr"))+"\n"+rest)

	if err := removeSSHInclude(cfg, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(cfg.UserSSHDir, "config")); got != rest {
		t.Fatalf("~/.ssh/config:\n%q", got)
	}
}

// list and attach do not migrate. Until setup or up has run they read the
// legacy registry, and ssh still follows the legacy include.
func TestAttachReadsLegacyRegistryBeforeMigration(t *testing.T) {
	testMacOS(t)
	base := t.TempDir()
	cfg := config{Root: filepath.Join(base, "devenv"), UserSSHDir: filepath.Join(base, "ssh"), ContainerUser: "dev"}
	writeLegacyState(t, cfg, "/repo/.git")
	sshLog := stubSSH(t)

	if err := attach(context.Background(), cfg, legacyTestID); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, sshLog); !strings.Contains(got, "\ndevenv-"+legacyTestID+"\n") {
		t.Fatalf("ssh args:\n%s", got)
	}
	if fileExists(registryPath(cfg)) {
		t.Fatal("attach wrote the current registry")
	}
}

func TestUpRejectsHerdrFlag(t *testing.T) {
	for _, args := range [][]string{{"--herdr"}, {"--herdr=false"}} {
		if _, err := parseUpFlags(args); err == nil || !strings.Contains(err.Error(), "herdr") {
			t.Fatalf("parseUpFlags(%q): %v", args, err)
		}
	}
	var stdout, stderr bytes.Buffer
	err := run(context.Background(), []string{"up", "--herdr"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "-herdr") || stdout.Len() != 0 {
		t.Fatalf("up --herdr: err=%v stdout=%q", err, stdout.String())
	}
}

// legacyMachine is a Mac an earlier release set up: legacy state on disk, the
// shared services up, and a running container for repo that has the legacy
// mounts. docker is a stub that fails on anything but reads.
func legacyMachine(t *testing.T) (cfg config, wt worktree, legacy, dockerLog string) {
	t.Helper()
	testMacOS(t)
	repo := mkRepo(t, t.TempDir(), "env")
	stubDir := t.TempDir()
	bin := t.TempDir()
	dockerLog = filepath.Join(stubDir, "docker.log")
	t.Setenv("DEVENV_TUNNEL_HOME", t.TempDir())
	t.Setenv("STUB_DIR", stubDir)
	t.Setenv("STUB_LOG", dockerLog)
	cfg = config{
		Root:           t.TempDir(),
		Image:          "local-dev:test",
		UserSSHDir:     t.TempDir(),
		ContainerUser:  "dev",
		Quiet:          true,
		ProxyImage:     "p",
		ProxyContainer: "c",
		ProxyPort:      "23750",
	}
	wt, err := resolveWorktree(repo)
	if err != nil {
		t.Fatal(err)
	}
	legacy = writeLegacyState(t, cfg, wt.GitDir)
	writeFile(t, filepath.Join(cfg.UserSSHDir, "config"), legacyIncludeBlock(legacy))
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(dockerStubScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeUpFixtures(t, stubDir, cfg, repo); err != nil {
		t.Fatal(err)
	}
	container := filepath.Join(stubDir, "container-ws1.json")
	legacyMounts := fmt.Sprintf(`"Mounts":[{"Type":"bind","Source":%q,"Destination":"/devenv/herdr"},{"Type":"volume","Name":"devenv-herdr-%s","Destination":"/var/lib/devenv/herdr"},`, legacy, legacyTestID)
	writeFile(t, container, strings.Replace(readFile(t, container), `"Mounts":[`, legacyMounts, 1))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return cfg, wt, legacy, dockerLog
}

// checkMigratedMachine is what holds after setup or up on legacyMachine: the
// state is migrated, and no container or volume was touched.
func checkMigratedMachine(t *testing.T, cfg config, wt worktree, legacy, dockerLog string) {
	t.Helper()
	for _, line := range strings.Split(readFile(t, dockerLog), "\n") {
		switch verb, _, _ := strings.Cut(line, " "); verb {
		case "run", "create", "start", "stop", "restart", "rm", "kill", "exec":
			t.Fatalf("a container was touched: docker %s", line)
		}
		if strings.HasPrefix(line, "volume") && !strings.HasPrefix(line, "volume inspect") {
			t.Fatalf("a volume was changed: docker %s", line)
		}
	}
	reg, err := loadRegistry(registryPath(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if rec := reg.Worktrees[wt.GitDir]; rec == nil || rec.ID != legacyTestID || rec.Port != legacyTestPort {
		t.Fatalf("migrated record = %+v", rec)
	}
	if got := readFile(t, loginHostKeyPath(cfg)); got != "legacy host private\n" {
		t.Fatalf("migrated host key = %q", got)
	}
	if got := readFile(t, loginClientKeyPath(cfg)); got != "legacy client private\n" {
		t.Fatalf("migrated client key = %q", got)
	}
	if got := readFile(t, filepath.Join(cfg.UserSSHDir, "config")); got != sshIncludeBlock(cfg) {
		t.Fatalf("~/.ssh/config after migration:\n%s", got)
	}
	if !fileExists(filepath.Join(legacy, "ssh_host_ed25519_key")) {
		t.Fatal("the directory the running container mounts lost its host key")
	}
}

func TestSetupMigratesAndLeavesRunningContainer(t *testing.T) {
	cfg, wt, legacy, dockerLog := legacyMachine(t)
	cfg.SkipBuild, cfg.NoZshrc = true, true

	var stdout, stderr bytes.Buffer
	if err := setup(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Fatalf("setup: %v\nstdout:\n%s\nstderr:\n%s\ndocker:\n%s", err, stdout.String(), stderr.String(), readFile(t, dockerLog))
	}
	checkMigratedMachine(t, cfg, wt, legacy, dockerLog)
}

// up in a worktree whose container an earlier release started: the container
// keeps its legacy mounts, and the login goes through the same alias.
func TestUpMigratesAndLeavesRunningContainer(t *testing.T) {
	cfg, wt, legacy, dockerLog := legacyMachine(t)
	sshLog := stubSSH(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(wt.CheckoutPath); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if err := up(context.Background(), cfg, &stdout, &stderr); err != nil {
		t.Fatalf("up: %v\nstdout:\n%s\nstderr:\n%s\ndocker:\n%s", err, stdout.String(), stderr.String(), readFile(t, dockerLog))
	}
	checkMigratedMachine(t, cfg, wt, legacy, dockerLog)
	want := strings.Join([]string{"-t", "-F", filepath.Join(cfg.UserSSHDir, "config"), "devenv-" + legacyTestID, `cd -- "/workspace" && exec "${SHELL:-/bin/bash}" -l`}, "\n")
	if got := strings.TrimSpace(readFile(t, sshLog)); got != want {
		t.Fatalf("ssh args =\n%s\nwant\n%s", got, want)
	}
}

func TestRemoveLegacyVolumes(t *testing.T) {
	bin := t.TempDir()
	log := filepath.Join(t.TempDir(), "docker.log")
	stub := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\nif [ \"$2\" = ls ]; then echo devenv-herdr-a; echo devenv-herdr-b; fi\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := removeLegacyVolumes(context.Background(), config{Root: "/Users/me/.devenv"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	want := "volume ls -q --filter label=" + labelManaged + "=true --filter label=" + labelRole + "=herdr --filter label=" + labelRoot + "=/Users/me/.devenv\n" +
		"volume rm devenv-herdr-a devenv-herdr-b\n"
	if got := readFile(t, log); got != want {
		t.Fatalf("docker calls:\n%s\nwant:\n%s", got, want)
	}
}

// stubSSH puts an ssh on PATH that records its arguments, one per line after
// a blank first line, and returns the record's path.
func stubSSH(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "ssh-args")
	stub := "#!/bin/sh\nprintf '\\n' > " + log + "\nprintf '%s\\n' \"$@\" >> " + log + "\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

// Opt in where an SSH daemon can run, as TestTunnelMetadataThroughSSHSession
// does. The daemon stands for a container an earlier release started: it has
// the legacy host key and authorizes the legacy client key. After the
// migration the same alias must reach it with strict host key checking.
func TestMigratedAliasThroughSSH(t *testing.T) {
	if os.Getenv("DEVENV_TEST_SSH") != "1" {
		t.Skip("set DEVENV_TEST_SSH=1 to exercise an actual local SSH session")
	}
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		sshd = "/usr/sbin/sshd"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	cfg := config{Root: filepath.Join(base, "devenv"), UserSSHDir: filepath.Join(base, "ssh"), ContainerUser: current.Username}
	legacy := filepath.Join(cfg.Root, "herdr")
	hostKey := filepath.Join(legacy, "ssh_host_ed25519_key")
	clientKey := filepath.Join(cfg.UserSSHDir, "devenv_herdr_ed25519")
	for _, key := range []string{hostKey, clientKey} {
		mkdir(t, filepath.Dir(key))
		if err := sshKeygen(key); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	reg := &registry{Version: registryVersion, Worktrees: map[string]*worktreeRecord{
		"/repo/.git": {ID: legacyTestID, Port: port, WorktreePath: "/repo", GitCommonDir: "/repo/.git"},
	}}
	if err := saveRegistry(filepath.Join(legacy, "worktrees.json"), reg); err != nil {
		t.Fatal(err)
	}
	legacyKnownHosts := filepath.Join(legacy, "known_hosts")
	writeFile(t, filepath.Join(legacy, "ssh_config"), renderSSHConfig(current.Username, clientKey, legacyKnownHosts, reg.sortedRecords()))
	userConfig := filepath.Join(cfg.UserSSHDir, "config")
	writeFile(t, userConfig, legacyIncludeBlock(legacy))

	daemonConfig := filepath.Join(base, "sshd_config")
	writeFile(t, daemonConfig, fmt.Sprintf("ListenAddress 127.0.0.1\nPort %d\nHostKey %s\nAuthorizedKeysFile %s.pub\nPidFile %s\nStrictModes no\nUsePAM no\nPubkeyAuthentication yes\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nAllowUsers %s\n",
		port, hostKey, clientKey, filepath.Join(base, "sshd.pid"), current.Username))
	if err := os.Chmod(daemonConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	daemon := exec.CommandContext(ctx, sshd, "-D", "-e", "-f", daemonConfig)
	daemon.Stderr = &logs
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { daemon.Process.Kill(); daemon.Wait() }()

	alias := containerName(legacyTestID)
	connect := func(options ...string) error {
		args := append([]string{"-F", userConfig, "-o", "BatchMode=yes", "-o", "ConnectTimeout=3"}, options...)
		out, err := exec.CommandContext(ctx, "ssh", append(args, alias, "true")...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%w: %s", err, out)
		}
		return nil
	}
	// Before the migration: the first answer records the host key, as
	// waitForSSH did when the container was created.
	for err = connect(); err != nil; err = connect() {
		select {
		case <-ctx.Done():
			t.Fatalf("legacy alias never answered: %v\nsshd:\n%s", err, logs.String())
		case <-time.After(100 * time.Millisecond):
		}
	}

	migrateLikeSetup(t, cfg)

	if err := connect("-o", "StrictHostKeyChecking=yes"); err != nil {
		t.Fatalf("migrated alias: %v\nsshd:\n%s", err, logs.String())
	}
	resolved, err := exec.CommandContext(ctx, "ssh", "-F", userConfig, "-G", alias).Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("port %d\n", port),
		"identityfile " + loginClientKeyPath(cfg) + "\n",
		"userknownhostsfile " + loginKnownHostsPath(cfg) + "\n",
	} {
		if !strings.Contains(string(resolved), want) {
			t.Fatalf("ssh -G %s missing %q:\n%s", alias, want, resolved)
		}
	}
	if strings.Contains(string(resolved), "herdr") {
		t.Fatalf("ssh -G %s still names a legacy path:\n%s", alias, resolved)
	}
}
