//go:build !linux && !darwin

package airbuild

import (
	"errors"
	"io"
	"os"
	"os/exec"
)

func prepareBuild(*exec.Cmd) {}

func signalBuild(cmd *exec.Cmd, sig os.Signal) error {
	err := cmd.Process.Signal(sig)
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func waitBuild(cmd *exec.Cmd) error {
	_ = cmd.Wait()
	return nil
}

func reapBuild(*exec.Cmd) {}

func finishBuild(cmd *exec.Cmd, _ io.Writer) error {
	err := cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}
