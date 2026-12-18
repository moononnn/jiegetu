//go:build !windows

package main

import (
	"fmt"
	"os"
)

// isReparsePoint 在非 Windows 平台用符号链接近似代替重解析点判断；
// 这个工具的实际目标平台是 Windows，此处只为保证跨平台能编译和跑测试。
func isReparsePoint(path string) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, fmt.Errorf("读不到文件属性 %s：%w", path, err)
	}
	return info.Mode()&os.ModeSymlink != 0, nil
}
