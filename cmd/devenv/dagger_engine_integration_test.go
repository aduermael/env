package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The lines of dev-entrypoint that record the shared engine for the wrapper.
func entrypointDaggerSection(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../dev.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	const start = "rm -f /run/devenv/dagger-engine\n"
	_, rest, ok := strings.Cut(string(data), start)
	if !ok {
		t.Fatal("entrypoint does not reset the shared engine file")
	}
	body, _, ok := strings.Cut(rest, "workspace_env_names=(")
	if !ok {
		t.Fatal("entrypoint section end missing")
	}
	return start + body
}

// Starts the production engine for a temporary root, then runs the pinned CLI
// behind the production wrapper in separate containers that share nothing but
// the root's network. Uses only uniquely named resources and no bind mounts.
func TestSharedDaggerEngine(t *testing.T) {
	if os.Getenv("DEVENV_TEST_DAGGER") != "1" {
		t.Skip("set DEVENV_TEST_DAGGER=1 to exercise the shared Dagger engine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	run := func(args ...string) string {
		t.Helper()
		out, err := dockerOutput(ctx, args...)
		if err != nil {
			t.Fatalf("docker %v: %v", args, err)
		}
		return strings.TrimSpace(out)
	}
	data, err := os.ReadFile("../../dev.Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	pin := regexp.MustCompile(`(?m)^ARG DAGGER_CLI_VERSION=(\S+)$`).FindStringSubmatch(string(data))
	if len(pin) != 2 {
		t.Fatal("dev.Dockerfile does not pin DAGGER_CLI_VERSION")
	}
	version := pin[1]
	dir := t.TempDir()
	cfg := config{Root: dir, Image: "fixture", DaggerVersion: version}
	if err := os.MkdirAll(filepath.Join(cfg.Root, "run"), 0700); err != nil {
		t.Fatal(err)
	}
	engine := daggerEngineName(cfg)
	t.Cleanup(func() {
		dockerOutput(context.Background(), "rm", "-f", engine)
		if err := removeDockerCacheResources(context.Background(), cfg, true); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	if err := ensureDaggerEngine(ctx, cfg, true, os.Stdout, os.Stderr); err != nil {
		t.Fatal(err)
	}
	first := run("inspect", engine, "--format", "{{.Id}}")
	for _, replace := range []bool{false, true} {
		if err := ensureDaggerEngine(ctx, cfg, replace, os.Stdout, os.Stderr); err != nil {
			t.Fatalf("idempotent engine startup: %v", err)
		}
	}
	if run("inspect", engine, "--format", "{{.Id}}") != first {
		t.Fatal("an unchanged engine was replaced")
	}
	want := "true always volume " + engine + " " + daggerStatePath + " {}"
	if got := run("inspect", engine, "--format", "{{.HostConfig.Privileged}} {{.HostConfig.RestartPolicy.Name}}{{range .Mounts}} {{.Type}} {{.Name}} {{.Destination}}{{end}} {{json .HostConfig.PortBindings}}"); got != want {
		t.Fatalf("engine container: %q, want %q", got, want)
	}
	// Dagger is very slow when its state directory is itself an overlay mount.
	if fs := run("exec", engine, "stat", "-f", "-c", "%T", daggerStatePath); fs == "" || strings.Contains(fs, "overlay") {
		t.Fatalf("engine state is on %q, not on a volume", fs)
	}
	// A second engine cannot be created on the same state volume.
	if _, err := dockerOutput(ctx, daggerEngineArgs(cfg, version)...); err == nil {
		t.Fatal("a second engine started on the same volume")
	}

	suffix, err := randomSuffix(12)
	if err != nil {
		t.Fatal(err)
	}
	// The pinned CLI comes from the engine image of the same release. The
	// fixture has no Docker CLI or socket: it cannot start an engine itself.
	fixture := "devenv-dagger-test:" + suffix
	wrapper, err := os.ReadFile("../../runtime/dagger")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dagger"), wrapper, 0755); err != nil {
		t.Fatal(err)
	}
	dockerfile := "FROM debian:bookworm-slim\nCOPY --from=" + daggerEngineImage(version) + " /usr/local/bin/dagger /usr/local/libexec/dagger\nCOPY --chmod=0755 dagger /usr/local/bin/dagger\nWORKDIR /work\n"
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0600); err != nil {
		t.Fatal(err)
	}
	run("build", "-q", "-t", fixture, dir)
	t.Cleanup(func() { dockerOutput(context.Background(), "image", "rm", fixture) })
	workspace := func(letter, release string) string {
		t.Helper()
		name := "devenv-dagger-" + letter + "-" + suffix
		t.Cleanup(func() { dockerOutput(context.Background(), "rm", "-f", name) })
		args := []string{"run", "-d", "--name", name, "--network", cacheNetwork(cfg)}
		for _, value := range daggerEnvironment(release) {
			args = append(args, "-e", value)
		}
		run(append(args, fixture, "bash", "-euc", "mkdir -p /run/devenv\n"+entrypointDaggerSection(t)+"exec sleep infinity")...)
		// Without the file the wrapper is the plain CLI: wait for the entrypoint lines.
		for attempt := 0; ; attempt++ {
			if _, err := dockerOutput(ctx, "exec", name, "test", "-s", "/run/devenv/dagger-engine"); err == nil {
				break
			}
			if attempt == 50 {
				t.Fatalf("%s did not record the shared engine", name)
			}
			time.Sleep(100 * time.Millisecond)
		}
		return name
	}
	// env -i: the engine is found without any export in the calling shell.
	dagger := func(name string, env []string, script string, flags ...string) (string, error) {
		args := append([]string{"exec", name, "env", "-i", "PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/tmp", "DEVENV_DAGGER_WAIT=5"}, env...)
		args = append(append(args, "dagger", "--progress=plain"), flags...)
		out, err := dockerOutput(ctx, append(args, "-c", script)...)
		return strings.TrimSpace(out), err
	}
	mustDagger := func(name string, env []string, script string) string {
		t.Helper()
		out, err := dagger(name, env, script)
		if err != nil {
			t.Fatalf("dagger in %s: %v", name, err)
		}
		return out
	}
	measure := func(label, name, script string) string {
		t.Helper()
		start := time.Now()
		out := mustDagger(name, nil, script)
		t.Logf("%s: %s", label, time.Since(start))
		return out
	}
	checkBudget := func(name string) {
		t.Helper()
		out := run("exec", name, "sh", "-ec", `printf '%s\n' '{ engine { localCache { maxUsedSpace reservedSpace minFreeSpace } } }' | dagger --progress=plain api query`)
		var result struct {
			Engine struct {
				LocalCache struct {
					MaxUsedSpace  int64
					ReservedSpace int64
					MinFreeSpace  int64
				}
			}
		}
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatalf("read engine budget: %v\n%s", err, out)
		}
		budget := result.Engine.LocalCache
		if budget.MaxUsedSpace != 100<<30 || budget.ReservedSpace != 20<<30 || budget.MinFreeSpace != 50<<30 {
			t.Fatalf("engine did not apply devenv's cache budget: %+v", budget)
		}
	}
	// The first run fills a named cache volume and prints a value that only a
	// fresh execution can produce.
	const cache = "container | from alpine:3.22 | with-mounted-cache /cache $(cache-volume devenv-proof)"
	work := cache + ` | with-exec -- sh -c "test -f /cache/token || cat /proc/sys/kernel/random/uuid > /cache/token; cat /cache/token; cat /proc/sys/kernel/random/uuid" | stdout`
	read := cache + ` | with-exec -- cat /cache/token | stdout`

	a, b := workspace("a", version), workspace("b", version)
	checkBudget(a)
	warm := measure("initial request (empty engine cache)", a, work)
	token, _, ok := strings.Cut(warm, "\n")
	if !ok || len(token) != 36 {
		t.Fatalf("first run output: %q", warm)
	}
	// B never ran this. The same output means its step came from the engine's
	// cache instead of running again.
	if got := measure("unchanged repeat in another workspace", b, work); got != warm {
		t.Fatalf("second workspace ran the step again: %q, first %q", got, warm)
	}
	// A step B does have to run finds what A left in the named cache volume.
	if got := measure("changed execution using the download cache", b, read); got != token {
		t.Fatalf("second workspace got another cache volume: %q, want %q", got, token)
	}
	// A hook that pins this release as an engine image lands on the same engine.
	image := daggerEngineImage(version)
	if got := mustDagger(b, []string{"DAGGER_ENGINE=image+docker://" + image}, work); got != warm {
		t.Fatalf("pinned engine image did not use the shared engine: %q", got)
	}
	if got, err := dagger(b, nil, work, "--engine=image+docker://"+image); err != nil || got != warm {
		t.Fatalf("--engine with the pinned image did not use the shared engine: %q %v", got, err)
	}
	refused := func(name string, env, flags []string, reasons ...string) {
		t.Helper()
		started := time.Now()
		out, err := dagger(name, env, read, flags...)
		if err == nil {
			t.Fatalf("dagger ran in %s: %q", name, out)
		}
		for _, reason := range reasons {
			if !strings.Contains(err.Error(), reason) {
				t.Fatalf("error does not say %q: %v", reason, err)
			}
		}
		if waited := time.Since(started); waited > time.Minute {
			t.Fatalf("refusal took %s", waited)
		}
	}
	// Another release is refused: the fixture could not start it, and must not try.
	other := "image+docker://" + daggerEngineRepository + ":v0.0.1"
	refused(b, []string{"DAGGER_ENGINE=" + other}, nil, "second engine", image)
	refused(b, nil, []string{"--engine=" + other}, "second engine", image)
	// A workspace whose CLI is another release than the engine stops with the reason.
	c := workspace("c", "v0.0.1")
	refused(c, nil, nil, "another release", "second engine", "dev down")

	// The state outlives the engine container, as after down --all or a
	// release change, and is opened by one engine at a time.
	if err := stopAndRemoveContainer(ctx, engine); err != nil {
		t.Fatal(err)
	}
	refused(a, nil, nil, "did not answer", "private engine is not started")
	refused(a, nil, []string{"--engine=image+docker://" + image}, "did not answer")
	if err := ensureDaggerEngine(ctx, cfg, false, os.Stdout, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if run("inspect", engine, "--format", "{{.Id}}") == first {
		t.Fatal("engine container was not recreated")
	}
	if got := mustDagger(a, nil, work); got != warm {
		t.Fatalf("engine lost its cache when recreated: %q, want %q", got, warm)
	}
	checkBudget(a)
	// A configuration upgrade must replace the container, retain its state,
	// and leave a running engine alone until the user explicitly runs setup.
	olderBudget := slices.Clone(daggerEngineArgs(cfg, version))
	for i, arg := range olderBudget {
		if arg == daggerEngineConfig {
			olderBudget[i] = `{"gc":{"maxUsedSpace":"80GB","reservedSpace":"10GB","minFreeSpace":"40GB"}}`
		}
		if strings.HasPrefix(arg, daggerSpecLabel+"=") {
			olderBudget[i] = daggerSpecLabel + "=older-budget"
		}
	}
	startOlder := func() string {
		t.Helper()
		if err := stopAndRemoveContainer(ctx, engine); err != nil {
			t.Fatal(err)
		}
		run(olderBudget...)
		if err := waitForHealthy(ctx, "Dagger engine", engine, daggerReadyTimeout); err != nil {
			t.Fatal(err)
		}
		return run("inspect", engine, "--format", "{{.Id}}")
	}
	old := startOlder()
	var notices bytes.Buffer
	if err := ensureDaggerEngine(ctx, cfg, false, os.Stdout, &notices); err != nil {
		t.Fatal(err)
	}
	if run("inspect", engine, "--format", "{{.Id}}") != old || !strings.Contains(notices.String(), "devenv setup --skip-build") {
		t.Fatalf("up must keep the running engine and explain how to update it: %s", notices.String())
	}
	if err := ensureDaggerEngine(ctx, cfg, true, os.Stdout, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if run("inspect", engine, "--format", "{{.Id}}") == old {
		t.Fatal("setup did not replace the outdated engine")
	}
	checkBudget(a)
	if got := measure("unchanged request after budget upgrade", a, work); got != warm {
		t.Fatalf("budget upgrade lost completed steps: %q, want %q", got, warm)
	}
	if got := mustDagger(b, nil, read); got != token {
		t.Fatalf("budget upgrade lost the download cache: %q, want %q", got, token)
	}
	// An already stopped engine has no live sessions to disrupt. up repairs
	// its configuration before restarting it on the same state volume.
	old = startOlder()
	run("stop", "--time", "45", engine)
	if err := ensureDaggerEngine(ctx, cfg, false, os.Stdout, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if run("inspect", engine, "--format", "{{.Id}}") == old {
		t.Fatal("up restarted a stopped engine with an outdated budget")
	}
	checkBudget(a)
	if got := mustDagger(a, nil, work); got != warm {
		t.Fatalf("stopped engine upgrade lost its cache: %q, want %q", got, warm)
	}
	if engines := strings.Fields(run("ps", "-aq", "--filter", "label="+labelRole+"="+daggerEngineRole, "--filter", "label="+labelRoot+"="+cfg.Root)); len(engines) != 1 {
		t.Fatalf("engines for this root: %v", engines)
	}
	if stale, err := staleDaggerWorkspaces(ctx, cfg, version); err != nil || len(stale) != 0 {
		t.Fatalf("fixtures are not workspaces: %v %v", stale, err)
	}
	fmt.Fprintln(os.Stdout, "Shared engine, cross-workspace cache reuse, release mismatch, and state persistence verified.")
}
