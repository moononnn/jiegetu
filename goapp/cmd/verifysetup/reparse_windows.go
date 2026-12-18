//go:build windows

package main

import (
	"fmt"

	"golang.org/x/sys/windows"
)

const fileAttributeReparsePoint = 0x400

// isReparsePoint 报告 path 自身是否带重解析点标记：符号链接、目录联结、挂载点等。
// 只看对象自身属性，不跟随链接，也不修改任何东西。
func isReparsePoint(path string) (bool, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, fmt.Errorf("路径无法转换为 Windows 路径 %q：%w", path, err)
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return false, fmt.Errorf("读不到文件属性 %s：%w", path, err)
	}
	return attrs&fileAttributeReparsePoint != 0, nil
}
