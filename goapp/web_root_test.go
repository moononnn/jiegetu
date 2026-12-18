package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultWebRootPrefersPortableAssets(t *testing.T) {
	repo, portable := t.TempDir(), t.TempDir()
	for _, root := range []string{repo, portable} {
		renderer := filepath.Join(root, "renderer")
		if err := os.Mkdir(renderer, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(renderer, "index.html"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ cwd, exe, want string }{
		{repo, filepath.Join(portable, "截个图.exe"), portable},
		{filepath.Join(repo, "goapp"), filepath.Join(t.TempDir(), "test.exe"), repo},
		{"", filepath.Join(repo, "goapp", "test.exe"), repo},
	} {
		got, err := defaultWebRoot(tc.cwd, tc.exe)
		if err != nil || got != tc.want {
			t.Fatalf("defaultWebRoot(%q, %q) = %q, %v; want %q", tc.cwd, tc.exe, got, err, tc.want)
		}
	}
}
