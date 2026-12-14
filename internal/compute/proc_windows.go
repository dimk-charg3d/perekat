//go:build windows

package compute

import (
	"os/exec"
	"strconv"
	"syscall"
)

// configureProcess creates the job in its own process group without a console
// window: CREATE_NEW_PROCESS_GROUP | CREATE_NO_WINDOW.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000200 | 0x08000000}
}

// killGroup kills the job's process tree. taskkill walks the tree; when it is
// not available only the direct child is killed.
func killGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if path, err := exec.LookPath("taskkill"); err == nil {
		kill := exec.Command(path, "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		if err := kill.Run(); err == nil {
			return nil
		}
	}
	return cmd.Process.Kill()
}
