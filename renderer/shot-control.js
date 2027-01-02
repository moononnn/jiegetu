'use strict';
const hotkeyBadge = document.querySelector('#hotkey-badge');
const hotkeyButton = document.querySelector('#hotkey-button');
const hotkeyHelp = document.querySelector('#hotkey-help');
const hotkeyDisplay = document.querySelector('#hotkey-display');
// 改键编辑器（UI 作者提供的容器与按钮；旧页面没有时“更改”会就地提示而不是暂停快捷键）。
const hotkeyEditor = document.querySelector('#hotkey-editor');
const hotkeyCapture = document.querySelector('#hotkey-capture');
const hotkeySave = document.querySelector('#hotkey-save');
const hotkeyCancel = document.querySelector('#hotkey-cancel');
const autoLaunch = document.querySelector('#auto-launch');
const pauseFullscreen = document.querySelector('#pause-fullscreen');
const roundedOutput = document.querySelector('#rounded-output');
// 剪贴板行：记录开关、打开历史、独立的改键编辑器。
const clipboardEnabled = document.querySelector('#clipboard-enabled');
const stashEnabled = document.querySelector('#stash-enabled');
const clipboardPhase = document.querySelector('#clipboard-phase');
const openClipboard = document.querySelector('#open-clipboard');
const clipHotkeyDisplay = document.querySelector('#clip-hotkey-display');
const clipHotkeyButton = document.querySelector('#clip-hotkey-button');
const clipHotkeyHelp = document.querySelector('#clip-hotkey-help');
const clipHotkeyEditor = document.querySelector('#clip-hotkey-editor');
const clipHotkeyCapture = document.querySelector('#clip-hotkey-capture');
const clipHotkeySave = document.querySelector('#clip-hotkey-save');
const clipHotkeyCancel = document.querySelector('#clip-hotkey-cancel');
const saveFolder = document.querySelector('#save-folder');
// 剪贴板历史位置：显示当前目录，可搬到别的文件夹或恢复默认。
const clipboardFolder = document.querySelector('#clipboard-folder');
const chooseClipboardFolder = document.querySelector('#choose-clipboard-folder');
const openClipboardFolder = document.querySelector('#open-clipboard-folder');
const resetClipboardFolder = document.querySelector('#reset-clipboard-folder');
const clipboardMove = document.querySelector('#clipboard-move');
const clipboardMoveFill = document.querySelector('#clipboard-move-fill');
const clipboardMoveText = document.querySelector('#clipboard-move-text');
// 更新与反馈：检查更新按钮、自动检查开关、新版本横幅与 GitHub 反馈入口。
const updateBanner = document.querySelector('#update-banner');
const updateBannerVersion = document.querySelector('#update-banner-version');
const updateBannerCurrent = document.querySelector('#update-banner-current');
const updateDownload = document.querySelector('#update-download');
const updateLater = document.querySelector('#update-later');
const updateStatus = document.querySelector('#update-status');
const checkUpdate = document.querySelector('#check-update');
const openUpdate = document.querySelector('#open-update');
const autoUpdate = document.querySelector('#auto-update');
const openIssues = document.querySelector('#open-issues');
const openRepo = document.querySelector('#open-repo');
let updateCheckPending = false;
let autoUpdatePending = false;
const shotStatus = document.querySelector('#shot-status');
const take = document.querySelector('#take');
const retry = document.querySelector('#retry');
const openLast = document.querySelector('#open-last');
// 界面主题：三个真实 button，互斥 aria-pressed；请求在飞时按钮临时禁用，状态回包不抢正在提交的选择。
const themeButtons = [...document.querySelectorAll('[data-theme-source]')];
let themePending = false;
// 便签墙呼出键：跟截图热键同一套录入方式，但这个键是「按住再拖鼠标」，
// 所以光一个修饰键也算合法；只在页面里录，不需要让主进程暂停别的键。
const wallDisplay = document.querySelector('#wall-hotkey-display');
const wallButton = document.querySelector('#wall-hotkey-button');
const wallHelp = document.querySelector('#wall-hotkey-help');
const wallEditor = document.querySelector('#wall-hotkey-editor');
const wallCapture = document.querySelector('#wall-hotkey-capture');
const wallSave = document.querySelector('#wall-hotkey-save');
const wallCancel = document.querySelector('#wall-hotkey-cancel');
let wallEdit = null;
let wallSaving = false;
const WALL_HELP = '按住这个键再拖鼠标，便签墙就从落点铺开。只按 Ctrl 这类修饰键也行，也可以带主键。Esc 取消。';

let lastState;
// 改键状态：hotkeyEdit 只在录入中非空；begin 在飞/回包前已取消/保存中各自一个标记。
let hotkeyEdit = null;
let hotkeyBeginPending = false;
let hotkeyCancelPending = false;
let hotkeySaving = false;
// 剪贴板那一行自己一套，和截图改键互斥（主进程一轮只租一个键）。
let clipEdit = null;
let clipBeginPending = false;
let clipCancelPending = false;
let clipSaving = false;
let clipTogglePending = false;
let stashTogglePending = false;
// 页面在飞请求计数：只用于关闭后回收复核，不改变按钮禁用状态。
let pendingOps = 0;
function trackOp(work) {
  pendingOps += 1;
  let promise;
  try { promise = Promise.resolve(typeof work === 'function' ? work() : work); }
  catch (error) { pendingOps -= 1; throw error; }
  return promise.finally(() => { pendingOps -= 1; });
}

const DEFAULT_HELP = '点击后按新组合键，Esc 取消。';
const reportError = error => {
  shotStatus.textContent = `未完成：${error.message}`;
  shotStatus.classList.add('warning');
};
const helpText = text => setHelp(text, false);

function paintTheme(source) {
  const value = ['system', 'light', 'dark'].includes(source) ? source : 'system';
  for (const button of themeButtons) button.setAttribute('aria-pressed', String(button.dataset.themeSource === value));
}

async function chooseTheme(button) {
  const source = button?.dataset?.themeSource;
  if (!source || themePending || button.disabled) return;
  themePending = true;
  for (const item of themeButtons) item.disabled = true;
  // 先按用户的选择回填（主进程几乎同步生效）：待存档期间别的状态回包也不会把它抢回去。
  paintTheme(source);
  try {
    const next = await trackOp(window.shot.setTheme(source));
    themePending = false;      // 先解开，再让 showState 正常回填成功的值
    if (next && next.theme) showState(next);
    else {
      // 兼容只回主题状态的主进程：不能把它塞进 showState，否则其它开关会被缺失字段清掉。
      if (next && next.source) paintTheme(next.source);
      if (lastState) lastState = { ...lastState, theme: next && next.source ? next : { source } };
    }
  } catch (error) {
    // 失败回显旧态并提示：保存没成功就不能假装已经换了主题。
    paintTheme(lastState?.theme?.source);
    reportError(error);
  } finally {
    themePending = false;
    for (const item of themeButtons) item.disabled = false;
  }
}

for (const button of themeButtons) button.addEventListener('click', () => chooseTheme(button));

function paintWallHotkey(value) {
  if (wallDisplay) wallDisplay.textContent = String(value || 'Ctrl').split('+').join(' + ');
}

function setWallHelp(text, warning = false) {
  if (!wallHelp) return;
  wallHelp.textContent = text;
  wallHelp.classList.toggle('warning', warning === true);
}

function syncWallControls() {
  const editing = Boolean(wallEdit);
  if (wallSave) wallSave.disabled = !(editing && wallEdit.candidate) || wallSaving;
  if (wallCancel) wallCancel.disabled = wallSaving;
  if (wallCapture) wallCapture.disabled = wallSaving;
  if (wallButton) wallButton.disabled = wallSaving || editing;
  if (wallButton) wallButton.setAttribute('aria-expanded', String(editing));
}

function openWallEditor() {
  wallEdit = { candidate: null };
  if (wallEditor) wallEditor.hidden = false;
  if (wallCapture) {
    wallCapture.textContent = '按下新的组合键…';
    wallCapture.classList.add('recording');
  }
  setWallHelp('按下新的组合键；只按 Ctrl 这类修饰键也可以。Enter 保存，Esc 取消。');
  syncWallControls();
  try { wallCapture?.focus({ preventScroll: true }); } catch { /* 聚焦失败仍可点按钮。 */ }
}

function closeWallEditor({ focusButton = true } = {}) {
  wallEdit = null;
  if (wallEditor) wallEditor.hidden = true;
  if (wallCapture) wallCapture.classList.remove('recording');
  syncWallControls();
  if (focusButton) { try { wallButton?.focus({ preventScroll: true }); } catch { /* 忽略。 */ } }
}

async function saveWallHotkey() {
  if (!wallEdit?.candidate || wallSaving) return;
  const candidate = wallEdit.candidate;
  wallSaving = true;
  syncWallControls();
  try {
    const next = await trackOp(window.shot.setWallHotkey(candidate));
    closeWallEditor({ focusButton: false });
    showState(next);
    setWallHelp(`已经生效：按住 ${candidate.split('+').join(' + ')} 再拖鼠标。`);
  } catch (error) {
    setWallHelp(`没能保存：${error.message}；可以再试或取消（Esc）。`, true);
  } finally {
    wallSaving = false;
    syncWallControls();
    if (!wallEdit) { try { wallButton?.focus({ preventScroll: true }); } catch { /* 忽略。 */ } }
  }
}

wallButton?.addEventListener('click', () => { if (!wallEdit && !wallSaving) openWallEditor(); });
wallCancel?.addEventListener('click', () => { if (!wallSaving) { closeWallEditor(); setWallHelp(WALL_HELP); } });
wallSave?.addEventListener('click', () => saveWallHotkey());
wallCapture?.addEventListener('click', event => event.preventDefault());
wallCapture?.addEventListener('keydown', event => {
  if (!wallEdit || wallSaving || event.isComposing || event.keyCode === 229) return;
  if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); closeWallEditor(); setWallHelp(WALL_HELP); return; }
  if (event.key === 'Enter') { event.preventDefault(); event.stopPropagation(); saveWallHotkey(); return; }
  const mods = [event.ctrlKey && 'Ctrl', event.altKey && 'Alt', event.shiftKey && 'Shift', event.metaKey && 'Super'].filter(Boolean);
  if (['Control', 'Alt', 'Shift', 'Meta'].includes(event.key)) {
    event.preventDefault();
    wallEdit.candidate = null;
    wallCapture.textContent = mods.length ? `${mods.join(' + ')} + …` : '按下新的组合键…';
    syncWallControls();
    return;
  }
  event.preventDefault();
  event.stopPropagation();
  const parsed = acceleratorFrom(event);
  if (!parsed.accelerator) {
    wallEdit.candidate = null;
    wallCapture.textContent = '按下新的组合键…';
    syncWallControls();
    setWallHelp(parsed.message, true);
    return;
  }
  wallEdit.candidate = parsed.accelerator;
  wallCapture.textContent = parsed.accelerator.split('+').join(' + ');
  syncWallControls();
  setWallHelp(`候选 ${parsed.accelerator.split('+').join(' + ')} · Enter 保存，Esc 取消。`);
});
// 只按修饰键的情况：松手那一刻把当时按着的修饰键定成候选。
wallCapture?.addEventListener('keyup', event => {
  if (!wallEdit || wallSaving || wallEdit.candidate) return;
  if (!['Control', 'Alt', 'Shift', 'Meta'].includes(event.key)) return;
  const mods = [event.ctrlKey && 'Ctrl', event.altKey && 'Alt', event.shiftKey && 'Shift', event.metaKey && 'Super'].filter(Boolean);
  const justReleased = { Control: 'Ctrl', Alt: 'Alt', Shift: 'Shift', Meta: 'Super' }[event.key];
  const ordered = ['Ctrl', 'Alt', 'Shift', 'Super'].filter(name => new Set([...mods, justReleased]).has(name));
  wallEdit.candidate = ordered.join('+');
  wallCapture.textContent = ordered.join(' + ');
  syncWallControls();
  setWallHelp(`候选 ${ordered.join(' + ')} · Enter 保存，Esc 取消。`);
});

function showState(state) {
  lastState = state;
  paintWallHotkey(state.clipboard?.wallHotkey);
  hotkeyBadge.textContent = state.hotkeyEditing ? '正在修改快捷键…'
    : state.hotkeyRegistered ? `${state.hotkeyLabel} 已注册` : `${state.hotkeyLabel} 没注册上`;
  hotkeyBadge.classList.toggle('warning', !state.hotkeyEditing && !state.hotkeyRegistered);
  retry.hidden = Boolean(state.hotkeyRegistered) || Boolean(state.hotkeyEditing);
  // 当前键只写独立显示位；按钮文字固定“更改”，不随状态改。
  if (hotkeyDisplay) hotkeyDisplay.textContent = state.hotkeyLabel;
  // 主进程已经收掉租约（失焦/崩溃/退出）时，收起残留的编辑器；begin 回包 state=true 不会误关。
  if (state.hotkeyEditing !== true && hotkeyEdit) closeHotkeyEditor({ focusButton: false });
  shotStatus.textContent = state.message;
  shotStatus.classList.toggle('warning', Boolean(state.error));
  autoLaunch.setAttribute('aria-checked', state.autoLaunch ? 'true' : 'false');
  if (pauseFullscreen) pauseFullscreen.setAttribute('aria-checked', state.clipboard?.pauseFullscreen !== false ? 'true' : 'false');
  if (roundedOutput) roundedOutput.setAttribute('aria-checked', state.roundedOutput === true ? 'true' : 'false');
  // 只在没有主题请求在飞时回填：否则别的状态回包会把用户刚点的选择抢回去。
  if (!themePending && state.theme) paintTheme(state.theme.source);
  saveFolder.textContent = state.saveFolder || '（还没设置）';
  saveFolder.title = state.saveFolder || '';
  if (clipboardFolder) {
    const historyDir = (state.clipboard && state.clipboard.historyDir) || '';
    clipboardFolder.textContent = historyDir || '（还没读出来）';
    clipboardFolder.title = historyDir;
  }
  if (resetClipboardFolder) resetClipboardFolder.hidden = !(state.clipboard && state.clipboard.historyCustom === true);
  // 搬剪贴板历史：有进度就显进度条，搬完（字段没了）就收起来。
  if (clipboardMove) {
    const move = state.clipboardMove;
    if (move) {
      const percent = Math.max(0, Math.min(100, Math.round(Number(move.percent) || 0)));
      clipboardMove.hidden = false;
      if (clipboardMoveFill) clipboardMoveFill.style.width = percent + '%';
      if (clipboardMoveText) clipboardMoveText.textContent = `正在搬剪贴板历史… ${percent}%`;
    } else {
      clipboardMove.hidden = true;
    }
  }
  // 剪贴板摘要：只回填开关、相位与快捷键；监听没起来也照实说。
  const clip = state.clipboard || {};
  if (clipHotkeyDisplay) clipHotkeyDisplay.textContent = typeof clip.hotkeyLabel === 'string' && clip.hotkeyLabel ? clip.hotkeyLabel : '未设置';
  if (clipboardEnabled) {
    clipboardEnabled.setAttribute('aria-checked', clip.enabled === true ? 'true' : 'false');
    clipboardEnabled.disabled = clipTogglePending;
  }
  if (stashEnabled) {
    stashEnabled.setAttribute('aria-checked', clip.stashEnabled !== false ? 'true' : 'false');
    stashEnabled.disabled = stashTogglePending;
  }
  if (clipboardPhase) {
    clipboardPhase.textContent = clip.enabled !== true ? '记录未开启'
      : clip.hotkeyEditing === true ? '正在修改快捷键…'
        : clip.paused === true ? '记录已暂停'
          : clip.phase === 'ready' ? '正在记录，复制的东西只存在本机'
            : clip.phase === 'paused' ? '监听已暂停'
              : clip.phase === 'interrupted' ? '监听中断了，开关关再开可重试'
                : clip.phase === 'starting' ? '监听启动中…'
                  : '监听没有启动，开关关再开可重试';
  }
  if (clip.hotkeyEditing !== true && clipEdit) clipCloseEditor({ focusButton: false });
  if (state.file) openLast.hidden = false;
  // 更新摘要：检查结果、横幅、按钮可用性跟主进程回的状态走。
  const update = state.update || {};
  const version = typeof update.currentVersion === 'string' && update.currentVersion ? update.currentVersion : '';
  if (updateStatus) {
    let text = version ? `当前版本 ${version}` : '当前版本未知';
    if (update.checking === true) text += '，正在检查更新…';
    else if (update.error) text += `，检查更新失败：${update.error}`;
    else if (update.available === true) text += `，发现新版本 v${update.latestVersion}`;
    else if (update.checkedAt) text += '，已是最新';
    updateStatus.textContent = text;
    updateStatus.classList.toggle('warning', Boolean(update.error));
  }
  const updateAvailable = update.available === true;
  const promptOpen = updateAvailable && update.dismissed !== true && update.checking !== true;
  if (updateBanner) {
    updateBanner.hidden = !promptOpen;
    if (updateBannerVersion) updateBannerVersion.textContent = updateAvailable ? `v${update.latestVersion}` : '';
    if (updateBannerCurrent) updateBannerCurrent.textContent = version ? `v${version}` : '';
  }
  // 横幅已经露出时不再同时露「查看新版」；dismiss 后仍可从这里手动打开。
  if (openUpdate) openUpdate.hidden = !updateAvailable || promptOpen;
  if (checkUpdate) {
    checkUpdate.disabled = updateCheckPending || update.checking === true;
    checkUpdate.textContent = update.checking === true || updateCheckPending ? '正在检查…' : '检查更新';
  }
  if (autoUpdate) {
    autoUpdate.setAttribute('aria-checked', update.autoCheck !== false ? 'true' : 'false');
    autoUpdate.disabled = autoUpdatePending;
  }
}

// 组合键只认这些写法：功能键可单用，字母数字必须带修饰键。
const NAMED = { ArrowUp: 'Up', ArrowDown: 'Down', ArrowLeft: 'Left', ArrowRight: 'Right', Space: 'Space', Tab: 'Tab', Home: 'Home', End: 'End', PageUp: 'PageUp', PageDown: 'PageDown' };
const FUNCTION_KEY = /^F([1-9]|1[0-9]|2[0-4])$/;
function acceleratorFrom(event) {
  const modifiers = [];
  if (event.ctrlKey) modifiers.push('Ctrl');
  if (event.altKey) modifiers.push('Alt');
  if (event.shiftKey) modifiers.push('Shift');
  if (event.metaKey) modifiers.push('Super');
  const code = event.code || '';
  let key;
  if (FUNCTION_KEY.test(event.key)) key = event.key;
  else if (/^Key[A-Z]$/.test(code)) key = code.slice(3);
  else if (/^Digit[0-9]$/.test(code)) key = code.slice(5);
  else if (NAMED[code]) key = NAMED[code];
  else return { message: '这个键不能当快捷键，换个功能键或者加 Ctrl／Alt／Shift 的字母数字。' };
  if (!modifiers.length && !FUNCTION_KEY.test(key)) return { message: '单键只能用功能键，字母数字要加 Ctrl、Alt 或 Shift。' };
  return { accelerator: [...modifiers, key].join('+') };
}

// —— 改键：更改 → 录入候选 → 明确保存/取消 ——
// 候选只存在本页；保存才交给主进程。录入期间的全局键已由主进程暂停，按 F1 不会触发截图。
const editorReady = () => Boolean(hotkeyEditor && hotkeyCapture && hotkeySave && hotkeyCancel);
function captureText(text) { if (hotkeyCapture) hotkeyCapture.textContent = text; }
// 就地提示：出错时就该红一行（UI 作者的 .hotkey-help.warning）。
// ruleOnly 只给“纯录入规则”用：默认收起，改键中、动态结果与错误（false）照常露出。
function setHelp(text, warning = false, ruleOnly = false) {
  hotkeyHelp.classList.toggle('rule-only', ruleOnly === true);
  hotkeyHelp.textContent = text;
  hotkeyHelp.classList.toggle('warning', warning === true);
}
// 录入中的高亮（UI 作者的 .keycap-capture.recording / #hotkey-button.recording）。
function setRecordingClass(on) {
  try { hotkeyCapture?.classList.toggle('recording', on === true); } catch { /* 忽略。 */ }
  try { hotkeyButton.classList.toggle('recording', on === true); } catch { /* 忽略。 */ }
}
// 按钮可用性只跟“当前模式 + 候选”走：合法候选才启用保存，保存中全锁。
function syncHotkeyControls() {
  const editing = Boolean(hotkeyEdit);
  if (hotkeySave) hotkeySave.disabled = !(editing && hotkeyEdit.candidate) || hotkeySaving;
  if (hotkeyCancel) hotkeyCancel.disabled = hotkeySaving || (!editing && !hotkeyBeginPending);
  if (hotkeyCapture) hotkeyCapture.disabled = hotkeySaving || !editing;
  hotkeyButton.disabled = hotkeySaving || hotkeyBeginPending || editing;
  syncClipHotkeyButton();
}
function focusHotkeyButton() {
  // 保存中按钮是禁用的，不能把焦点送进虚空；页面已失焦（blur）时也不抢回来。
  if (!hotkeyButton || hotkeyButton.disabled) return;
  let active = true;
  try { active = typeof document.hasFocus !== 'function' || document.hasFocus() === true; } catch { active = false; }
  if (!active) return;
  try { hotkeyButton.focus({ preventScroll: true }); } catch { /* 忽略。 */ }
}
function openHotkeyEditor(token) {
  hotkeyEdit = { token, candidate: null };
  if (hotkeyEditor) hotkeyEditor.hidden = false;
  hotkeyButton.setAttribute('aria-expanded', 'true');
  setRecordingClass(true);
  captureText('按下新组合键…');
  setHelp('按下新组合键；Enter 保存，Esc 取消；Tab 可移到保存/取消。');
  syncHotkeyControls();
  try { hotkeyCapture?.focus({ preventScroll: true }); } catch { /* 聚焦失败仍可点按钮。 */ }
}
function closeHotkeyEditor({ focusButton = true } = {}) {
  hotkeyEdit = null;
  if (hotkeyEditor) hotkeyEditor.hidden = true;
  hotkeyButton.setAttribute('aria-expanded', 'false');
  setRecordingClass(false);
  captureText('');
  syncHotkeyControls();
  if (focusButton) focusHotkeyButton();
}

async function beginHotkeyEdit() {
  if (hotkeyEdit || hotkeyBeginPending || hotkeySaving) return;
  if (!editorReady()) { setHelp('界面还没准备好，稍后再试。', true); return; }
  hotkeyBeginPending = true;
  hotkeyCancelPending = false;
  syncHotkeyControls();
  try {
    const reply = await trackOp(window.shot.beginHotkeyEdit());
    const state = reply && reply.state ? reply.state : reply;
    const token = reply && reply.token;
    // 回包前已要求取消（Esc / 失焦 / 页面卸载）：不打开编辑器，但要把主进程的租约结束掉。
    if (hotkeyCancelPending) {
      hotkeyCancelPending = false;
      if (token) {
        try { const restored = await trackOp(window.shot.endHotkeyEdit(token)); if (restored) showState(restored); }
        catch { /* 主进程已自行恢复（blur/关窗），不必再报。 */ }
      }
      setHelp(DEFAULT_HELP, false, true);
      return;
    }
    if (state) showState(state);
    if (!token) throw new Error('这次改键没有开始');
    openHotkeyEditor(token);
  } catch (error) {
    setHelp(`没能开始改键：${error.message}`, true);
  } finally {
    hotkeyBeginPending = false;
    syncHotkeyControls();
  }
}

async function saveHotkeyEdit() {
  if (!hotkeyEdit || !hotkeyEdit.candidate || hotkeySaving) return;
  const candidate = hotkeyEdit.candidate, token = hotkeyEdit.token;
  hotkeySaving = true;
  syncHotkeyControls();
  try {
    const state = await trackOp(window.shot.setHotkey(candidate, token));
    closeHotkeyEditor({ focusButton: false });
    if (state) showState(state);
    setHelp(`已经生效：${candidate.split('+').join(' + ')}。`);
  } catch (error) {
    // 失败保留候选与租约：旧键仍在主进程那里待取消恢复，可以改个候选再试。
    setHelp(`没能保存：${error.message}；可以再试或取消（Esc）。`, true);
    captureText(candidate.split('+').join(' + '));
  } finally {
    hotkeySaving = false;
    syncHotkeyControls();
    // 成功时编辑器已关：解禁后才会真正拿到焦点；失焦的页面不抢。
    if (!hotkeyEdit) focusHotkeyButton();
  }
}

async function cancelHotkeyEdit() {
  if (hotkeySaving) return;
  if (!hotkeyEdit) {
    // begin 还没回包：记下来，回包后立刻结束租约。
    if (hotkeyBeginPending) hotkeyCancelPending = true;
    return;
  }
  const token = hotkeyEdit.token;
  closeHotkeyEditor();
  setHelp(DEFAULT_HELP, false, true);
  try { const state = await trackOp(window.shot.endHotkeyEdit(token)); if (state) showState(state); }
  catch (error) { setHelp(`取消没能确认：${error.message}`, true); }
}

// 录入只发生在 capture 里：其它输入框/按钮的键盘不受影响。
if (hotkeyCapture) {
  hotkeyCapture.addEventListener('keydown', event => {
    if (!hotkeyEdit || hotkeySaving || event.isComposing || event.keyCode === 229) return;
    if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); cancelHotkeyEdit(); return; }
    if (event.key === 'Enter') { event.preventDefault(); event.stopPropagation(); saveHotkeyEdit(); return; }
    // 普通 Tab / Shift+Tab 导航；带 Ctrl / Alt 的 Tab 仍可作为候选。
    if (event.key === 'Tab' && !event.ctrlKey && !event.altKey && !event.metaKey) return;
    if (['Control', 'Alt', 'Shift', 'Meta'].includes(event.key)) {
      event.preventDefault();
      hotkeyEdit.candidate = null;
      syncHotkeyControls();
      const modifiers = [event.ctrlKey && 'Ctrl', event.altKey && 'Alt', event.shiftKey && 'Shift', event.metaKey && 'Super'].filter(Boolean);
      captureText(modifiers.length ? `${modifiers.join(' + ')} + …` : '按下新组合键…');
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    const parsed = acceleratorFrom(event);
    if (!parsed.accelerator) {
      hotkeyEdit.candidate = null;
      captureText('按下新组合键…');
      syncHotkeyControls();
      setHelp(parsed.message, true);
      return;
    }
    hotkeyEdit.candidate = parsed.accelerator;
    captureText(parsed.accelerator.split('+').join(' + '));
    syncHotkeyControls();   // 有合法候选才启用“保存快捷键”
    setHelp(`候选 ${parsed.accelerator.split('+').join(' + ')} · Enter 保存，Esc 取消。`);
  });
  hotkeyCapture.addEventListener('click', event => event.preventDefault());
}
if (hotkeySave) hotkeySave.addEventListener('click', () => saveHotkeyEdit());
if (hotkeyCancel) hotkeyCancel.addEventListener('click', () => cancelHotkeyEdit());

hotkeyButton.onclick = () => beginHotkeyEdit();

// —— 剪贴板行：开关、打开历史、只动剪贴板键的改键 ——
const CLIP_DEFAULT_HELP = '剪贴板快捷键必须带 Ctrl／Alt／Shift，如 Ctrl+Alt+V；Esc 取消。';
const clipReady = () => Boolean(clipHotkeyEditor && clipHotkeyCapture && clipHotkeySave && clipHotkeyCancel);
function clipSetHelp(text, warning = false, ruleOnly = false) {
  if (!clipHotkeyHelp) return;
  clipHotkeyHelp.classList.toggle('rule-only', ruleOnly === true);
  clipHotkeyHelp.textContent = text;
  clipHotkeyHelp.classList.toggle('warning', warning === true);
}
function clipCaptureText(text) { if (clipHotkeyCapture) clipHotkeyCapture.textContent = text; }
function clipSetRecording(on) {
  try { clipHotkeyCapture?.classList.toggle('recording', on === true); } catch { /* 忽略。 */ }
  try { clipHotkeyButton?.classList.toggle('recording', on === true); } catch { /* 忽略。 */ }
}
// 两行互斥：一边录入中，另一边按钮禁用（主进程一轮只租一个键）。
function syncClipHotkeyButton() {
  if (!clipHotkeyButton) return;
  clipHotkeyButton.disabled = hotkeySaving || hotkeyBeginPending || Boolean(hotkeyEdit)
    || clipSaving || clipBeginPending || Boolean(clipEdit);
}
function clipSync() {
  const editing = Boolean(clipEdit);
  if (clipHotkeySave) clipHotkeySave.disabled = !(editing && clipEdit.candidate) || clipSaving;
  if (clipHotkeyCancel) clipHotkeyCancel.disabled = clipSaving || (!editing && !clipBeginPending);
  if (clipHotkeyCapture) clipHotkeyCapture.disabled = clipSaving || !editing;
  syncClipHotkeyButton();
}
function clipOpenEditor(token) {
  clipEdit = { token, candidate: null };
  if (clipHotkeyEditor) clipHotkeyEditor.hidden = false;
  clipHotkeyButton?.setAttribute('aria-expanded', 'true');
  clipSetRecording(true);
  clipCaptureText('按下新组合键…');
  clipSetHelp('按下新组合键；Enter 保存，Esc 取消。');
  clipSync();
  try { clipHotkeyCapture?.focus({ preventScroll: true }); } catch { /* 聚焦失败仍可点按钮。 */ }
}
function clipCloseEditor({ focusButton = true } = {}) {
  clipEdit = null;
  if (clipHotkeyEditor) clipHotkeyEditor.hidden = true;
  clipHotkeyButton?.setAttribute('aria-expanded', 'false');
  clipSetRecording(false);
  clipCaptureText('');
  clipSync();
  if (!focusButton) return;
  if (!clipHotkeyButton || clipHotkeyButton.disabled) return;
  let active = true;
  try { active = typeof document.hasFocus !== 'function' || document.hasFocus() === true; } catch { active = false; }
  if (!active) return;
  try { clipHotkeyButton.focus({ preventScroll: true }); } catch { /* 忽略。 */ }
}
async function beginClipHotkeyEdit() {
  if (clipEdit || clipBeginPending || clipSaving) return;
  if (hotkeyEdit || hotkeyBeginPending) { clipSetHelp('先把截图快捷键那边保存或取消。', true); return; }
  if (!clipReady()) { clipSetHelp('界面还没准备好，稍后再试。', true); return; }
  clipBeginPending = true;
  clipCancelPending = false;
  clipSync();
  try {
    const reply = await trackOp(window.shot.beginClipboardHotkeyEdit());
    const state = reply && reply.state ? reply.state : reply;
    const token = reply && reply.token;
    // 回包前已要求取消（Esc / 失焦）：不打开编辑器，但要把主进程的租约结束掉。
    if (clipCancelPending) {
      clipCancelPending = false;
      if (token) {
        try { const restored = await trackOp(window.shot.endHotkeyEdit(token)); if (restored) showState(restored); }
        catch { /* 主进程已自行恢复，不必再报。 */ }
      }
      clipSetHelp(CLIP_DEFAULT_HELP, false, true);
      return;
    }
    if (state) showState(state);
    if (!token) throw new Error('这次改键没有开始');
    clipOpenEditor(token);
  } catch (error) {
    clipSetHelp(`没能开始改键：${error.message}`, true);
  } finally {
    clipBeginPending = false;
    clipSync();
  }
}
async function saveClipHotkeyEdit() {
  if (!clipEdit || !clipEdit.candidate || clipSaving) return;
  const candidate = clipEdit.candidate, token = clipEdit.token;
  clipSaving = true;
  clipSync();
  try {
    const state = await trackOp(window.shot.setClipboardHotkey(candidate, token));
    clipCloseEditor({ focusButton: false });
    if (state) showState(state);
    clipSetHelp(`已经生效：${candidate.split('+').join(' + ')}。`);
  } catch (error) {
    // 失败保留候选与租约：旧键还在主进程那里待取消恢复，可以改个候选再试。
    clipSetHelp(`没能保存：${error.message}；可以再试或取消（Esc）。`, true);
    clipCaptureText(candidate.split('+').join(' + '));
  } finally {
    clipSaving = false;
    clipSync();
    if (!clipEdit) clipCloseEditor({ focusButton: true });
  }
}
async function cancelClipHotkeyEdit() {
  if (clipSaving) return;
  if (!clipEdit) {
    if (clipBeginPending) clipCancelPending = true;
    return;
  }
  const token = clipEdit.token;
  clipCloseEditor();
  clipSetHelp(CLIP_DEFAULT_HELP, false, true);
  try { const state = await trackOp(window.shot.endHotkeyEdit(token)); if (state) showState(state); }
  catch (error) { clipSetHelp(`取消没能确认：${error.message}`, true); }
}
// 剪贴板候选必须带修饰键；不满足就不让保存。
function clipboardAccelerator(event) {
  const parsed = acceleratorFrom(event);
  if (!parsed.accelerator) return parsed;
  if (!/^(?:(?:Ctrl|Alt|Shift|Super)\+)+/.test(parsed.accelerator)) {
    return { message: '剪贴板快捷键要带 Ctrl／Alt／Shift，比如 Ctrl+Alt+V。' };
  }
  return parsed;
}
if (clipHotkeyCapture) {
  clipHotkeyCapture.addEventListener('keydown', event => {
    if (!clipEdit || clipSaving || event.isComposing || event.keyCode === 229) return;
    if (event.key === 'Escape') { event.preventDefault(); event.stopPropagation(); cancelClipHotkeyEdit(); return; }
    if (event.key === 'Enter') { event.preventDefault(); event.stopPropagation(); saveClipHotkeyEdit(); return; }
    if (event.key === 'Tab' && !event.ctrlKey && !event.altKey && !event.metaKey) return;
    if (['Control', 'Alt', 'Shift', 'Meta'].includes(event.key)) {
      event.preventDefault();
      clipEdit.candidate = null;
      clipSync();
      const modifiers = [event.ctrlKey && 'Ctrl', event.altKey && 'Alt', event.shiftKey && 'Shift', event.metaKey && 'Super'].filter(Boolean);
      clipCaptureText(modifiers.length ? `${modifiers.join(' + ')} + …` : '按下新组合键…');
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    const parsed = clipboardAccelerator(event);
    if (!parsed.accelerator) {
      clipEdit.candidate = null;
      clipCaptureText('按下新组合键…');
      clipSync();
      clipSetHelp(parsed.message, true);
      return;
    }
    clipEdit.candidate = parsed.accelerator;
    clipCaptureText(parsed.accelerator.split('+').join(' + '));
    clipSync();
    clipSetHelp(`候选 ${parsed.accelerator.split('+').join(' + ')} · Enter 保存，Esc 取消。`);
  });
  clipHotkeyCapture.addEventListener('click', event => event.preventDefault());
}
if (clipHotkeySave) clipHotkeySave.addEventListener('click', () => saveClipHotkeyEdit());
if (clipHotkeyCancel) clipHotkeyCancel.addEventListener('click', () => cancelClipHotkeyEdit());
if (clipHotkeyButton) clipHotkeyButton.onclick = () => beginClipHotkeyEdit();
if (clipboardEnabled) {
  clipboardEnabled.onclick = async () => {
    if (clipTogglePending) return;
    clipTogglePending = true;
    clipboardEnabled.disabled = true;
    try { showState(await trackOp(window.shot.setClipboardEnabled(!(lastState?.clipboard?.enabled === true)))); }
    catch (error) { reportError(error); }
    finally { clipTogglePending = false; clipboardEnabled.disabled = false; }
  };
}
if (openClipboard) openClipboard.onclick = () => trackOp(() => window.shot.openClipboard()).catch(reportError);
if (stashEnabled) {
  stashEnabled.onclick = async () => {
    if (stashTogglePending) return;
    stashTogglePending = true;
    stashEnabled.disabled = true;
    try { showState(await trackOp(window.shot.setStashEnabled(!(lastState?.clipboard?.stashEnabled !== false)))); }
    catch (error) { reportError(error); }
    finally { stashTogglePending = false; stashEnabled.disabled = false; }
  };
}

// 编辑中整窗口 Esc 也能取消（焦点不在 capture 上时人也能退出）。
window.addEventListener('keydown', event => {
  if (event.key !== 'Escape') return;
  if (!hotkeyEdit && !hotkeyBeginPending && !clipEdit && !clipBeginPending) return;
  event.preventDefault();
  if (hotkeyEdit || hotkeyBeginPending) cancelHotkeyEdit();
  if (clipEdit || clipBeginPending) cancelClipHotkeyEdit();
}, true);
// 失焦/页面卸载：主进程会结束租约并恢复原键；在飞的 begin 标记为取消，晚回包不会再开编辑器。
const abandonHotkeyEdit = () => {
  if (hotkeyBeginPending) hotkeyCancelPending = true;
  if (hotkeyEdit) { closeHotkeyEditor({ focusButton: false }); setHelp(DEFAULT_HELP, false, true); }
  else syncHotkeyControls();
  if (clipBeginPending) clipCancelPending = true;
  if (clipEdit) { clipCloseEditor({ focusButton: false }); clipSetHelp(CLIP_DEFAULT_HELP); }
  else clipSync();
};
window.addEventListener('blur', abandonHotkeyEdit);
window.addEventListener('pagehide', abandonHotkeyEdit);

autoLaunch.onclick = async () => {
  autoLaunch.disabled = true;
  try { showState(await trackOp(window.shot.setAutoLaunch(!(lastState?.autoLaunch === true)))); }
  catch (error) { reportError(error); }
  finally { autoLaunch.disabled = false; }
};

if (pauseFullscreen) {
  pauseFullscreen.onclick = async () => {
    pauseFullscreen.disabled = true;
    try {
      const want = !(lastState?.clipboard?.pauseFullscreen !== false);
      showState(await trackOp(window.shot.setPauseFullscreen(want)));
    } catch (error) { reportError(error); }
    finally { pauseFullscreen.disabled = false; }
  };
}

if (roundedOutput) {
  roundedOutput.onclick = async () => {
    roundedOutput.disabled = true;
    try { showState(await trackOp(window.shot.setRoundedOutput(lastState?.roundedOutput !== true))); }
    catch (error) { reportError(error); }
    finally { roundedOutput.disabled = false; }
  };
}

document.querySelector('#choose-folder').onclick = async () => {
  try { showState(await trackOp(window.shot.chooseSaveFolder())); } catch (error) { reportError(error); }
};
document.querySelector('#open-directory').onclick = () => trackOp(() => window.shot.openDirectory()).catch(reportError);
if (chooseClipboardFolder) chooseClipboardFolder.onclick = async () => {
  if (chooseClipboardFolder.disabled) return;
  chooseClipboardFolder.disabled = true;
  try { showState(await trackOp(window.shot.chooseClipboardFolder())); }
  catch (error) { reportError(error); }
  finally { chooseClipboardFolder.disabled = false; }
};
if (openClipboardFolder) openClipboardFolder.onclick = () => trackOp(() => window.shot.openClipboardFolder()).catch(reportError);
if (resetClipboardFolder) resetClipboardFolder.onclick = async () => {
  if (resetClipboardFolder.disabled) return;
  resetClipboardFolder.disabled = true;
  try { showState(await trackOp(window.shot.resetClipboardFolder())); }
  catch (error) { reportError(error); }
  finally { resetClipboardFolder.disabled = false; }
};

if (checkUpdate) {
  checkUpdate.onclick = async () => {
    if (updateCheckPending) return;
    updateCheckPending = true;
    checkUpdate.disabled = true;
    checkUpdate.textContent = '正在检查…';
    try { showState(await trackOp(window.shot.checkUpdate())); }
    catch (error) { reportError(error); }
    finally {
      updateCheckPending = false;
      if (lastState) showState(lastState);
      else checkUpdate.disabled = false;
    }
  };
}

const openUpdatePage = async () => {
  try {
    await trackOp(window.shot.openUpdatePage());
    // 已经去下载了，同一次新版本就不再弹横幅；dismiss 后这一行仍可手动打开。
    showState(await trackOp(window.shot.dismissUpdate()));
  } catch (error) { reportError(error); }
};
if (updateDownload) updateDownload.onclick = openUpdatePage;
if (openUpdate) openUpdate.onclick = openUpdatePage;
if (updateLater) {
  updateLater.onclick = async () => {
    updateLater.disabled = true;
    try { showState(await trackOp(window.shot.dismissUpdate())); }
    catch (error) { reportError(error); }
    finally { updateLater.disabled = false; }
  };
}
if (autoUpdate) {
  autoUpdate.onclick = async () => {
    if (autoUpdatePending) return;
    autoUpdatePending = true;
    autoUpdate.disabled = true;
    try { showState(await trackOp(window.shot.setAutoCheckUpdate(!(lastState?.update?.autoCheck !== false)))); }
    catch (error) { reportError(error); }
    finally { autoUpdatePending = false; autoUpdate.disabled = false; }
  };
}
if (openIssues) openIssues.onclick = () => trackOp(() => window.shot.openIssues()).catch(reportError);
if (openRepo) openRepo.onclick = () => trackOp(() => window.shot.openRepo()).catch(reportError);

// 单一设置页包含截图入口；帮助独立展示。
const navigation = document.querySelectorAll('nav [data-section]');
const homeSection = document.querySelector('#home');
const settingsSection = document.querySelector('#settings');
const helpSection = document.querySelector('#help');
function focusSection(section, focus = true) {
  if (!['settings', 'help'].includes(section)) return;
  if (hotkeyEdit || hotkeyBeginPending) cancelHotkeyEdit();
  if (clipEdit || clipBeginPending) cancelClipHotkeyEdit();
  homeSection.hidden = section === 'help';
  settingsSection.hidden = section === 'help';
  helpSection.hidden = section !== 'help';
  navigation.forEach(button => {
    if (button.dataset.section === section) button.setAttribute('aria-current', 'page');
    else button.removeAttribute('aria-current');
  });
  if (focus) {
    const target = section === 'settings' ? hotkeyButton : document.querySelector('#help-label');
    target.focus({ preventScroll: true });
    document.querySelector('#page-content').scrollTo({ top: 0, behavior: 'instant' });
  }
}
navigation.forEach(button => {
  button.addEventListener('click', () => focusSection(button.dataset.section));
});
focusSection('settings', false);

window.shot.onStatus(showState);
// 保留旧版托盘「设置」事件，兼容尚未提供新订阅接口的 preload。
window.shot.onFocusSettings(() => focusSection('settings'));
window.shot.onFocusSection?.(section => focusSection(section));
trackOp(() => window.shot.state()).then(showState).catch(reportError);

take.onclick = async () => {
  take.disabled = true;
  shotStatus.textContent = '正在准备框选…';
  try { await trackOp(window.shot.start()); } catch (error) { reportError(error); }
  finally { take.disabled = false; }
};
retry.onclick = async () => {
  retry.disabled = true;
  try { showState(await trackOp(window.shot.retryHotkey())); } catch (error) { reportError(error); }
  finally { retry.disabled = false; }
};
openLast.onclick = () => trackOp(() => window.shot.openLast()).catch(reportError);

// 原生窗口负责拖动、缩放与关闭后的托盘行为，页面仅发送控制请求。
const maximizeButton = document.querySelector('#window-maximize');
const maximizeIcon = document.querySelector('#window-maximize-icon');
const restoreIcon = document.querySelector('#window-restore-icon');
function showWindowState(state) {
  const maximized = Boolean(state.maximized);
  const label = maximized ? '还原窗口' : '最大化';
  maximizeButton.setAttribute('aria-label', label);
  maximizeIcon.toggleAttribute('hidden', maximized);
  restoreIcon.toggleAttribute('hidden', !maximized);
}
let windowStateReceived = false;
window.shot.onWindowState?.(state => {
  windowStateReceived = true;
  showWindowState(state);
});
// 若初始化请求晚于最大化事件返回，以事件中的新状态为准。
const initialWindowState = window.shot.windowState?.();
if (initialWindowState) {
  trackOp(initialWindowState).then(state => {
    if (!windowStateReceived) showWindowState(state);
  }).catch(reportError);
}
for (const [id, method] of [
  ['window-minimize', 'minimizeWindow'],
  ['window-maximize', 'toggleMaximize'],
  ['window-close', 'closeWindow']
]) {
  const button = document.querySelector(`#${id}`);
  button.onclick = async () => {
    button.disabled = true;
    try { await trackOp(window.shot[method]()); }
    catch (error) { reportError(error); }
    finally { button.disabled = false; }
  };
}

// 只读：设置窗隐藏后主进程问能否安全回收；草稿、保存/修改中、对话框或忙状态一律保留。
function settingsReclaimable() {
  if (pendingOps > 0) return false;
  if (wallEdit || wallSaving) return false;
  if (hotkeyEdit || hotkeyBeginPending || hotkeyCancelPending || hotkeySaving) return false;
  if (clipEdit || clipBeginPending || clipCancelPending || clipSaving || clipTogglePending) return false;
  if (themePending || updateCheckPending || autoUpdatePending || lastState?.update?.checking === true) return false;
  if (hotkeyEditor && hotkeyEditor.hidden === false) return false;
  if (clipHotkeyEditor && clipHotkeyEditor.hidden === false) return false;
  if (wallEditor && wallEditor.hidden === false) return false;
  if (typeof document.querySelector === 'function' && document.querySelector('dialog[open]')) return false;
  return true;
}
window.shotSettingsReclaimable = settingsReclaimable;
