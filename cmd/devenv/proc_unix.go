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

// catchLoginSignals discards SIGINT and SIGQUIT in this process so an SSH
// login can use them. Notify installs a handler that exec resets to the
// default, so the client does not inherit SIG_IGN and OpenSSH still
// interrupts on Ctrl-C. Go's default would exit devenv and abandon the client.
func catchLoginSignals() func() {
	ch := make(chan os.Signal, 4)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGQUIT)
	done := make(chan struct{})
	go func() {
		for range ch {
		}
		close(done)
	}()
	return func() {
		signal.Stop(ch)
		close(ch)
		<-done
	}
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
