//go:build !windows

package parser

import "os/exec"

func startProcess(cmd *exec.Cmd) (func(), error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() { cmd.Process.Kill() }, nil
}
