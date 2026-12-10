package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestUpReleasesTunnelLockBeforeSSH(t *testing.T) {
	testMacOS(t)
	repo := mkRepo(t, t.TempDir(), "env")
	root := t.TempDir()
	tunnelDir := t.TempDir()
	bin := t.TempDir()
	stubDir := t.TempDir()
	sshDir := t.TempDir()
	result := filepath.Join(stubDir, "lock-result")

	t.Setenv("DEVENV_TUNNEL_HOME", tunnelDir)
	home, err := tunnelHome()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TUNNEL_LOCK", filepath.Join(home, "tunnels.lock"))
	t.Setenv("LOCK_RESULT", result)
	t.Setenv("STUB_DIR", stubDir)
	t.Setenv("STUB_LOG", filepath.Join(stubDir, "docker.log"))

	cfg := config{
		Root:           root,
		Image:          "local-dev:test",
		UserSSHDir:     sshDir,
		ContainerUser:  "dev",
		Quiet:          true,
		ProxyImage:     "p",
		ProxyContainer: "c",
		ProxyPort:      "23750",
	}
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(dockerStubScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := buildLockSSH(t, bin); err != nil {
		t.Fatal(err)
	}
	if err := writeUpFixtures(t, stubDir, cfg, repo); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	err = up(context.Background(), cfg, &stdout, &stderr)
	if err != nil {
		log, _ := os.ReadFile(os.Getenv("STUB_LOG"))
		t.Fatalf("up: %v\nstdout:\n%s\nstderr:\n%s\ndocker:\n%s", err, stdout.String(), stderr.String(), log)
	}
	got, err := os.ReadFile(result)
	if err != nil {
		t.Fatalf("ssh did not record the lock: %v", err)
	}
	if strings.TrimSpace(string(got)) != "acquired" {
		t.Fatalf("lock result %q", got)
	}
}

func TestRunSSHLoginInterruptStaysWithClient(t *testing.T) {
	if err := syscall.Setpgid(0, 0); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	src := filepath.Join(t.TempDir(), "ssh.c")
	if err := os.WriteFile(src, []byte(sshSignalStub), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("cc", "-o", filepath.Join(bin, "ssh"), src)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("cc: %v: %s", err, out)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := runSSHLogin(context.Background(), []string{"ssh", "devenv-env-root-a1b2c3"}); err != nil {
		t.Fatal(err)
	}
}

// The stub is exec'd as ssh. It fails if it inherited SIG_IGN, then signals
// the process group and exits 0. runSSHLogin must return nil.
const sshSignalStub = `#include <signal.h>
#include <unistd.h>
int main(void) {
	struct sigaction current;
	if (sigaction(SIGINT, 0, &current) != 0) {
		return 4;
	}
	if (current.sa_handler == SIG_IGN) {
		return 3;
	}
	signal(SIGINT, SIG_IGN);
	if (kill(0, SIGINT) != 0) {
		return 5;
	}
	/* Stay in cmd.Run until the parent has caught SIGINT. */
	usleep(200000);
	return 0;
}
`

func buildLockSSH(t *testing.T, bin string) error {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module lockssh\n\ngo 1.22\n"), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(lockSSHSource), 0o644); err != nil {
		return err
	}
	cmd := exec.Command("go", "build", "-o", filepath.Join(bin, "ssh"), ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("build lock ssh: %w: %s", err, out)
	}
	return nil
}

func writeUpFixtures(t *testing.T, stubDir string, cfg config, repo string) error {
	t.Helper()
	wt, err := resolveWorktree(repo)
	if err != nil {
		return err
	}
	version := "v1.2.3"
	spec := daggerSpec(daggerEngineArgs(cfg, version))
	image := fmt.Sprintf("{\"%s\":\"%s\",\"%s\":\"%s\"}\n", engineLabel, engineVersion, daggerLabel, version)
	if err := os.WriteFile(filepath.Join(stubDir, "image.json"), []byte(image), 0o644); err != nil {
		return err
	}
	network := fmt.Sprintf(`[{"Labels":{%s}}]`, labelJSON(cfg.Root, "docker-cache-network"))
	if err := os.WriteFile(filepath.Join(stubDir, "network.json"), []byte(network), 0o644); err != nil {
		return err
	}
	prefix := cachePrefix(cfg)
	for _, role := range []string{"image-mirror", "build-cache", daggerEngineRole} {
		name := prefix + "-" + role
		body := fmt.Sprintf(`[{"Labels":{%s}}]`, labelJSON(cfg.Root, role))
		if err := os.WriteFile(filepath.Join(stubDir, "volume-"+name+".json"), []byte(body), 0o644); err != nil {
			return err
		}
	}
	net := cacheNetwork(cfg)
	if err := os.WriteFile(filepath.Join(stubDir, "container-"+prefix+"-image-mirror.json"), []byte(registryInspect(cfg, true, net)), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stubDir, "container-"+prefix+"-build-cache.json"), []byte(registryInspect(cfg, false, net)), 0o644); err != nil {
		return err
	}
	dagger := fmt.Sprintf(`[{"State":{"Running":true,"Health":{"Status":"healthy"}},"Config":{"Labels":{%s,"%s":"%s","%s":"%s"}}}]`,
		labelJSON(cfg.Root, daggerEngineRole), daggerLabel, version, daggerSpecLabel, spec)
	if err := os.WriteFile(filepath.Join(stubDir, "container-"+daggerEngineName(cfg)+".json"), []byte(dagger), 0o644); err != nil {
		return err
	}
	workspace := fmt.Sprintf(`[{"State":{"Running":true,"StartedAt":"2026-12-03T12:00:00Z"},"Config":{"Labels":{%s,"%s":"%s","%s":"%s","%s":"%s","%s":"env-root-a1b2c3"},"Env":[]},"Mounts":[{"Type":"bind","Source":%q,"Destination":"/workspace"}]}]`,
		labelJSON(cfg.Root, "workspace"), labelWorktreeGitDir, wt.GitDir, engineLabel, engineVersion, daggerWorkspaceLabel, version, labelMachineID, wt.RepoRoot)
	return os.WriteFile(filepath.Join(stubDir, "container-ws1.json"), []byte(workspace), 0o644)
}

func labelJSON(root, role string) string {
	return fmt.Sprintf("%q:%q,%q:%q,%q:%q", labelManaged, "true", labelRoot, root, labelRole, role)
}

func registryInspect(cfg config, mirror bool, network string) string {
	role, alias := "build-cache", "devenv-cache"
	env := ""
	if mirror {
		role, alias = "image-mirror", "devenv-mirror"
		env = `"REGISTRY_PROXY_REMOTEURL=https://registry-1.docker.io"`
	}
	name := cachePrefix(cfg) + "-" + role
	return fmt.Sprintf(`[{"Config":{"Image":%q,"Labels":{%s},"Env":[%s]},"Mounts":[{"Type":"volume","Name":%q,"Destination":"/var/lib/registry"}],"NetworkSettings":{"Networks":{%q:{"Aliases":[%q]}}},"State":{"Running":true,"Health":{"Status":"healthy"}}}]`,
		registryImage, labelJSON(cfg.Root, role), env, name, network, alias)
}

const dockerStubScript = `#!/bin/sh
printf '%s\n' "$*" >> "$STUB_LOG"
last=
for arg in "$@"; do
  last=$arg
done
case "$1" in
  version) exit 0 ;;
  image) cat "$STUB_DIR/image.json"; exit 0 ;;
  network) cat "$STUB_DIR/network.json"; exit 0 ;;
  volume)
    if [ -f "$STUB_DIR/volume-$last.json" ]; then
      cat "$STUB_DIR/volume-$last.json"
      exit 0
    fi
    echo "Error: no such volume: $last" >&2
    exit 1
    ;;
  container)
    if [ -f "$STUB_DIR/container-$last.json" ]; then
      cat "$STUB_DIR/container-$last.json"
      exit 0
    fi
    echo "Error: No such container: $last" >&2
    exit 1
    ;;
  ps)
    case "$*" in
      *role=workspace*) echo ws1 ;;
    esac
    exit 0
    ;;
  *)
    echo "unexpected docker $*" >&2
    exit 1
    ;;
esac
`

const lockSSHSource = `package main

import (
	"os"
	"syscall"
)

func main() {
	f, err := os.OpenFile(os.Getenv("TUNNEL_LOCK"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(3)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(2)
	}
	if err := os.WriteFile(os.Getenv("LOCK_RESULT"), []byte("acquired\n"), 0o644); err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(4)
	}
}
`
