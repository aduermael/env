//go:build !windows

package main

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

func detachCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// ignoreLoginSignals keeps Ctrl-C and Ctrl-\ on the SSH client. Go's default
// would exit devenv and abandon the client before it can report a status.
func ignoreLoginSignals() func() {
	signal.Ignore(syscall.SIGINT, syscall.SIGQUIT)
	return func() { signal.Reset(syscall.SIGINT, syscall.SIGQUIT) }
}

// lockFile takes an exclusive flock on path and returns the release function.
func lockFile(path string) (func(), error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		file.Close()
	}, nil
}
