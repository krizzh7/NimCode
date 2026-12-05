//go:build windows

package sandbox

import "os/exec"

// configureProcess kills the direct child on Windows. Process-tree cleanup is
// handled by exec's WaitDelay.
func configureProcess(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}
