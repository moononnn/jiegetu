package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"goapp/internal/settings"
)

// previewProfileDir 是预览配置的固定独立目录，和日用版 APPDATA 配置分开。
const previewProfileDir = "Jiegetu-Go-Preview"

// 单独构建的验收版保留全局热键、录制、便签墙等真实交互，但使用空白的独立库。
// 由 build-portable.ps1 -Trial 写入二进制，双击即可，不依赖工作目录或外部标记。
var trialBuild string

const trialProfileDir = "Jiegetu-Go-Trial"

// 产品目录与旧版（Electron）目录：新版首次启动时把旧版的设置与剪贴板库
// 复制一份过来，原件不动；她打开就能看到自己的历史与便签墙。
const (
	productProfileDir = "截个图"
	legacyProfileDir  = "截个长 · 捕获验证"
)

// userConfigDir 只在测试里替换成隔离根；生产固定使用 os.UserConfigDir。
var userConfigDir = os.UserConfigDir

type previewProfile struct {
	file    string
	state   settings.Settings
	loadErr error
}

func settingsPathIn(dir string) (string, error) {
	base, err := userConfigDir()
	if err != nil {
		return "", fmt.Errorf("设置目录不可用：%w", err)
	}
	return filepath.Join(base, dir, "settings.json"), nil
}

func previewSettingsPath() (string, error) { return settingsPathIn(previewProfileDir) }

// productProfileRoot 是产品自己的数据目录（设置与剪贴板库都在它下面）。
func productProfileRoot() (string, error) {
	base, err := userConfigDir()
	if err != nil {
		return "", fmt.Errorf("设置目录不可用：%w", err)
	}
	if trialBuild == "isolated" {
		return filepath.Join(base, trialProfileDir), nil
	}
	return filepath.Join(base, productProfileDir), nil
}

// migrateLegacyProfile 在首次启动时把旧版数据复制到产品目录。
// 只读旧版、只写新版；产品目录里已经有设置就完全不动。
func migrateLegacyProfile(root string) error {
	if _, err := os.Stat(filepath.Join(root, "settings.json")); err == nil {
		return nil
	}
	base, err := userConfigDir()
	if err != nil {
		return err
	}
	legacy := filepath.Join(base, legacyProfileDir)
	if _, err := os.Stat(legacy); err != nil {
		return nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("创建数据目录失败：%w", err)
	}
	if data, err := os.ReadFile(filepath.Join(legacy, "settings.json")); err == nil {
		if err := os.WriteFile(filepath.Join(root, "settings.json"), data, 0o644); err != nil {
			return fmt.Errorf("迁移设置失败：%w", err)
		}
	}
	// 剪贴板库（含原件与缩略图）整目录搬一份副本。
	return copyProfileTree(filepath.Join(legacy, "clipboard"), filepath.Join(root, "clipboard"))
}

// copyProfileTree 递归复制；目标里已存在的同名文件不覆盖。
func copyProfileTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		target := filepath.Join(dst, entry.Name())
		if _, err := os.Stat(target); err == nil {
			continue
		}
		if err := copyProfileTree(filepath.Join(src, entry.Name()), target); err != nil {
			return err
		}
	}
	return nil
}

// packagedExe 判断现在跑的是不是装好／打好包的形态：exe 旁边就有 renderer 与 native，
// 而不是 `go run` 的临时目录或 goapp 里的开发产物。
func packagedExe() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	lower := strings.ToLower(exe)
	if strings.Contains(lower, "go-build") || strings.Contains(lower, `\goapp\`) {
		return false
	}
	dir := filepath.Dir(exe)
	if _, err := os.Stat(filepath.Join(dir, "renderer", "index.html")); err != nil {
		return false
	}
	return true
}

// productSettingsPath 是产品目录里的设置文件；首次启动前先把旧版数据搬一份过来。
func productSettingsPath() (string, error) {
	root, err := productProfileRoot()
	if err != nil {
		return "", err
	}
	if trialBuild == "isolated" {
		return filepath.Join(root, "settings.json"), os.MkdirAll(root, 0700)
	}
	if err := migrateLegacyProfile(root); err != nil {
		// 迁移失败不拦启动：新数据目录照样能用，只是看不到旧历史。
		log.Printf("迁移旧版数据失败：%v", err)
	}
	return filepath.Join(root, "settings.json"), nil
}

// newPreviewProfile 只在显式 -profile 时调用；未启用直接返回 nil，不碰任何配置路径。
func newPreviewProfile(enabled bool) (*previewProfile, error) {
	if !enabled {
		return nil, nil
	}
	file, err := previewSettingsPath()
	if err != nil {
		return nil, err
	}
	return loadPreviewProfile(file), nil
}

// loadPreviewProfile 只读 Load：缺文件得到默认值，权限或 I/O 失败记录在 loadErr。
func loadPreviewProfile(file string) *previewProfile {
	state, err := settings.Load(file)
	return &previewProfile{file: file, state: state, loadErr: err}
}

// initialRounded 决定新选区、新抓帧的初始当前圆角；未启用预览配置时保持旧的“关”。
func (a *app) initialRounded() bool {
	if a.profile == nil {
		return false
	}
	return a.profile.state.RoundedOutput
}

// saveDefaultRounded 由「默认圆角」切换的显式点击触发：异步建隔离目录并保存，
// 成功后提交内存；失败只回滚界面开关并让错误可见，当次选区不变。
func (a *app) saveDefaultRounded() {
	if a.profile == nil || a.profile.loadErr != nil {
		return
	}
	if a.savingDefault {
		// 上一次保存还未回执：撤销刚被切换改掉的显示值，不并发再写。
		a.defaultRounded = !a.defaultRounded
		return
	}
	desired := a.defaultRounded
	state := a.profile.state
	previous := state.RoundedOutput
	state.RoundedOutput = desired
	file := a.profile.file
	post := a.postUpdate
	if post == nil {
		return
	}
	a.savingDefault, a.busy = true, true
	a.status = "正在保存默认圆角…"
	go func() {
		err := writePreviewState(file, state)
		post(func() {
			a.savingDefault, a.busy = false, false
			if err != nil {
				a.defaultRounded = previous
				a.status = "默认圆角未保存：" + err.Error()
				return
			}
			a.profile.state = state
			a.status = "已保存默认圆角"
		})
	}()
}

// writePreviewState 只在显式点击后调用，负责创建隔离目录并原子写入。
func writePreviewState(file string, state settings.Settings) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return fmt.Errorf("创建设置目录失败：%w", err)
	}
	if err := settings.Save(file, state); err != nil {
		return err
	}
	return nil
}
