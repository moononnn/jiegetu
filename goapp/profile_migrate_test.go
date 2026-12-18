package main

import (
	"os"
	"path/filepath"
	"testing"
)

// 首次启动：旧版目录在，产品目录空 → 设置与剪贴板库各来一份副本，旧版不动。
func TestMigrateLegacyProfileCopiesOnce(t *testing.T) {
	root := t.TempDir()
	withUserConfigDir(t, root)

	legacy := filepath.Join(root, legacyProfileDir)
	if err := os.MkdirAll(filepath.Join(legacy, "clipboard", "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "settings.json"), []byte(`{"saveFolder":"D:\\图片"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "clipboard", "clipboard.sqlite"), []byte("db"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "clipboard", "blobs", "a.blob"), []byte("bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	product := filepath.Join(root, productProfileDir)
	if err := migrateLegacyProfile(product); err != nil {
		t.Fatalf("迁移失败：%v", err)
	}
	for _, rel := range []string{"settings.json", filepath.Join("clipboard", "clipboard.sqlite"), filepath.Join("clipboard", "blobs", "a.blob")} {
		if _, err := os.Stat(filepath.Join(product, rel)); err != nil {
			t.Fatalf("迁移后缺少 %s：%v", rel, err)
		}
	}
	// 旧版原样不动。
	if data, err := os.ReadFile(filepath.Join(legacy, "clipboard", "clipboard.sqlite")); err != nil || string(data) != "db" {
		t.Fatalf("旧版文件被改动了：%q %v", data, err)
	}
}

// 产品目录已经有设置：再次启动不再覆盖，旧版后来改的内容也不会盖回去。
func TestMigrateLegacyProfileKeepsExisting(t *testing.T) {
	root := t.TempDir()
	withUserConfigDir(t, root)
	product := filepath.Join(root, productProfileDir)
	if err := os.MkdirAll(product, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(product, "settings.json"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(root, legacyProfileDir)
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "settings.json"), []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyProfile(product); err != nil {
		t.Fatalf("迁移失败：%v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(product, "settings.json")); string(data) != "keep" {
		t.Fatalf("已有设置被覆盖成 %q", data)
	}
}

// 旧版目录根本不存在：不报错，也不建空目录。
func TestMigrateLegacyProfileNoLegacy(t *testing.T) {
	root := t.TempDir()
	withUserConfigDir(t, root)
	product := filepath.Join(root, productProfileDir)
	if err := migrateLegacyProfile(product); err != nil {
		t.Fatalf("没有旧版时报错了：%v", err)
	}
	if _, err := os.Stat(filepath.Join(product, "settings.json")); err == nil {
		t.Fatal("没有旧版却写了设置文件")
	}
}

func withUserConfigDir(t *testing.T, root string) {
	t.Helper()
	old := userConfigDir
	userConfigDir = func() (string, error) { return root, nil }
	t.Cleanup(func() { userConfigDir = old })
}
