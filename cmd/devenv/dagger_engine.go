// One Dagger engine serves every workspace of a devenv root. Workspaces keep
// their private Docker daemon; only the Dagger runner is shared, so its
// BuildKit cache, module cache and cache volumes are downloaded once.
//
// Sharing removes isolation between worktrees: cached layers and named cache
// volumes are visible to all of them, and an engine restart or a full disk
// stops Dagger everywhere at once.
package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// The workspace image names the Dagger CLI release it installs. The image
	// chooses only the version: the engine repository is fixed here.
	daggerLabel     = "com.aduermael.env.devenv.dagger"
	daggerSpecLabel = "com.aduermael.env.devenv.dagger-spec"
	// A workspace records the engine release devenv pointed it at. The key
	// differs from the image's label, which every container inherits.
	daggerWorkspaceLabel   = "com.aduermael.env.devenv.shared-dagger"
	daggerEngineRepository = "registry.dagger.io/engine"
	daggerEngineRole       = "dagger-engine"
	daggerEngineAlias      = "devenv-dagger"
	daggerEnginePort       = "1234"
	daggerStatePath        = "/var/lib/dagger"
	daggerReadyTimeout     = 3 * time.Minute
	// Absolute budgets avoid asking a large, shared VM disk to keep 20% free
	// by continuously evicting Dagger's much smaller cache. Every workspace
	// shares this cache, so the maximum leaves room for all their cache volumes
	// and layers. The free-space target still bounds it on smaller disks.
	daggerEngineConfig = `{"gc":{"maxUsedSpace":"250GB","reservedSpace":"20GB","minFreeSpace":"50GB"}}`
)

// Exactly three numeric parts keep the alias below unambiguous. The CLI reads
// DAGGER_ENGINE from v1 on; an older one would ignore the shared engine and
// start its own.
var daggerVersionPattern = regexp.MustCompile(`^v([1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9a-z]+(\.[0-9a-z]+)*)?$`)

func daggerEngineImage(version string) string { return daggerEngineRepository + ":" + version }
func daggerEngineName(cfg config) string      { return cachePrefix(cfg) + "-" + daggerEngineRole }

// The address carries the release, so a CLI can only resolve an engine of its
// own release. A workspace whose CLI no longer matches fails to resolve it
// instead of working against another release, which Dagger itself allows.
func daggerEngineHost(version string) string {
	return daggerEngineAlias + "-" + strings.ReplaceAll(version, ".", "-")
}

func daggerEngineAddress(version string) string {
	return "tcp://" + daggerEngineHost(version) + ":" + daggerEnginePort
}

// container:// engines are out of reach: every workspace has its own Docker
// socket. The entrypoint hands these values to each session and to the dagger
// wrapper.
func daggerEnvironment(version string) []string {
	return []string{"DAGGER_ENGINE=" + daggerEngineAddress(version), "DEVENV_DAGGER_ENGINE_IMAGE=" + daggerEngineImage(version)}
}

// The engine runs as Dagger starts its own: privileged, always restarted, its
// state on one volume. That volume belongs to this single container; two
// engines on one state directory corrupt it. tcp:// has no authentication, so
// the port is not published: it is reachable from the root's cache network,
// which includes containers started inside a workspace.
func daggerEngineArgs(cfg config, version string) []string {
	name := daggerEngineName(cfg)
	options := []string{"run", "-d", "--name", name, "--restart", "always", "--privileged",
		"--label", labelManaged + "=true", "--label", labelRoot + "=" + cfg.Root, "--label", labelRole + "=" + daggerEngineRole,
		"--label", daggerLabel + "=" + version,
		"--network", cacheNetwork(cfg), "--network-alias", daggerEngineAlias, "--network-alias", daggerEngineHost(version),
		"--mount", "type=volume,source=" + name + ",target=" + daggerStatePath,
		"--entrypoint", "sh",
		"--health-cmd", "buildctl dial-stdio --timeout 2",
		"--health-interval", "5s", "--health-timeout", "5s", "--health-retries", "6", "--health-start-period", "60s"}
	// Generate config inside the container before the upstream entrypoint reads
	// it. No host file or additional volume is needed, and the config participates
	// in the spec below so setup applies budget changes to existing engines.
	command := []string{daggerEngineImage(version), "-ec", `mkdir -p /etc/dagger
printf '%s\n' "$1" > /etc/dagger/engine.json
shift
exec dagger-entrypoint.sh "$@"`, "devenv-dagger", daggerEngineConfig,
		"--addr", "unix:///run/dagger/engine.sock", "--addr", "tcp://0.0.0.0:" + daggerEnginePort}
	spec := sha256.Sum256([]byte(strings.Join(append(append([]string{}, options...), command...), "\x00")))
	options = append(options, "--label", fmt.Sprintf("%s=%x", daggerSpecLabel, spec[:8]))
	return append(options, command...)
}

func daggerSpec(args []string) string {
	for i, arg := range args {
		if value, ok := strings.CutPrefix(arg, daggerSpecLabel+"="); ok && i > 0 && args[i-1] == "--label" {
			return value
		}
	}
	return ""
}

// setup moves the engine to the image's release and configuration. up repairs
// a stopped engine of the same release, but leaves running engines alone:
// replacing one ends every session, and images must not take it from each other.
func ensureDaggerEngine(ctx context.Context, cfg config, replace bool, stdout, stderr io.Writer) error {
	version := cfg.DaggerVersion
	if !daggerVersionPattern.MatchString(version) {
		return fmt.Errorf("unsupported Dagger release %q", version)
	}
	unlock, err := lockFile(filepath.Join(cfg.Root, "run", "docker-caches.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	if err := ensureCacheNetwork(ctx, cfg); err != nil {
		return err
	}
	name := daggerEngineName(cfg)
	if err := ensureDockerVolume(ctx, cfg, name, daggerEngineRole); err != nil {
		return err
	}
	args := daggerEngineArgs(cfg, version)
	info, exists, err := inspectContainer(ctx, name)
	if err != nil {
		return err
	}
	if exists && !ownedDockerResource(info.Config.Labels, cfg, daggerEngineRole) {
		return fmt.Errorf("container %s is not owned by this devenv root", name)
	}
	running := info.Config.Labels[daggerLabel]
	current := exists && info.Config.Labels[daggerSpecLabel] == daggerSpec(args)
	if exists && !current && !replace && running != version {
		notice(stderr, "the shared Dagger engine runs %s, but image %s installs Dagger %s; dagger stops with an error in workspaces of this image", daggerEngineImage(running), cfg.Image, version)
		notice(stderr, "move the engine with: devenv setup --skip-build (workspaces on %s must then be recreated)", running)
		return nil
	}
	if exists && !current && !replace && info.State.Running {
		notice(stderr, "the shared Dagger engine has an older configuration; apply it with devenv setup --skip-build when no Dagger checks are running")
		return waitForHealthy(ctx, "Dagger engine", name, daggerReadyTimeout)
	}
	// Fetch the image while the old engine still serves: a failed download
	// must not leave the machine without an engine.
	if !exists || !current {
		if err := pullIfMissing(ctx, cfg, daggerEngineImage(version), stdout, stderr); err != nil {
			return err
		}
	}
	if exists && !current {
		status(cfg, stdout, "replace: shared Dagger engine %s", daggerEngineImage(running))
		// The old engine has exited before the new one opens the volume.
		if err := stopAndRemoveContainer(ctx, name); err != nil {
			return err
		}
		exists = false
	}
	if !exists {
		status(cfg, stdout, "start: shared Dagger engine %s", daggerEngineImage(version))
		if _, err := dockerOutput(ctx, args...); err != nil {
			return fmt.Errorf("start shared Dagger engine: %w", err)
		}
	} else if !info.State.Running {
		if _, err := dockerOutput(ctx, "start", name); err != nil {
			return err
		}
	}
	if err := waitForHealthy(ctx, "Dagger engine", name, daggerReadyTimeout); err != nil {
		return err
	}
	if !replace {
		return nil
	}
	stale, err := staleDaggerWorkspaces(ctx, cfg, version)
	if err != nil {
		return err
	}
	if len(stale) > 0 {
		notice(stderr, "these running workspaces predate the shared Dagger engine %s; recreate each with devenv down, then devenv up: %s", daggerEngineImage(version), strings.Join(stale, ", "))
	}
	return nil
}

func pullIfMissing(ctx context.Context, cfg config, image string, stdout, stderr io.Writer) error {
	if _, err := dockerOutput(ctx, "image", "inspect", image, "--format", "{{.Id}}"); err == nil {
		return nil
	}
	status(cfg, stdout, "pull: %s", image)
	if err := dockerRun(ctx, stdoutFor(cfg, stdout), stderrFor(cfg, stderr), "pull", image); err != nil {
		return fmt.Errorf("pull %s: %w", image, err)
	}
	return nil
}

// Running workspaces keep the image they started with. One with another
// Dagger release gets an error from its dagger wrapper; one from before the
// shared engine still starts a private engine.
func staleDaggerWorkspaces(ctx context.Context, cfg config, version string) ([]string, error) {
	out, err := dockerOutput(ctx, "ps",
		"--filter", "label="+labelManaged+"=true", "--filter", "label="+labelRole+"=workspace", "--filter", "label="+labelRoot+"="+cfg.Root,
		"--format", `{{.Names}} {{.Label "`+daggerWorkspaceLabel+`"}}`)
	if err != nil {
		return nil, fmt.Errorf("list workspaces: %w", err)
	}
	var stale []string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && (len(fields) < 2 || fields[1] != version) {
			stale = append(stale, fields[0])
		}
	}
	return stale, nil
}
