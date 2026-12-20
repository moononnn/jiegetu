'use strict';
// 一摞文字编辑窗：点文字卡进来，改完「存回一摞」替换原来的那一项；取消原样不动。
const textEl = document.querySelector('#text');
const statusEl = document.querySelector('#status');
const saveBtn = document.querySelector('#save');
const cancelBtn = document.querySelector('#cancel');
const closeBtn = document.querySelector('#close');

let editingId = 0;
let busy = false;
let closing = false;

function setStatus(message) {
  statusEl.textContent = message || '';
  statusEl.hidden = !message;
}

function setBusy(on, label) {
  busy = on;
  textEl.disabled = on;
  saveBtn.disabled = on || !editingId;
  cancelBtn.disabled = on;
  saveBtn.textContent = on ? (label || '正在存回…') : '存回一摞';
}

function focusText() {
  if (typeof textEl.focus === 'function') textEl.focus();
  const end = String(textEl.value || '').length;
  try { textEl.setSelectionRange?.(end, end); } catch { /* 不能设光标时直接聚焦也可以。 */ }
}

function showPayload(payload) {
  const id = Number(payload?.id);
  editingId = Number.isFinite(id) && id > 0 ? Math.floor(id) : 0;
  closing = false;
  textEl.value = typeof payload?.text === 'string' ? payload.text : '';
  setStatus('');
  setBusy(false);
  focusText();
}

function failSave(result, error) {
  setBusy(false);
  setStatus(result?.message || `没能存回一摞：${error?.message || error || '请再试一次'}`);
  focusText();
}

async function saveText() {
  if (busy || closing || !editingId) return;
  const value = String(textEl.value ?? '');
  if (!value.trim()) {
    setStatus('文字不能为空，点「取消」回到一摞');
    focusText();
    return;
  }
  setStatus('');
  setBusy(true);
  try {
    const result = await window.stashTextEdit.save(editingId, value);
    if (result && result.ok !== false) { closing = true; return; }
    failSave(result);
  } catch (error) {
    failSave(null, error);
  }
}

function cancelEdit() {
  if (closing) return;
  closing = true;
  Promise.resolve(window.stashTextEdit.cancel()).catch(() => { closing = false; });
}

textEl.addEventListener('input', () => { if (statusEl.textContent) setStatus(''); });
saveBtn.addEventListener('click', () => { saveText(); });
cancelBtn.addEventListener('click', cancelEdit);
closeBtn.addEventListener('click', cancelEdit);
window.addEventListener('keydown', event => {
  if (event.key === 'Escape') {
    event.preventDefault();
    cancelEdit();
    return;
  }
  if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') {
    event.preventDefault();
    saveText();
  }
});

try {
  window.stashTextEdit.onOpen(showPayload);
} catch { /* 预载没接上时只留空编辑区，不把异常抛到页面外。 */ }

setStatus('');
