package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"

	"goapp/internal/settings"
)

// hotkeySpy 记录全局键的注册/注销顺序，并可按 accelerator 让注册失败。
type hotkeySpy struct {
	events  []string
	regErrs map[string]error
}

func (h *hotkeySpy) register(acc string, _ mygo.GlobalShortcutOptions, _ func()) error {
	h.events = append(h.events, "reg:"+acc)
	return h.regErrs[acc]
}

func (h *hotkeySpy) unregister(acc string) {
	h.events = append(h.events, "unreg:"+acc)
}

func (h *hotkeySpy) joined() string { return strings.Join(h.events, ",") }

// stubClipboardHotkeys 把全局键注入点换成 spy，测试结束还原。
func stubClipboardHotkeys(t *testing.T) *hotkeySpy {
	t.Helper()
	oldReg, oldUnreg := registerGlobalShortcut, unregisterGlobalShortcut
	spy := &hotkeySpy{regErrs: map[string]error{}}
	registerGlobalShortcut = spy.register
	unregisterGlobalShortcut = spy.unregister
	t.Cleanup(func() { registerGlobalShortcut, unregisterGlobalShortcut = oldReg, oldUnreg })
	return spy
}

// newClipboardHotkeyShell 造一个隔离设置文件的壳，默认截图键 F1、剪贴板键 Ctrl+Alt+V。
func newClipboardHotkeyShell(t *testing.T) (*webShell, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "settings.json")
	state := settings.Defaults()
	state.Hotkey = "F1"
	state.Clipboard.Hotkey = "Ctrl+Alt+V"
	if err := settings.Save(file, state); err != nil {
		t.Fatal(err)
	}
	return &webShell{profile: &previewProfile{file: file, state: state}}, file
}

// 同一颗键重复注册直接 no-op，状态报真实注册。
func TestRegisterClipboardHotkeyRegistersAndDuplicateIsNoOp(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("首次注册应成功")
	}
	if shell.clipHk == nil || shell.clipHk.acc != "Ctrl+Alt+V" {
		t.Fatalf("clipHk = %+v", shell.clipHk)
	}
	if !shell.state().Clipboard.HotkeyRegistered {
		t.Fatal("状态应报剪贴板键已注册")
	}
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("重复注册同键应成功")
	}
	if got := spy.joined(); got != "reg:Ctrl+Alt+V" {
		t.Fatalf("重复注册动了全局键：%s", got)
	}
}

// 剪贴板键不能占用截图键，也不该动全局键。
func TestRegisterClipboardHotkeyRefusesScreenshotKey(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	shell.profile.state.Hotkey = "Ctrl+Alt+V"
	if shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("剪贴板键不能占用截图键")
	}
	if shell.clipHk != nil {
		t.Fatal("冲突时不应留下 controller")
	}
	if len(spy.events) != 0 {
		t.Fatalf("不该动全局键：%s", spy.joined())
	}
}

// 抢不到新键时保留原来的注册。
func TestRegisterClipboardHotkeyConflictKeepsOldRegistration(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("首次注册应成功")
	}
	spy.regErrs["Ctrl+Alt+B"] = errors.New("已被占用")
	if shell.registerClipboardHotkey("Ctrl+Alt+B") {
		t.Fatal("被占用的键不该注册成功")
	}
	if shell.clipHk == nil || shell.clipHk.acc != "Ctrl+Alt+V" {
		t.Fatalf("旧注册应保留：%+v", shell.clipHk)
	}
	if got := spy.joined(); got != "reg:Ctrl+Alt+V,reg:Ctrl+Alt+B" {
		t.Fatalf("事件 = %s", got)
	}
}

// 无租约直接改键：冲突时设置与旧注册都保留。
func TestSetClipboardHotkeyConflictKeepsSettingsAndRegistration(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, file := newClipboardHotkeyShell(t)
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("首次注册应成功")
	}
	spy.regErrs["Ctrl+Alt+B"] = errors.New("已被占用")
	svc := &shotService{shell: shell}
	if _, err := svc.SetClipboardHotkey("Ctrl+Alt+B", ""); err == nil {
		t.Fatal("冲突应报错")
	}
	if shell.profile.state.Clipboard.Hotkey != "Ctrl+Alt+V" {
		t.Fatalf("内存设置被改了：%s", shell.profile.state.Clipboard.Hotkey)
	}
	if shell.clipHk == nil || shell.clipHk.acc != "Ctrl+Alt+V" {
		t.Fatalf("旧注册应保留：%+v", shell.clipHk)
	}
	onDisk, err := settings.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.Clipboard.Hotkey != "Ctrl+Alt+V" {
		t.Fatalf("磁盘设置被改了：%s", onDisk.Clipboard.Hotkey)
	}
}

// 无租约直接改键：写盘失败时设置与旧注册都保留，刚抢的新键撤掉。
func TestSetClipboardHotkeySaveFailureKeepsSettingsAndRegistration(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, file := newClipboardHotkeyShell(t)
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("首次注册应成功")
	}
	// 让写盘必然失败：把父目录位置占成一个普通文件。
	blocker := filepath.Join(filepath.Dir(file), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell.profile.file = filepath.Join(blocker, "settings.json")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	svc := &shotService{shell: shell}
	if _, err := svc.SetClipboardHotkey("Ctrl+Alt+B", ""); err == nil {
		t.Fatal("写盘失败应报错")
	}
	if shell.profile.state.Clipboard.Hotkey != "Ctrl+Alt+V" {
		t.Fatalf("内存设置被改了：%s", shell.profile.state.Clipboard.Hotkey)
	}
	if shell.clipHk == nil || shell.clipHk.acc != "Ctrl+Alt+V" {
		t.Fatalf("旧注册应保留：%+v", shell.clipHk)
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("磁盘设置被改了")
	}
	joined := spy.joined()
	if !strings.Contains(joined, "reg:Ctrl+Alt+B") || !strings.Contains(joined, "unreg:Ctrl+Alt+B") {
		t.Fatalf("新键应撤回：%s", joined)
	}
	if strings.Contains(joined, "unreg:Ctrl+Alt+V") {
		t.Fatalf("旧键不该被卸：%s", joined)
	}
}

// 成功路径：先抢新键、写盘，再卸旧键。
func TestSetClipboardHotkeySuccessRegistersBeforeSaveAndReplaces(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, file := newClipboardHotkeyShell(t)
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("首次注册应成功")
	}
	svc := &shotService{shell: shell}
	if _, err := svc.SetClipboardHotkey("Ctrl+Alt+B", ""); err != nil {
		t.Fatalf("保存应成功：%v", err)
	}
	if shell.profile.state.Clipboard.Hotkey != "Ctrl+Alt+B" {
		t.Fatalf("内存设置 = %s", shell.profile.state.Clipboard.Hotkey)
	}
	if shell.clipHk == nil || shell.clipHk.acc != "Ctrl+Alt+B" {
		t.Fatalf("clipHk = %+v", shell.clipHk)
	}
	onDisk, err := settings.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if onDisk.Clipboard.Hotkey != "Ctrl+Alt+B" {
		t.Fatalf("磁盘设置 = %s", onDisk.Clipboard.Hotkey)
	}
	joined := spy.joined()
	regNew := strings.Index(joined, "reg:Ctrl+Alt+B")
	unregOld := strings.Index(joined, "unreg:Ctrl+Alt+V")
	if regNew < 0 || unregOld < 0 || regNew > unregOld {
		t.Fatalf("应先抢新键再卸旧键：%s", joined)
	}
}

// 剪贴板改键租约只暂停剪贴板键，截图键保持注册；取消后恢复剪贴板键。
func TestClipboardLeasePausesOnlyClipboardKey(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	if err := shell.registerHotkey("F1"); err != nil {
		t.Fatal(err)
	}
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("剪贴板键应注册成功")
	}
	reply, err := shell.beginLease("clipboard")
	if err != nil {
		t.Fatal(err)
	}
	if reply.Token == "" {
		t.Fatal("应有 token")
	}
	if shell.clipHk != nil {
		t.Fatal("剪贴板键应被暂停")
	}
	if shell.hk == nil || shell.hk.acc != "F1" {
		t.Fatalf("截图键不该被暂停：%+v", shell.hk)
	}
	state := shell.state()
	if !state.HotkeyRegistered {
		t.Fatal("截图键仍注册，状态不该报未注册")
	}
	if state.Clipboard.HotkeyRegistered {
		t.Fatal("剪贴板键暂停中，状态不该报已注册")
	}
	if !state.Clipboard.HotkeyEditing {
		t.Fatal("剪贴板行应在编辑中")
	}
	joined := spy.joined()
	if strings.Contains(joined, "unreg:F1") {
		t.Fatalf("租约误卸截图键：%s", joined)
	}
	if !strings.Contains(joined, "unreg:Ctrl+Alt+V") {
		t.Fatalf("租约应卸剪贴板键：%s", joined)
	}
	shell.endHotkeyLease("page")
	if shell.clipHk == nil || shell.clipHk.acc != "Ctrl+Alt+V" {
		t.Fatalf("取消后应恢复剪贴板键：%+v", shell.clipHk)
	}
	if shell.hk == nil || shell.hk.acc != "F1" {
		t.Fatalf("截图键应始终还在：%+v", shell.hk)
	}
}

// 租约内保存成功：清租约、换到新键。
func TestClipboardLeaseSaveCommits(t *testing.T) {
	stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("首次注册应成功")
	}
	reply, err := shell.beginLease("clipboard")
	if err != nil {
		t.Fatal(err)
	}
	svc := &shotService{shell: shell}
	if _, err := svc.SetClipboardHotkey("Ctrl+Alt+B", reply.Token); err != nil {
		t.Fatalf("租约内保存应成功：%v", err)
	}
	if shell.lease != nil {
		t.Fatal("保存后应清掉租约")
	}
	if shell.clipHk == nil || shell.clipHk.acc != "Ctrl+Alt+B" {
		t.Fatalf("clipHk = %+v", shell.clipHk)
	}
	if shell.profile.state.Clipboard.Hotkey != "Ctrl+Alt+B" {
		t.Fatalf("设置 = %s", shell.profile.state.Clipboard.Hotkey)
	}
}

// 租约内写盘失败：保留设置与租约，取消后恢复旧键。
func TestClipboardLeaseSaveFailureCancelRestoresOld(t *testing.T) {
	stubClipboardHotkeys(t)
	shell, file := newClipboardHotkeyShell(t)
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("首次注册应成功")
	}
	reply, err := shell.beginLease("clipboard")
	if err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(filepath.Dir(file), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell.profile.file = filepath.Join(blocker, "settings.json")
	svc := &shotService{shell: shell}
	if _, err := svc.SetClipboardHotkey("Ctrl+Alt+B", reply.Token); err == nil {
		t.Fatal("写盘失败应报错")
	}
	if shell.lease == nil {
		t.Fatal("失败后租约应保留")
	}
	if shell.profile.state.Clipboard.Hotkey != "Ctrl+Alt+V" {
		t.Fatalf("设置被改了：%s", shell.profile.state.Clipboard.Hotkey)
	}
	shell.endHotkeyLease("cancel")
	if shell.clipHk == nil || shell.clipHk.acc != "Ctrl+Alt+V" {
		t.Fatalf("取消后应恢复旧键：%+v", shell.clipHk)
	}
}

// 租约内冲突：不留新键，取消后恢复旧键。
func TestClipboardLeaseConflictCancelRestoresOld(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("首次注册应成功")
	}
	reply, err := shell.beginLease("clipboard")
	if err != nil {
		t.Fatal(err)
	}
	spy.regErrs["Ctrl+Alt+B"] = errors.New("已被占用")
	svc := &shotService{shell: shell}
	if _, err := svc.SetClipboardHotkey("Ctrl+Alt+B", reply.Token); err == nil {
		t.Fatal("冲突应报错")
	}
	if shell.lease == nil {
		t.Fatal("冲突后租约应保留")
	}
	if shell.clipHk != nil {
		t.Fatal("冲突后不该留下新键")
	}
	shell.endHotkeyLease("cancel")
	if shell.clipHk == nil || shell.clipHk.acc != "Ctrl+Alt+V" {
		t.Fatalf("取消后应恢复旧键：%+v", shell.clipHk)
	}
}

// 退出只卸自己的键，不恢复租约。
func TestQuitUnregistersClipboardKeyWithoutRestore(t *testing.T) {
	stubDiagFile(t)
	spy := stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	if err := shell.registerHotkey("F1"); err != nil {
		t.Fatal(err)
	}
	if !shell.registerClipboardHotkey("Ctrl+Alt+V") {
		t.Fatal("剪贴板键应注册成功")
	}
	shell.beforeQuit(&mygo.QuitEvent{})
	if shell.clipHk != nil {
		t.Fatal("退出应卸掉剪贴板键")
	}
	if shell.hk != nil {
		t.Fatal("退出应卸掉截图键")
	}
	joined := spy.joined()
	if !strings.Contains(joined, "unreg:Ctrl+Alt+V") || !strings.Contains(joined, "unreg:F1") {
		t.Fatalf("退出应卸自己的键：%s", joined)
	}
}

// 启动注册：自检模式不抢全局键，正常模式两颗键都注册。
func TestStartupHotkeysRespectIsolateProfile(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	old := isolateProfile
	t.Cleanup(func() { isolateProfile = old })
	isolateProfile = true
	shell.registerStartupHotkeys()
	if len(spy.events) != 0 {
		t.Fatalf("自检模式不该抢全局键：%s", spy.joined())
	}
	isolateProfile = false
	shell.registerStartupHotkeys()
	joined := spy.joined()
	if !strings.Contains(joined, "reg:F1") || !strings.Contains(joined, "reg:Ctrl+Alt+V") {
		t.Fatalf("启动应注册两颗键：%s", joined)
	}
}

// 截图键重复注册同键 no-op，避免 Retry 把已注册的键卸掉。
func TestRegisterHotkeySameKeyIsNoOp(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	if err := shell.registerHotkey("F1"); err != nil {
		t.Fatal(err)
	}
	if err := shell.registerHotkey("F1"); err != nil {
		t.Fatalf("重复注册同键应 no-op：%v", err)
	}
	if got := spy.joined(); got != "reg:F1" {
		t.Fatalf("重复注册动了全局键：%s", got)
	}
}

// 已注册时 Retry 直接成功，不动全局键。
func TestRetryHotkeyNoOpsWhenAlreadyRegistered(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	if err := shell.registerHotkey("F1"); err != nil {
		t.Fatal(err)
	}
	svc := &shotService{shell: shell}
	if _, err := svc.RetryHotkey(); err != nil {
		t.Fatalf("已注册时重试应成功：%v", err)
	}
	if got := spy.joined(); got != "reg:F1" {
		t.Fatalf("重试不该动全局键：%s", got)
	}
}
