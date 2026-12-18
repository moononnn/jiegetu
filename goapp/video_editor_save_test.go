package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"
	"goapp/internal/settings"
)

func TestVideoEditorSaveKeepsOriginalUntilSuccessful(t *testing.T) {
	folder := t.TempDir()
	original := []byte("synthetic payload")
	session := &videoEditorSession{original: original, extension: "webm"}
	shell := &webShell{videoEditor: session, profile: &previewProfile{state: settings.Settings{SaveFolder: folder}}}
	svc := &videoEditorService{shell: shell}
	existing := filepath.Join(folder, "existing.webm")
	if err := os.WriteFile(existing, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	var picked string
	oldDialog := saveDialogFunc
	t.Cleanup(func() { saveDialogFunc = oldDialog })
	saveDialogFunc = func(options mygo.SaveDialogOptions) (string, error) {
		if filepath.Dir(options.DefaultPath) != folder || filepath.Ext(options.DefaultPath) != ".webm" {
			t.Fatalf("unexpected suggestion: %s", options.DefaultPath)
		}
		return picked, nil
	}
	for _, tc := range []struct {
		path, key string
		want      any
	}{
		{"", "canceled", true},
		{filepath.Join(folder, "wrong.mp4"), "code", "save-path"},
		{existing, "code", "disk-exists"},
	} {
		picked = tc.path
		result, err := svc.SaveOriginal()
		if err != nil || result[tc.key] != tc.want || svc.current() != session || !bytes.Equal(session.original, original) {
			t.Fatalf("result for %q: %v, %v", picked, result, err)
		}
	}
	if data, err := os.ReadFile(existing); err != nil || string(data) != "keep" {
		t.Fatalf("existing file changed: %s, %v", data, err)
	}
	picked = filepath.Join(folder, "saved.webm")
	result, err := svc.SaveOriginal()
	if err != nil || result["saved"] != true || svc.current() != nil {
		t.Fatalf("save: %v, %v", result, err)
	}
	if data, err := os.ReadFile(picked); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("saved bytes: %v, %v", data, err)
	}
}

func TestVideoRecorderFailedStateDoesNotStayStarting(t *testing.T) {
	session := &videoSession{mode: "starting"}
	svc := &videoService{shell: &webShell{video: session}}
	ok, err := svc.State(map[string]any{"state": "failed", "message": "屏幕采集未获授权"})
	if !ok || err != nil || session.mode != "failed" {
		t.Fatalf("failed state: %t, %v, %s", ok, err, session.mode)
	}
	if clickRecorder(0) {
		t.Fatal("recorder click without a valid window must be refused")
	}
}

func TestVideoEditorHonorsNativePageConfirmation(t *testing.T) {
	session := &videoEditorSession{}
	svc := &videoEditorService{shell: &webShell{videoEditor: session}}
	result, err := svc.Close(false)
	if err != nil || result["confirmationRequired"] != true || svc.current() != session {
		t.Fatalf("request close: %v, %v", result, err)
	}
	session.saving = true
	result, err = svc.Close(true)
	if err != nil || result["closed"] != false || svc.current() != session {
		t.Fatalf("close must not interrupt save: %v, %v", result, err)
	}
	session.saving = false
	result, err = svc.Close(true)
	if err != nil || result["closed"] != true || svc.current() != nil {
		t.Fatalf("confirm close: %v, %v", result, err)
	}
}
