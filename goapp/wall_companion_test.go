package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"goapp/internal/settings"
)

func TestWriteWallSettingsOnlyChangesGoProfileOptions(t *testing.T) {
	root := t.TempDir()
	cfg := settings.Defaults().Clipboard
	cfg.WallHotkey, cfg.PauseFullscreen = "Ctrl+Shift", false
	if err := writeWallSettings(root, cfg); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "huapan", "config.json")
	if err := os.WriteFile(file, []byte(`{"slots":[{"text":"keep"}],"pauseFullscreen":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeWallSettings(root, cfg); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Hotkey string `json:"hotkey"`
		Pause  bool   `json:"pauseFullscreen"`
		Slots  []struct{ Text string }
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Hotkey != "Ctrl+Shift" || got.Pause || len(got.Slots) != 1 || got.Slots[0].Text != "keep" {
		t.Fatalf("wall config %s, %v", raw, err)
	}
}

func TestWallDoesNotStartLegacyBundledCompanion(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "companion", "huapan")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "huapan.exe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	profileDir := t.TempDir()
	s := &webShell{root: root, profile: &previewProfile{file: filepath.Join(profileDir, "settings.json")}}
	if s.restartWall() == nil || s.wall.input != nil {
		t.Fatal("must not launch a companion lacking the isolated profile protocol")
	}
	if _, err := os.Stat(filepath.Join(profileDir, "huapan")); !os.IsNotExist(err) {
		t.Fatalf("should not write wall settings when there is no managed companion: %v", err)
	}
}

func TestStopWallClosesOnlyItsOwnPipe(t *testing.T) {
	shell := &webShell{}
	reader, pipe := io.Pipe()
	defer reader.Close()
	shell.wall.input = pipe
	shell.stopWall()
	if _, err := reader.Read(make([]byte, 1)); err != io.EOF || shell.wall.input != nil {
		t.Fatalf("owned pipe did not receive EOF: %v", err)
	}
}
