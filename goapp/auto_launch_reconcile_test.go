package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"goapp/internal/settings"
)

func TestIsolatedShellDoesNotMigrateProductProfile(t *testing.T) {
	root := withConfigDir(t)
	old := isolateProfile
	isolateProfile = true
	t.Cleanup(func() { isolateProfile = old })
	legacy := filepath.Join(root, legacyProfileDir)
	if err := os.MkdirAll(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "settings.json"), []byte(`{"autoLaunch":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	shell, err := newWebShell(root)
	if err != nil || shell.profile.state.AutoLaunch {
		t.Fatalf("isolated shell loaded legacy preferences: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, productProfileDir)); !os.IsNotExist(err) {
		t.Fatalf("isolated shell touched product folder: %v", err)
	}
}

func TestReconcileInstalledAutoLaunch(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "截个图.exe")
	if err := os.WriteFile(filepath.Join(dir, installedMarker), []byte("jiegetu-go-installed-v1\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := welcomeTestShell()
	s.allowAutoLaunch = true
	s.profile.file = filepath.Join(dir, "settings.json")
	oldRead, oldWrite, isolated := readAutoLaunch, writeAutoLaunch, isolateProfile
	t.Cleanup(func() { readAutoLaunch, writeAutoLaunch, isolateProfile = oldRead, oldWrite, isolated })
	isolateProfile = false
	value, writes := "", 0
	readAutoLaunch = func(_, name string) (string, error) {
		if name != "Jiegetu.Go.Installed" {
			t.Fatal("read a different product's entry")
		}
		if value == "" {
			return "", os.ErrNotExist
		}
		return value, nil
	}
	writeAutoLaunch = func(_, name, v string) error {
		if name != "Jiegetu.Go.Installed" {
			t.Fatal("wrote another product's entry")
		}
		value, writes = v, writes+1
		return nil
	}
	// Migrated preferences alone are not consent to start a second program.
	s.profile.state.AutoLaunch = true
	if err := s.reconcileInstalledLaunch(exe); err != nil || writes != 0 {
		t.Fatal("adopted legacy preference", err)
	}
	if err := setAutoLaunchForExe(s, exe, true); err != nil {
		t.Fatal(err)
	}
	s.profile = loadPreviewProfile(s.profile.file)
	value, writes = "", 0
	isolateProfile = true
	if err := s.reconcileInstalledLaunch(exe); err != nil || writes != 0 {
		t.Fatal("isolated startup wrote the registry", err)
	}
	isolateProfile = false
	if err := s.reconcileInstalledLaunch(filepath.Join(dir, "portable", "截个图.exe")); err != nil || writes != 0 {
		t.Fatal("portable applied installed preference", err)
	}
	for i := 0; i < 2; i++ {
		if err := s.reconcileInstalledLaunch(exe); err != nil || !ownsAutoLaunch(exe, value) || writes != 1 {
			t.Fatalf("reinstall: value=%q writes=%d err=%v", value, writes, err)
		}
	}
	value = `"D:\other\截个图.exe"`
	if err := s.reconcileInstalledLaunch(exe); err == nil || writes != 1 || s.profile.state.AutoLaunch {
		t.Fatal("foreign owner overwritten or conflict ignored")
	}
	if err := s.reconcileInstalledLaunch(exe); err != nil || writes != 1 {
		t.Fatal("disabled preference retried")
	}
	value = ""
	if err := setAutoLaunchForExe(s, exe, true); err != nil {
		t.Fatal(err)
	}
	value = ""
	writeAutoLaunch = func(_, _, _ string) error { return errors.New("denied") }
	if err := s.reconcileInstalledLaunch(exe); err == nil {
		t.Fatal("write failure not reported")
	}
	state, err := settings.Load(s.profile.file)
	if err != nil || state.AutoLaunch {
		t.Fatal("failed registration still marked enabled", err)
	}
}
