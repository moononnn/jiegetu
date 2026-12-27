package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// —— 后台诊断记录 ——
// 原版把长截图的每个阶段写成 JSONL，供排查时打开看。Go 版做一份自己的小号记录：
// 按天一个文件，只记关键阶段与固定字段，绝不写画面内容、剪贴板正文或文件路径以外的隐私。

// diagLog 是诊断记录器；零值可用。
type diagLog struct {
	mu   sync.Mutex
	file *os.File
	day  string

	// 限速：页面事件可能很密，每秒最多收这么多条，超过的丢弃。
	window time.Time
	budget int
}

var diag = &diagLog{}

// diagDir 返回诊断目录；自检与试验落在隔离目录，不碰产品目录。
func diagDir() (string, error) {
	if isolateProfile {
		base, err := userConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(base, previewProfileDir, "diagnostics"), nil
	}
	root, err := productProfileRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "diagnostics"), nil
}

// installCrashTrace 把 Go 运行时的致命崩溃输出（未恢复的 panic、fatal error 等）接到
// 诊断目录当天的 crash-YYYY-MM-DD.log。桌面 GUI 进程没有控制台，stderr 平时直接丢掉；
// 系统 WER 服务也可能停着，不接这一路的话崩了什么都不剩。失败只记诊断，不拦启动。
func installCrashTrace() (string, error) {
	dir, err := diagDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := "crash-" + time.Now().Format("2006-01-02") + ".log"
	target := filepath.Join(dir, name)
	file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", err
	}
	defer file.Close()
	// 每次启动先落一行，空文件也能看出来是哪一次接上的。
	_, _ = fmt.Fprintf(file, "=== 截个图 %s 启动，pid=%d，%s ===\n", appVersion, os.Getpid(), time.Now().Format(time.RFC3339))
	if err := debug.SetCrashOutput(file, debug.CrashOptions{}); err != nil {
		return "", err
	}
	return target, nil
}

// open 打开当天的文件；跨天或没有文件时新建一个。
func (d *diagLog) open() (*os.File, error) {
	dir, err := diagDir()
	if err != nil {
		return nil, err
	}
	day := time.Now().Format("2006-01-02")
	if d.file != nil && d.day == day {
		return d.file, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if d.file != nil {
		_ = d.file.Close()
		d.file = nil
	}
	file, err := os.OpenFile(filepath.Join(dir, "diag-"+day+".jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	d.file, d.day = file, day
	return file, nil
}

// Record 追加一条事件；写不进去就静默跳过，诊断不该拦主流程。
func (d *diagLog) Record(event string, fields map[string]any) {
	if event == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if now.Sub(d.window) >= time.Second {
		d.window = now
		d.budget = 200
	}
	if d.budget <= 0 {
		return
	}
	file, err := d.open()
	if err != nil {
		return
	}
	d.budget--
	record := make(map[string]any, len(fields)+2)
	for key, value := range fields {
		record[key] = value
	}
	record["ts"] = now.Format(time.RFC3339)
	record["event"] = event
	data, err := json.Marshal(record)
	if err != nil {
		return
	}
	_, _ = file.Write(append(data, '\n'))
}

// Latest 返回最近一份诊断文件；没有就返回空串。
func (d *diagLog) Latest() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	dir, err := diagDir()
	if err != nil {
		return ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	type candidate struct {
		path     string
		modified time.Time
	}
	var files []candidate
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		files = append(files, candidate{path: filepath.Join(dir, entry.Name()), modified: info.ModTime()})
	}
	if len(files) == 0 {
		return ""
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modified.After(files[j].modified) })
	return files[0].path
}

// close 关掉当前文件，退出时调用。
func (d *diagLog) close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.file != nil {
		_ = d.file.Close()
		d.file = nil
	}
}

// OpenDiagnostic 打开最近一份诊断文件；没有就先记一条再打开，免得点出来是空的。
func (svc *shotService) OpenDiagnostic() error {
	path := diag.Latest()
	if path == "" {
		diag.Record("diagnostic-opened", nil)
		path = diag.Latest()
	}
	if path == "" {
		return errors.New("还没有诊断记录")
	}
	mygo.Shell.ShowItemInFolder(path)
	return nil
}
