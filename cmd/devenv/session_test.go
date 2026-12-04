package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSSHLoginWorktreeDirectory(t *testing.T) {
	for _, tc := range []struct{ checkout, dir string }{
		{"/repo", "/workspace"},
		{"/repo/worktrees/feature", "/workspace/worktrees/feature"},
		{"/repo/worktrees/feature with spaces", "/workspace/worktrees/feature with spaces"},
	} {
		t.Run(tc.checkout, func(t *testing.T) {
			rec := worktreeRecord{ID: "test-env", WorktreePath: tc.checkout, GitCommonDir: "/repo/.git"}
			args, register := sessionPlan(config{UserSSHDir: "/ssh"}, rec)
			want := `cd -- "` + tc.dir + `" && exec "${SHELL:-/bin/bash}" -l`
			if register || args[len(args)-1] != want {
				t.Fatalf("login=%q register=%v; want command %q", args, register, want)
			}
		})
	}
}

func TestSSHLoginCommand(t *testing.T) {
	root := resolved(t, t.TempDir())
	shell := filepath.Join(root, "login shell")
	// Report the directory and login flag received by the user's shell.
	if err := os.WriteFile(shell, []byte("#!/bin/sh\npwd\nprintf '%s\\n' \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"workspace", "worktrees/feature", "worktrees/space 'quote\" $HOME $(exit 9) `exit 8` \\branch"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(root, name)
			mkdir(t, dir)
			cmd := exec.Command("sh", "-c", sshLoginCommand(dir))
			cmd.Env = append(os.Environ(), "SHELL="+shell)
			out, err := cmd.CombinedOutput()
			if err != nil || string(out) != dir+"\n-l\n" {
				t.Fatalf("login output=%q err=%v; want directory %q and -l", out, err, dir)
			}
		})
	}

	cmd := exec.Command("sh", "-c", sshLoginCommand(filepath.Join(root, "missing")))
	cmd.Env = append(os.Environ(), "SHELL="+shell)
	out, err := cmd.CombinedOutput()
	if err == nil || strings.Contains(string(out), "\n-l\n") {
		t.Fatalf("missing checkout should fail without starting a shell: output=%q err=%v", out, err)
	}
}
