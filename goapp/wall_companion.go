package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"goapp/internal/settings"
)

// Only the child we started gets this pipe. Never search for or stop a process by name.
type wallCompanion struct {
	mu    sync.Mutex
	input io.WriteCloser
	done  chan struct{}
}

func (w *wallCompanion) stopLocked() error {
	if w.input != nil {
		_ = w.input.Close()
		w.input = nil
	}
	if w.done != nil {
		select {
		case <-w.done:
			w.done = nil
		case <-time.After(2 * time.Second):
			return errors.New("便签墙还在退出，请稍后再试")
		}
	}
	return nil
}

func (s *webShell) stopWall() {
	s.wall.mu.Lock()
	defer s.wall.mu.Unlock()
	// Closing the pipe requests a graceful exit; App quit need not wait for it.
	if s.wall.input != nil {
		_ = s.wall.input.Close()
		s.wall.input = nil
	}
}

func (s *webShell) restartWall() error {
	if isolateProfile || s.quitting {
		return nil
	}
	s.wall.mu.Lock()
	defer s.wall.mu.Unlock()
	root := filepath.Dir(s.profile.file)
	if !filepath.IsAbs(root) {
		return errors.New("便签墙配置目录无效")
	}
	binDir := filepath.Join(s.root, "companion", "huapan")
	path := filepath.Join(binDir, "huapan.exe")
	if _, err := os.Stat(filepath.Join(binDir, "managed-profile-v1")); err != nil {
		return errors.New("这个试用包没有独立配置版的便签墙程序")
	}
	if err := writeWallSettings(root, s.profile.state.Clipboard); err != nil {
		return err
	}
	if err := s.wall.stopLocked(); err != nil {
		return err
	}
	// 便签墙读的清单（quick-panel.json）跟着剪贴板历史目录走，不再固定是 <profile>\clipboard。
	// 启动/重启前先把清单重写一遍：换过目录或清单丢了，便签墙才会退回 config.json 里那几条老话。
	_, _ = s.clipboard().exportPanel()
	clipDir, err := s.clipboardStoreDir()
	if err != nil {
		return err
	}
	cmd := exec.Command(path)
	cmd.Dir = filepath.Dir(path)
	cmd.Env = append(os.Environ(), "JIEGETU_HUAPAN_PROFILE="+root, "JIEGETU_HUAPAN_MANAGED=1", "JIEGETU_HUAPAN_CLIPBOARD="+clipDir)
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		_ = input.Close()
		return err
	}
	done := make(chan struct{})
	s.wall.input, s.wall.done = input, done
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	return nil
}

// Go settings are authoritative for these two options. Keep any other wall values.
func writeWallSettings(root string, clip settings.Clipboard) error {
	folder := filepath.Join(root, "huapan")
	file := filepath.Join(folder, "config.json")
	cfg := map[string]json.RawMessage{}
	if old, err := os.ReadFile(file); err == nil {
		if err = json.Unmarshal(old, &cfg); err != nil || cfg == nil {
			return errors.New("便签墙配置损坏，未覆盖原文件")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	cfg["hotkey"], _ = json.Marshal(clip.WallHotkey)
	cfg["pauseFullscreen"], _ = json.Marshal(clip.PauseFullscreen)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	temp, err := os.CreateTemp(folder, ".config-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if err = errors.Join(err, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), file)
}
