package main

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// Setup and the Go product hold this handle for their whole lifetime. A
// second opener must leave both the installation and the shared Go profile alone.
const setupGateName = `Local\Jiegetu.Go.ProfileMaintenance.v1`

func acquireSetupGate(name string) (func(), error) {
	utf16Name, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateMutex(nil, false, utf16Name)
	if err != nil {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return nil, errors.New("截个图正在运行或安装，请先结束另一项操作")
		}
		return nil, fmt.Errorf("无法确认安装状态：%w", err)
	}
	return func() { _ = windows.CloseHandle(handle) }, nil
}
