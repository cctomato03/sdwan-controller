//go:build linux

package nebula

import (
	"os/exec"
	"syscall"
)

// applyProcAttr 让子进程成为独立进程组组长，并在父进程（管理器）退出时
// 由内核向子进程发送 SIGKILL，避免残留进程继续持有 tun 设备。
func applyProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGKILL,
	}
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
