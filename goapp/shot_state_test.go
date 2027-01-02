package main

import (
	"path/filepath"
	"strings"
	"testing"

	"goapp/internal/settings"
)

// TestShotStateResolvesSaveFolderOnce 验证一次 state() 只解析一次保存目录，
// SaveFolder 与 Directory 共用同一结果。
func TestShotStateResolvesSaveFolderOnce(t *testing.T) {
	oldPictures := userPicturesDir
	calls := 0
	userPicturesDir = func() string {
		calls++
		return filepath.Join(t.TempDir(), "Pictures")
	}
	t.Cleanup(func() { userPicturesDir = oldPictures })

	dir := t.TempDir()
	st := settings.Defaults()
	st.SaveFolder = ""
	st.Theme = "dark"
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: st}}
	state := (&shotService{shell: shell}).State()
	if calls != 1 {
		t.Fatalf("同一次状态应只解析一次保存目录，实际 %d 次", calls)
	}
	if state.SaveFolder == "" || state.Directory != state.SaveFolder {
		t.Fatalf("SaveFolder 与 Directory 应一致：%q / %q", state.SaveFolder, state.Directory)
	}
	if !strings.HasSuffix(filepath.Clean(state.SaveFolder), "截个长") {
		t.Fatalf("默认保存目录应以「截个长」结尾：%q", state.SaveFolder)
	}
}
