package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goapp/internal/settings"
)

func newLocationTestShell(t *testing.T) (*webShell, *clipboardService, string) {
	t.Helper()
	old := isolateProfile
	isolateProfile = false
	t.Cleanup(func() { isolateProfile = old })
	dir := t.TempDir()
	file := filepath.Join(dir, "settings.json")
	shell := &webShell{profile: &previewProfile{file: file, state: settings.Defaults()}}
	clip := newClipboardService(shell)
	t.Cleanup(func() {
		clip.resetStore()
		if activeClipboardService == clip {
			activeClipboardService = nil
		}
	})
	return shell, clip, dir
}

func TestClipboardStoreDirUsesCustomHistoryDir(t *testing.T) {
	shell, _, dir := newLocationTestShell(t)
	defaultDir, err := shell.clipboardStoreDir()
	if err != nil || filepath.Clean(defaultDir) != filepath.Join(dir, "clipboard") {
		t.Fatalf("默认历史目录不对：%q err=%v", defaultDir, err)
	}
	custom := filepath.Join(dir, "别处", "截个图-剪贴板历史")
	shell.profile.state.Clipboard.HistoryDir = custom
	got, err := shell.clipboardStoreDir()
	if err != nil || got != custom {
		t.Fatalf("设置里的自定义目录没生效：%q err=%v", got, err)
	}
	if !shell.clipboardHistoryCustom() {
		t.Fatal("设了自定义目录时 clipboardHistoryCustom 应为真")
	}
	// 预览/隔离配置不跟自定义目录走，避免自检写到用户的数据上。
	isolateProfile = true
	got, err = shell.clipboardStoreDir()
	if err != nil || got != defaultDir {
		t.Fatalf("隔离模式应回默认目录：%q err=%v", got, err)
	}
}

func TestRelocateClipboardHistoryMovesDataAndSettings(t *testing.T) {
	shell, clip, dir := newLocationTestShell(t)
	if _, err := clip.db(); err != nil {
		t.Fatalf("打开默认库失败：%v", err)
	}
	oldRoot, err := shell.clipboardStoreDir()
	if err != nil {
		t.Fatal(err)
	}
	blobDir := filepath.Join(oldRoot, "blobs")
	if err := os.MkdirAll(blobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	blob := filepath.Join(blobDir, "一件旧东西")
	if err := os.WriteFile(blob, []byte("旧的历史原件"), 0o600); err != nil {
		t.Fatal(err)
	}

	svc := &shotService{shell: shell}
	target := filepath.Join(dir, "新地方", clipboardHistoryFolderName)
	if err := svc.relocateClipboardHistory(target, true); err != nil {
		t.Fatalf("搬历史失败：%v", err)
	}
	if got := shell.profile.state.Clipboard.HistoryDir; got != target {
		t.Fatalf("内存里的历史目录没改：%q", got)
	}
	onDisk, err := settings.Load(filepath.Join(dir, "settings.json"))
	if err != nil || onDisk.Clipboard.HistoryDir != target {
		t.Fatalf("历史目录没落盘：%q err=%v", onDisk.Clipboard.HistoryDir, err)
	}
	if _, err := os.Stat(filepath.Join(target, "clipboard.sqlite")); err != nil {
		t.Fatalf("新位置没有数据库：%v", err)
	}
	if data, err := os.ReadFile(filepath.Join(target, "blobs", "一件旧东西")); err != nil || string(data) != "旧的历史原件" {
		t.Fatalf("旧数据没搬过去：%q err=%v", data, err)
	}
	if _, err := os.Stat(oldRoot); !os.IsNotExist(err) {
		t.Fatalf("旧目录应在成功后删掉：%v", err)
	}
	if clip.store == nil || !samePath(clip.store.Root(), target) {
		t.Fatalf("库没切到新位置：%v", clip.store)
	}
	if got, err := clip.db(); err != nil || !samePath(got.Root(), target) {
		t.Fatalf("搬完后的库打不开：%v err=%v", got, err)
	}
	if !shell.clipboardHistoryCustom() {
		t.Fatal("搬完后应报自定义位置")
	}
}

func TestRelocateClipboardHistoryRestoresDefault(t *testing.T) {
	shell, clip, dir := newLocationTestShell(t)
	custom := filepath.Join(dir, "自定义")
	shell.profile.state.Clipboard.HistoryDir = custom
	if _, err := clip.db(); err != nil {
		t.Fatalf("打开自定义库失败：%v", err)
	}
	svc := &shotService{shell: shell}
	if _, err := svc.ResetClipboardFolder(); err != nil {
		t.Fatalf("回默认失败：%v", err)
	}
	if shell.profile.state.Clipboard.HistoryDir != "" {
		t.Fatalf("回默认后设置里的历史目录应清空：%q", shell.profile.state.Clipboard.HistoryDir)
	}
	def, _ := shell.defaultClipboardStoreDir()
	if _, err := os.Stat(filepath.Join(def, "clipboard.sqlite")); err != nil {
		t.Fatalf("默认位置没有库：%v", err)
	}
	if _, err := os.Stat(custom); !os.IsNotExist(err) {
		t.Fatalf("自定义旧目录应已删掉：%v", err)
	}
}

func TestRelocateClipboardHistoryRejectsBadTargets(t *testing.T) {
	shell, clip, dir := newLocationTestShell(t)
	if _, err := clip.db(); err != nil {
		t.Fatal(err)
	}
	svc := &shotService{shell: shell}
	current, _ := shell.clipboardStoreDir()

	if err := svc.relocateClipboardHistory(current, true); err == nil {
		t.Fatal("原地搬应报错")
	}
	if err := svc.relocateClipboardHistory(filepath.Join(current, "里面"), true); err == nil {
		t.Fatal("搬进当前目录的子目录应报错")
	}
	if err := svc.relocateClipboardHistory(filepath.Dir(current), true); err == nil {
		t.Fatal("把父目录当目标应报错")
	}
	// 非空目录不接收，不合并别人的数据。
	nonEmpty := filepath.Join(dir, "已经有东西")
	if err := os.MkdirAll(nonEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "别人的文件"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.relocateClipboardHistory(nonEmpty, true); err == nil {
		t.Fatal("非空目录应报错")
	}
	// 搬失败时原库还在，还能读。
	if shell.profile.state.Clipboard.HistoryDir != "" {
		t.Fatal("失败的搬运不应改设置")
	}
	if st, err := clip.db(); err != nil || !samePath(st.Root(), current) {
		t.Fatalf("失败的搬运不应动原库：%v err=%v", st, err)
	}
}

func TestClipboardMoveProgressInState(t *testing.T) {
	shell, _, _ := newLocationTestShell(t)
	if got := shell.state().ClipboardMove; got != nil {
		t.Fatalf("没在搬时不应有进度：%+v", got)
	}
	shell.setClipboardMove(&clipboardMoveProgress{Done: 5, Total: 10, Percent: 50})
	got := shell.state().ClipboardMove
	if got == nil || got.Done != 5 || got.Total != 10 || got.Percent != 50 {
		t.Fatalf("进度没进状态：%+v", got)
	}
	shell.setClipboardMove(nil)
	if got := shell.state().ClipboardMove; got != nil {
		t.Fatalf("搬完应清掉进度：%+v", got)
	}
}

func TestCopyTreeProgressReportsBytes(t *testing.T) {
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "a"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "b"), []byte("123"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	var seen []int64
	if err := copyTreeProgress(src, dst, func(done int64) { seen = append(seen, done) }); err != nil {
		t.Fatalf("复制失败：%v", err)
	}
	if len(seen) != 2 || seen[len(seen)-1] != 8 {
		t.Fatalf("进度回调不对：%v", seen)
	}
	var total int64
	for _, n := range seen {
		if n <= total {
			t.Fatalf("累计字节应递增：%v", seen)
		}
		total = n
	}
}

func TestCopyTreeAndTreeSize(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "blobs", "a"), []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "clipboard.sqlite"), []byte("db"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "新地方")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyTree(src, dst); err != nil {
		t.Fatalf("复制失败：%v", err)
	}
	if err := sameTreeSize(src, dst); err != nil {
		t.Fatalf("大小核对失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(dst, "多出来的"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sameTreeSize(src, dst); err == nil {
		t.Fatal("多出文件时核对应报错")
	}
	// 源目录不存在算没事可搬。
	if err := copyTree(filepath.Join(src, "没这个目录"), filepath.Join(t.TempDir(), "x")); err != nil {
		t.Fatalf("源目录不存在不应报错：%v", err)
	}
}

func TestPathHelpers(t *testing.T) {
	if !samePath(`C:\A\b`, `c:\a\B\`) {
		t.Fatal("samePath 应不分大小写并忽略末尾分隔符")
	}
	if samePath(`C:\A`, `C:\A\b`) {
		t.Fatal("子目录不算同一路径")
	}
	if !pathInside(`C:\A`, `C:\A\b`) || !pathInside(`C:\A`, `C:\A`) {
		t.Fatal("pathInside 判断不对")
	}
	if pathInside(`C:\A`, `C:\AB`) {
		t.Fatal("前缀相同但不是子目录")
	}
	if pathInside(`C:\A`, `D:\A`) {
		t.Fatal("不同盘不算包含")
	}
	if !strings.EqualFold(clipboardHistoryFolderName, "截个图-剪贴板历史") {
		t.Fatal("子目录名不能动，用户已经见过这个夹子")
	}
}
