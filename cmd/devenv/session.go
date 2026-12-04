package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// sshExit is an SSH client's own status. main exits with that code and does
// not add an "error:" line; the client already wrote to the terminal.
type sshExit struct{ code int }

func (e sshExit) Error() string { return fmt.Sprintf("ssh exited %d", e.code) }

// exitCode maps a run error to a process status. SSH exits stay silent.
func exitCode(err error) (code int, silent bool) {
	if err == nil {
		return 0, true
	}
	var status sshExit
	if errors.As(err, &status) {
		return status.code, true
	}
	return 1, false
}

// sshLoginArgs is the interactive login used by default up and by attach.
// Use the recorded checkout, so attach works from any host directory and with
// existing containers. A remote command needs an explicit PTY for the shell.
func sshLoginArgs(cfg config, rec worktreeRecord) []string {
	dir := containerWorkspace
	if rec.WorktreePath != "" && rec.WorktreePath != filepath.Dir(rec.GitCommonDir) {
		// resolveWorktree only accepts linked checkouts at <repo>/worktrees/<name>.
		dir = (worktree{Name: filepath.Base(rec.WorktreePath)}).PaneDir()
	}
	return []string{"ssh", "-t", "-F", userSSHConfigPath(cfg), containerName(rec.ID), sshLoginCommand(dir)}
}

func sshLoginCommand(dir string) string {
	return `cd -- "` + shellDoubleQuoteContent(dir) + `" && exec "${SHELL:-/bin/bash}" -l`
}

// sessionPlan is what up does once the container is ready.
// Herdr registers and does not log in. Otherwise the only command is the SSH login.
func sessionPlan(cfg config, rec worktreeRecord) (login []string, register bool) {
	if cfg.Herdr {
		return nil, true
	}
	return sshLoginArgs(cfg, rec), false
}

// runSSHLogin runs a login argv on the user's terminal and returns the
// client's status. It does not remove the container.
func runSSHLogin(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("ssh login is missing its command")
	}
	stopCatching := catchLoginSignals()
	defer stopCatching()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code <= 0 {
			code = 1
		}
		return sshExit{code: code}
	}
	return err
}

type listedEnv struct {
	Name      string
	Running   bool
	StartedAt time.Time
}

type workspaceSnapshot struct {
	MachineID string
	Running   bool
	StartedAt time.Time
}

// mergeListedEnvs lists registry machine ids. A workspace container supplies
// uptime only when its machine id is in the registry; a container with no row
// is omitted because attach cannot resolve it. A row with no running container
// is not running, even when a stopped container still has a start time.
func mergeListedEnvs(records []worktreeRecord, snaps []workspaceSnapshot) []listedEnv {
	byID := map[string]workspaceSnapshot{}
	for _, snap := range snaps {
		if snap.MachineID == "" {
			continue
		}
		prev, ok := byID[snap.MachineID]
		if !ok || (snap.Running && !prev.Running) {
			byID[snap.MachineID] = snap
		}
	}
	seen := map[string]bool{}
	out := make([]listedEnv, 0, len(records))
	for _, rec := range records {
		if rec.ID == "" || seen[rec.ID] {
			continue
		}
		seen[rec.ID] = true
		out = append(out, listedFromSnapshot(rec.ID, byID[rec.ID]))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func listedFromSnapshot(name string, snap workspaceSnapshot) listedEnv {
	env := listedEnv{Name: name}
	if snap.Running {
		env.Running = true
		env.StartedAt = snap.StartedAt
	}
	return env
}

func attachHint(name string) string {
	return "devenv attach " + name
}

// formatEnvList prints each environment's name, uptime or "not running",
// and the attach hint. It never prints an ssh command.
func formatEnvList(envs []listedEnv, now time.Time) string {
	var b strings.Builder
	for _, env := range envs {
		state := "not running"
		if env.Running {
			if env.StartedAt.IsZero() {
				state = "unknown"
			} else {
				state = formatUptime(env.StartedAt, now)
			}
		}
		fmt.Fprintf(&b, "%s  %s  %s\n", env.Name, state, attachHint(env.Name))
	}
	return b.String()
}

// formatUptime renders a container start time against now.
// Under a minute is seconds, under an hour is minutes, under a day is
// hours and minutes, and a day or more is days and hours.
func formatUptime(started, now time.Time) string {
	if started.IsZero() || !now.After(started) {
		return "0s"
	}
	d := now.Sub(started)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		hours := int(d.Hours())
		minutes := int(d.Minutes()) % 60
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	return fmt.Sprintf("%dd %dh", days, hours)
}

func parseDockerTime(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, errors.New("empty docker time")
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}, err
	}
	return parsed, nil
}

func listWorkspaceSnapshots(ctx context.Context, cfg config) ([]workspaceSnapshot, error) {
	out, err := dockerOutput(ctx, "ps", "-aq",
		"--filter", "label="+labelManaged+"=true",
		"--filter", "label="+labelRole+"=workspace",
		"--filter", "label="+labelRoot+"="+cfg.Root,
	)
	if err != nil {
		return nil, fmt.Errorf("list workspace containers: %w", err)
	}
	var snaps []workspaceSnapshot
	for _, id := range strings.Fields(out) {
		info, exists, err := inspectContainer(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("inspect workspace container: %w", err)
		}
		if !exists {
			continue
		}
		var started time.Time
		if info.State.StartedAt != "" {
			started, err = parseDockerTime(info.State.StartedAt)
			if err != nil {
				return nil, fmt.Errorf("parse start time for %s: %w", id, err)
			}
		}
		snaps = append(snaps, workspaceSnapshot{
			MachineID: info.Config.Labels[labelMachineID],
			Running:   info.State.Running,
			StartedAt: started,
		})
	}
	return snaps, nil
}

func listEnvs(ctx context.Context, cfg config, stdout io.Writer) error {
	if err := ensureMacOS(); err != nil {
		return err
	}
	if err := dockerCheck(ctx); err != nil {
		return err
	}
	reg, err := loadRegistry(registryPath(cfg))
	if err != nil {
		return err
	}
	snaps, err := listWorkspaceSnapshots(ctx, cfg)
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(stdout, formatEnvList(mergeListedEnvs(reg.sortedRecords(), snaps), time.Now()))
	return err
}

// resolveAttachName maps a list name to its recorded environment.
// The container alias is not a name. An unknown name is named in the error.
func resolveAttachName(reg *registry, name string) (worktreeRecord, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return worktreeRecord{}, errors.New("attach requires an environment name")
	}
	if reg != nil {
		for _, rec := range reg.Worktrees {
			if rec != nil && rec.ID == name {
				return *rec, nil
			}
		}
	}
	return worktreeRecord{}, fmt.Errorf("unknown environment %q", name)
}

// attach opens an SSH login to a named environment. It does not create or
// remove the container, so another login can connect at the same time.
func attach(ctx context.Context, cfg config, name string) error {
	if err := ensureMacOS(); err != nil {
		return err
	}
	reg, err := loadRegistry(registryPath(cfg))
	if err != nil {
		return err
	}
	rec, err := resolveAttachName(reg, name)
	if err != nil {
		return err
	}
	return runSSHLogin(ctx, sshLoginArgs(cfg, rec))
}
