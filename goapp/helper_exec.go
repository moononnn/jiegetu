package main

import (
	"os/exec"
	"syscall"
)

// hideHelper 让控制台子系统的 helper 起在自己的隐藏窗口里。
//
// native/ 下的 helper 都是 csc 编出来的控制台程序，直接 start 会在桌面上
// 留一个黑框：常驻的 clipboard-helper 会一直挂着，取帧和 OCR 的则闪一下。
// 宿主已经是 GUI 子系统，子进程靠这个开关各自藏好。
func hideHelper(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}
