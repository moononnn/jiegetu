package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
)

// maxSettingsBytes 是单次读取设置文件的硬性上限（256 KiB）。
const maxSettingsBytes = 256 * 1024

// Load 读取调用方给出的绝对路径。文件不存在时返回默认值且不落盘；
// 权限、I/O、超限时返回错误；内容损坏则按 legacy 规则还原默认，绝不修改原文件。
func Load(file string) (Settings, error) {
	defaults := Defaults()
	if !filepath.IsAbs(file) {
		return defaults, fmt.Errorf("settings: 只接受绝对路径：%q", file)
	}
	handle, err := os.Open(file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return defaults, nil
		}
		return defaults, fmt.Errorf("settings: 打不开设置文件：%w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(handle, maxSettingsBytes+1))
	closeErr := handle.Close()
	if readErr != nil {
		return defaults, fmt.Errorf("settings: 读取设置文件失败：%w", readErr)
	}
	if closeErr != nil {
		return defaults, fmt.Errorf("settings: 关闭设置文件失败：%w", closeErr)
	}
	if len(data) > maxSettingsBytes {
		return defaults, fmt.Errorf("settings: 设置文件超过 %d 字节上限", maxSettingsBytes)
	}
	return DecodeLegacy(data), nil
}

// Save 先把完整 typed state 校验到能原样通过 DecodeLegacy 往返，
// 再用同目录独占临时文件 sync/close/rename 覆盖目标。
// 任何失败都只清理本次创建的临时文件，既有设置保持原样。
func Save(file string, state Settings) error {
	if !filepath.IsAbs(file) {
		return fmt.Errorf("settings: 只接受绝对路径：%q", file)
	}
	canonical, err := canonicalState(state)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(canonical, "", "  ")
	if err != nil {
		return fmt.Errorf("settings: 编码设置失败：%w", err)
	}
	directory := filepath.Dir(file)
	temp, err := os.CreateTemp(directory, "."+filepath.Base(file)+".*.tmp")
	if err != nil {
		return fmt.Errorf("settings: 创建临时文件失败：%w", err)
	}
	tempName := temp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = temp.Close() // Windows 下必须先关闭句柄，才能清理临时文件。
			_ = os.Remove(tempName)
		}
	}()
	if _, err := temp.Write(data); err != nil {
		return fmt.Errorf("settings: 写入临时文件失败：%w", err)
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("settings: 同步临时文件失败：%w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("settings: 关闭临时文件失败：%w", err)
	}
	if err := os.Rename(tempName, file); err != nil {
		return fmt.Errorf("settings: 替换设置文件失败：%w", err)
	}
	committed = true
	return nil
}

// canonicalState 拒绝任何不能原样通过 legacy 解码往返的状态；
// nil 与空排除名单视为等价，写入时统一成空切片。
func canonicalState(state Settings) (Settings, error) {
	canonical := state
	if canonical.Clipboard.ExcludedApps == nil {
		canonical.Clipboard.ExcludedApps = []string{}
	}
	encoded, err := json.Marshal(canonical)
	if err != nil {
		return Settings{}, fmt.Errorf("settings: 状态无法编码：%w", err)
	}
	decoded := DecodeLegacy(encoded)
	if !equivalentState(canonical, decoded) {
		return Settings{}, errors.New("settings: 状态未能通过 legacy 往返校验（热键与枚举需已规范化）")
	}
	return canonical, nil
}

func equivalentState(left, right Settings) bool {
	if left.Clipboard.ExcludedApps == nil {
		left.Clipboard.ExcludedApps = []string{}
	}
	if right.Clipboard.ExcludedApps == nil {
		right.Clipboard.ExcludedApps = []string{}
	}
	return reflect.DeepEqual(left, right)
}
