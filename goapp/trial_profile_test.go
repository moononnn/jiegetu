package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTrialIsolatedProfile(t *testing.T) {
	root := withConfigDir(t)
	oldBuild, oldMode, oldRead := trialBuild, isolateProfile, readAutoLaunch
	t.Cleanup(func() { trialBuild, isolateProfile, readAutoLaunch = oldBuild, oldMode, oldRead })
	trialBuild, isolateProfile = "isolated", false
	readAutoLaunch = func(string, string) (string, error) { t.Fatal("trial read Run"); return "", nil }
	legacy := filepath.Join(root, legacyProfileDir)
	if err := os.MkdirAll(filepath.Join(legacy, "clipboard"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "settings.json"), []byte(`{"autoLaunch":true,"hotkey":"F9","clipboard":{"enabled":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "clipboard", "fixture"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	shell, err := newWebShell(root)
	if err != nil {
		t.Fatal(err)
	}
	if shell.profile.file != filepath.Join(root, trialProfileDir, "settings.json") || shell.profile.state.Hotkey != "F1" || shell.profile.state.Clipboard.Enabled || actualAutoLaunch() {
		t.Fatal("trial did not start clean")
	}
	for _, dir := range []string{productProfileDir, previewProfileDir, filepath.Join(trialProfileDir, "clipboard")} {
		if _, err := os.Stat(filepath.Join(root, dir)); !os.IsNotExist(err) {
			t.Fatal("unexpected profile access", dir, err)
		}
	}
	if filepath.Base(shell.resolveSaveFolder()) != trialProfileDir {
		t.Fatal("trial quick-save path overlaps product")
	}
}
