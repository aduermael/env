package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// One-time migration from releases that ran each container as a Herdr
// machine. They kept the worktree registry and the SSH login material in
// ~/.devenv/herdr, named the client key ~/.ssh/devenv_herdr_ed25519, and put
// "devenv herdr" markers around the include in ~/.ssh/config. The next setup
// or up copies that state to the current paths, so every worktree keeps its
// alias, port, and host key.
//
// The old files are copied and left where they are. A container an earlier
// release started still bind-mounts the old directory and installs its keys
// from there each time it restarts.

const (
	legacySSHConfigStartMarker = "# >>> devenv herdr >>>"
	legacySSHConfigEndMarker   = "# <<< devenv herdr <<<"
	legacyVolumeRole           = "herdr"
)

func legacyLoginDir(cfg config) string {
	return filepath.Join(cfg.Root, "herdr")
}

func legacyClientKeyPath(cfg config) string {
	return filepath.Join(cfg.UserSSHDir, "devenv_herdr_ed25519")
}

// migrateLegacyState copies each legacy file whose current counterpart is
// absent. A current file is never replaced, so this does nothing once it has
// run. ssh_config and the authorized key are not copied: setup and up write
// them from the registry and the client key.
func migrateLegacyState(cfg config, stdout io.Writer) error {
	if err := os.MkdirAll(loginDir(cfg), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", loginDir(cfg), err)
	}
	unlock, err := lockFile(registryLockPath(cfg))
	if err != nil {
		return fmt.Errorf("lock registry: %w", err)
	}
	defer unlock()

	legacy := legacyLoginDir(cfg)
	keys := [][2]string{
		{legacyClientKeyPath(cfg), loginClientKeyPath(cfg)},
		{filepath.Join(legacy, "ssh_host_ed25519_key"), loginHostKeyPath(cfg)},
	}
	for _, key := range keys {
		// A pair is generated when its private key is absent, so that file is
		// the one that decides, and it is copied last.
		if fileExists(key[1]) || !fileExists(key[0]) {
			continue
		}
		if err := copyLegacyFile(cfg, stdout, key[0]+".pub", key[1]+".pub", true); err != nil {
			return err
		}
		if err := copyLegacyFile(cfg, stdout, key[0], key[1], false); err != nil {
			return err
		}
	}
	files := [][2]string{
		{filepath.Join(legacy, "known_hosts"), loginKnownHostsPath(cfg)},
		{filepath.Join(legacy, "worktrees.json"), registryPath(cfg)},
	}
	for _, file := range files {
		if fileExists(file[1]) {
			continue
		}
		if err := copyLegacyFile(cfg, stdout, file[0], file[1], false); err != nil {
			return err
		}
	}
	return nil
}

// copyLegacyFile copies from over to with from's permissions. A missing from
// is not an error. quiet leaves out the status line.
func copyLegacyFile(cfg config, stdout io.Writer, from, to string, quiet bool) error {
	info, err := os.Stat(from)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", from, err)
	}
	if err := copyFile(from, to, info.Mode().Perm()); err != nil {
		return fmt.Errorf("copy %s to %s: %w", from, to, err)
	}
	if !quiet {
		status(cfg, stdout, "migrate: %s copied to %s", displayPath(from), displayPath(to))
	}
	return nil
}

// registryReadPath is where a command that does not migrate (list, attach,
// the tunnel path check) reads the registry: the current file, or the legacy
// one until setup or up has copied it.
func registryReadPath(cfg config) string {
	path := registryPath(cfg)
	if fileExists(path) {
		return path
	}
	if legacy := filepath.Join(legacyLoginDir(cfg), "worktrees.json"); fileExists(legacy) {
		return legacy
	}
	return path
}

// adoptLegacySSHInclude replaces the include block an earlier release put in
// ~/.ssh/config with block, where it is. When the current block is there as
// well, the legacy one is removed: left in, it would still win for the hosts
// it lists.
func adoptLegacySSHInclude(text, block string) (string, bool, error) {
	found, ok, err := findManagedBlock(text, legacySSHConfigStartMarker, legacySSHConfigEndMarker)
	if err != nil || !ok {
		return text, false, err
	}
	if strings.Contains(text, sshConfigStartMarker) {
		return text[:found.start] + text[found.blankEnd:], true, nil
	}
	block = strings.TrimRight(block, "\n") + "\n"
	return text[:found.start] + block + text[found.end:], true, nil
}

// removeLegacySSHInclude is for down --all --delete-data on a machine that
// was never migrated.
func removeLegacySSHInclude(text string) (string, bool, error) {
	return removeBlock(text, legacySSHConfigStartMarker, legacySSHConfigEndMarker)
}

// removeLegacyVolumes removes the per-worktree volumes earlier releases made
// for Herdr state. Nothing creates or mounts them anymore. Only
// down --all --delete-data calls this, after every managed container is gone.
func removeLegacyVolumes(ctx context.Context, cfg config, stdout io.Writer) error {
	out, err := dockerOutput(ctx, "volume", "ls", "-q",
		"--filter", "label="+labelManaged+"=true",
		"--filter", "label="+labelRole+"="+legacyVolumeRole,
		"--filter", "label="+labelRoot+"="+cfg.Root,
	)
	if err != nil {
		return fmt.Errorf("list legacy volumes: %w", err)
	}
	names := strings.Fields(out)
	if len(names) == 0 {
		return nil
	}
	status(cfg, stdout, "remove: %d legacy volume(s)", len(names))
	args := append([]string{"volume", "rm"}, names...)
	if _, err := dockerOutput(ctx, args...); err != nil {
		return fmt.Errorf("remove legacy volumes: %w", err)
	}
	return nil
}
