//go:build !linux && !windows

package nebula

import (
	"os/exec"
	"syscall"
)

// applyProcAttr 在非 Linux 平台同样使用独立进程组；Pdeathsig 仅 Linux
// 提供，因此这里不设置。
func applyProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// groupSignal 向整个进程组发送信号（负号 PID 即进程组长）。
func groupSignal(pid int, sig syscall.Signal) error {
	if pid <= 0 {
		return syscall.ESRCH
	}
	return syscall.Kill(-pid, sig)
}

// processAlive 判断 pid 对应进程是否仍存在。EPERM 表示进程存在但无权
// 发信号，同样视为存活。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
