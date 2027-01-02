package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// clipboardHistoryFolderName 是选定的文件夹里建的子目录名，
// 免得把数据库和图片原件直接撒在人家桌面或整盘根上。
const clipboardHistoryFolderName = "截个图-剪贴板历史"

// clipboardHistoryDir 是设置页显示用的当前历史目录。
func (s *webShell) clipboardHistoryDir() string {
	dir, err := s.clipboardStoreDir()
	if err != nil {
		return ""
	}
	return dir
}

// clipboardHistoryCustom 报告用户是不是把历史改到了别处。
func (s *webShell) clipboardHistoryCustom() bool {
	return !isolateProfile && s.profile != nil && strings.TrimSpace(s.profile.state.Clipboard.HistoryDir) != ""
}

// setClipboardMove 记下搬家进度并推给设置页；传 nil 表示结束（进度条收起）。
func (s *webShell) setClipboardMove(progress *clipboardMoveProgress) {
	s.mu.Lock()
	s.clipboardMove = progress
	s.mu.Unlock()
	s.emitStatus()
}

// clipboardMoveNow 取一份当前的搬家进度；没在搬就是 nil。
func (s *webShell) clipboardMoveNow() *clipboardMoveProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clipboardMove == nil {
		return nil
	}
	copied := *s.clipboardMove
	return &copied
}

// ChooseClipboardFolder 让用户挑一个文件夹，把剪贴板历史整套搬过去。
// 选定文件夹下面会建「截个图-剪贴板历史」子目录，库里只放这个子目录。
func (svc *shotService) ChooseClipboardFolder() (shotState, error) {
	shell := svc.shell
	parent := shell.settingsWindow()
	if parent != nil && parent.IsDestroyed() {
		parent = nil
	}
	start := ""
	if dir, err := shell.clipboardStoreDir(); err == nil {
		start = filepath.Dir(dir)
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      parent,
		Title:       "选择剪贴板历史存放位置",
		Directory:   true,
		DefaultPath: start,
	})
	if err != nil {
		return shell.state(), err
	}
	if len(paths) == 0 {
		return shell.state(), nil
	}
	target := paths[0]
	if !strings.EqualFold(filepath.Base(target), clipboardHistoryFolderName) {
		target = filepath.Join(target, clipboardHistoryFolderName)
	}
	if err := svc.relocateClipboardHistory(target, true); err != nil {
		return shell.state(), err
	}
	return shell.state(), nil
}

// ResetClipboardFolder 把历史搬回默认目录（%APPDATA%\截个图\clipboard）。
func (svc *shotService) ResetClipboardFolder() (shotState, error) {
	shell := svc.shell
	target, err := shell.defaultClipboardStoreDir()
	if err != nil {
		return shell.state(), err
	}
	if err := svc.relocateClipboardHistory(target, false); err != nil {
		return shell.state(), err
	}
	return shell.state(), nil
}

// OpenClipboardFolder 在资源管理器里打开当前的历史目录。
func (svc *shotService) OpenClipboardFolder() error {
	dir, err := svc.shell.clipboardStoreDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return mygo.Shell.OpenPath(dir)
}

// relocateClipboardHistory 把剪贴板历史搬到 target。
// custom 为真时把 target 记进设置（自定义位置）；为假时清空设置（回到默认）。
// 先拷贝、验证、再改设置、切库，全部成功才删旧目录；中途失败退回原处，旧库原样。
func (svc *shotService) relocateClipboardHistory(target string, custom bool) error {
	shell := svc.shell
	if isolateProfile {
		return errors.New("预览配置不能改剪贴板历史位置")
	}
	if shell.profile == nil || shell.profile.file == "" || shell.profile.loadErr != nil {
		return errors.New("设置还没读进来，先重开一下截个图")
	}
	if !filepath.IsAbs(target) {
		return errors.New("请选择一个本机文件夹")
	}
	target = filepath.Clean(target)

	current, err := shell.clipboardStoreDir()
	if err != nil {
		return err
	}
	current = filepath.Clean(current)

	if samePath(current, target) {
		return errors.New("剪贴板历史已经在这个位置了")
	}
	if pathInside(current, target) || pathInside(target, current) {
		return errors.New("新位置和当前的历史目录不能互相包含，换一个文件夹")
	}

	// 目标目录可以是新的，若已存在就必须是空的：不覆盖、不合并别人已有的数据。
	if info, err := os.Stat(target); err == nil {
		if !info.IsDir() {
			return errors.New("这个位置不是文件夹")
		}
		entries, err := os.ReadDir(target)
		if err != nil {
			return fmt.Errorf("看不了这个文件夹：%w", err)
		}
		if len(entries) > 0 {
			return errors.New("这个文件夹里已经有东西了，挑个空文件夹")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("看不了这个文件夹：%w", err)
	}

	clip := shell.clipboard()
	// 开始搬之前先把进度条亮起来，别让人以为卡住了。
	_, totalBytes := treeSize(current)
	shell.setClipboardMove(&clipboardMoveProgress{Total: totalBytes, Percent: 0})
	defer shell.setClipboardMove(nil)
	// 先停监听，免得搬运时还有新的复制事件写进来。
	clip.stopRecorder()
	// 关掉当前库句柄（并在 close 时让 SQLite 把 WAL 归位），后面整个目录才拷得完整。
	clip.resetStore()

	rollback := func() {
		// 配置没动（或已改回）时，db() 会按设置重新打开原来的库。
		clip.resetStore()
		_, _ = clip.db()
		clip.syncRecorder()
	}

	if err := os.MkdirAll(target, 0o755); err != nil {
		rollback()
		return fmt.Errorf("新位置建不了文件夹：%w", err)
	}
	lastReport := time.Time{}
	if err := copyTreeProgress(current, target, func(done int64) {
		if time.Since(lastReport) < 120*time.Millisecond {
			return
		}
		lastReport = time.Now()
		percent := 100
		if totalBytes > 0 {
			percent = int(done * 100 / totalBytes)
			if percent > 99 {
				percent = 99
			}
		}
		shell.setClipboardMove(&clipboardMoveProgress{Done: done, Total: totalBytes, Percent: percent})
	}); err != nil {
		_ = os.RemoveAll(target)
		rollback()
		return fmt.Errorf("搬剪贴板历史失败：%w", err)
	}
	if err := sameTreeSize(current, target); err != nil {
		_ = os.RemoveAll(target)
		rollback()
		return fmt.Errorf("搬完核对不上，先留在原处：%w", err)
	}

	shell.setClipboardMove(&clipboardMoveProgress{Done: totalBytes, Total: totalBytes, Percent: 100})
	previous := shell.profile.state
	next := previous
	if custom {
		next.Clipboard.HistoryDir = target
	} else {
		next.Clipboard.HistoryDir = ""
	}
	if err := shell.saveSettings(next); err != nil {
		_ = os.RemoveAll(target)
		rollback()
		return errors.New("设置没保存成功，剪贴板历史还在原来的位置")
	}
	// 拷贝期间可能有别的调用方（定时清理、面板导出等）按旧设置又把旧库打开了，
	// 这里重新关一次，保证下面 db() 按新设置开新库，而不是拿到那个旧句柄。
	clip.resetStore()
	if _, err := clip.db(); err != nil {
		// 新库打不开：设置退回原样，清理新目录，重开旧库。
		_ = shell.saveSettings(previous)
		_ = os.RemoveAll(target)
		rollback()
		return fmt.Errorf("新位置的库打不开，已退回原处：%w", err)
	}
	clip.bumpRevision()
	clip.syncRecorder()
	// 清单跟着库搬：新目录下的 quick-panel.json 要用新位置的图片绝对路径。
	_, _ = clip.exportPanel()

	// 新库确认能用之后才删旧目录；删不掉就留着，不影响使用。
	leftover := false
	if err := os.RemoveAll(current); err != nil {
		leftover = true
	}
	message := "剪贴板历史已搬到 " + target + "。"
	if leftover {
		message = "剪贴板历史已搬到 " + target + "，旧目录没能完全清掉，可以手动删：" + current
	}
	shell.setStatus(message, false)
	return nil
}

// samePath 按 Windows 的规矩比路径：不分大小写，忽略末尾分隔符。
func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// resetStore 关掉当前库句柄、清掉上次打开失败的错误；下次 db() 按设置重新开。
func (svc *clipboardService) resetStore() {
	svc.mu.Lock()
	if svc.store != nil {
		_ = svc.store.Close()
		svc.store = nil
	}
	svc.storeErr = nil
	svc.mu.Unlock()
}

// pathInside 判断 child 是不是 parent 本身或它的子目录。
func pathInside(parent, child string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// copyTree 把 src 下的普通文件与目录原样复制到 dst；src 不存在算成功（还没历史可搬）。
func copyTree(src, dst string) error {
	return copyTreeProgress(src, dst, nil)
}

// copyTreeProgress 同 copyTree，每拷完一个文件把累计字节数报给 progress。
func copyTreeProgress(src, dst string, progress func(done int64)) error {
	info, err := os.Stat(src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("源位置不是文件夹：%s", src)
	}
	done := int64(0)
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dstPath := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(dstPath, 0o755)
		}
		if !entry.Type().IsRegular() {
			// 不跟符号链接/设备文件，历史库里本来也不该有。
			return nil
		}
		if err := copyRegularFile(path, dstPath); err != nil {
			return err
		}
		if info, infoErr := entry.Info(); infoErr == nil {
			done += info.Size()
			if progress != nil {
				progress(done)
			}
		}
		return nil
	})
}

func copyRegularFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// sameTreeSize 核对两份目录里的文件数与总字节数，防止半截拷贝。
func sameTreeSize(src, dst string) error {
	srcFiles, srcBytes := treeSize(src)
	dstFiles, dstBytes := treeSize(dst)
	if srcFiles != dstFiles || srcBytes != dstBytes {
		return fmt.Errorf("源 %d 个文件 %d 字节，新位置 %d 个文件 %d 字节", srcFiles, srcBytes, dstFiles, dstBytes)
	}
	return nil
}

func treeSize(root string) (files int, bytes int64) {
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		if info, infoErr := entry.Info(); infoErr == nil {
			files++
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes
}
