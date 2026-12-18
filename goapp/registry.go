package main

import (
	"fmt"

	"golang.org/x/sys/windows/registry"
)

// readRegistryDWORD 读 HKCU 下的一个双字节值；不存在或类型不符都算错误，
// 由调用方退回默认值。
func readRegistryDWORD(subkey, name string) (uint32, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, subkey, registry.QUERY_VALUE)
	if err != nil {
		return 0, fmt.Errorf("registry: %w", err)
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue(name)
	if err != nil {
		return 0, fmt.Errorf("registry: %w", err)
	}
	return uint32(value), nil
}

// writeRegistryString 在 HKCU 下写一个字符串值；值为空表示删除该值。
func writeRegistryString(subkey, name, value string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, subkey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	defer key.Close()
	if value == "" {
		if err := key.DeleteValue(name); err != nil && err != registry.ErrNotExist {
			return fmt.Errorf("registry: %w", err)
		}
		return nil
	}
	if err := key.SetStringValue(name, value); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	return nil
}

// readRegistryString 读 HKCU 下的字符串值。
func readRegistryString(subkey, name string) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, subkey, registry.QUERY_VALUE)
	if err != nil {
		return "", fmt.Errorf("registry: %w", err)
	}
	defer key.Close()
	value, _, err := key.GetStringValue(name)
	if err != nil {
		return "", fmt.Errorf("registry: %w", err)
	}
	return value, nil
}

const runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValueName = "截个图"
