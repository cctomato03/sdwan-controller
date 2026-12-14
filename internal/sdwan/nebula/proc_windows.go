//go:build windows

package nebula

import (
	"errors"
	"os/exec"
	"syscall"
)

// Windows 没有 Unix 信号与进程组语义：这里用「独立进程组 + 直接终止进程」
// 近似实现同一套接口，保证控制器/Agent 在 Windows 上也能编译并管理子进程。

// applyProcAttr 让子进程进入独立进程组（便于 Ctrl+Break 广播），
// Windows 无 Pdeathsig，父进程异常退出时需靠启动时对账清理残留。
func applyProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// groupSignal 向进程组发送信号；Windows 无 POSIX 信号，统一映射为 TerminateProcess。
func groupSignal(pid int, _ syscall.Signal) error {
	h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	return syscall.TerminateProcess(h, 1)
}

// processAlive 判断 pid 对应进程是否仍存在（GetExitCodeProcess 仍为 STILL_ACTIVE）。
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	const stillActive = 259
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		// 进程不存在（ERROR_INVALID_PARAMETER=87）返回 false；权限不足则视为存活
		const errInvalidParameter = syscall.Errno(87)
		var errno syscall.Errno
		if errors.As(err, &errno) && errno == errInvalidParameter {
			return false
		}
		return true
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == stillActive
}
