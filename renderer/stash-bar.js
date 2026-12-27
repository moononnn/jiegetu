'use strict';
const cardsEl = document.querySelector('#cards');
const summaryEl = document.querySelector('#summary');
const pasteBtn = document.querySelector('#paste');
const latestBtn = document.querySelector('#latest');
const cancelBtn = document.querySelector('#cancel');
const clearBtn = document.querySelector('#clear');
const holdoffBtn = document.querySelector('#holdoff');

let state = { count: 0, selected: 0, busy: false, items: [] };
let notice = '';
let noticeTimer;
let structureKey = '';
const cardById = new Map();
// 清空要点两次：第一次只是上膛，提示「再点一次清空」，2.6 秒内不点就自动收回。
let clearArmed = false;
let clearTimer;

function setNotice(text, ms = 4200) {
  notice = text || '';
  clearTimeout(noticeTimer);
  if (notice) noticeTimer = setTimeout(() => { notice = ''; render(); }, ms);
  render();
}

function disarmClear() {
  if (!clearArmed) return;
  clearArmed = false;
  clearTimeout(clearTimer);
  render();
}

function toggle(id) {
  Promise.resolve(window.stashBar.toggle(id)).catch(error => setNotice(`没能勾选：${error?.message || error}`));
}

function viewImage(id) {
  Promise.resolve(window.stashBar.view(id)).then(result => {
    if (result && result.ok === false && result.message) setNotice(result.message);
  }).catch(error => setNotice(`没能打开大图：${error?.message || error}`));
}

function editItem(id) {
  Promise.resolve(window.stashBar.edit(id)).then(result => {
    if (result && result.ok === false && result.message) setNotice(result.message);
  }).catch(error => setNotice(`没能打开编辑：${error?.message || error}`));
}

function itemLabel(item) {
  if (item.kind === 'image') return `图片${item.width && item.height ? ` ${item.width}×${item.height}` : ''}`;
  return item.preview || item.kind;
}

function ariaLabel(item) {
  const base = `${item.selected ? '已勾选' : '未勾选'}：${itemLabel(item)}`;
  return item.kind === 'text' ? `${base}；点一下编辑这段文字` : base;
}

function buildCard(item) {
  const card = document.createElement('div');
  card.className = 'card';
  card.dataset.id = String(item.id);
  card.dataset.kind = item.kind;
  card.setAttribute('role', 'button');
  card.setAttribute('tabindex', '0');
  card.setAttribute('aria-pressed', item.selected ? 'true' : 'false');
  card.setAttribute('aria-label', ariaLabel(item));
  if (item.kind === 'text') card.title = '点一下编辑这段文字';
  if (item.kind === 'image') {
    if (item.thumb) {
      const img = document.createElement('img');
      img.className = 'thumb zoomable';
      img.alt = '';
      img.draggable = false;
      img.dataset.tip = '点开看大图';
      img.src = item.thumb;
      img.addEventListener('click', event => {
        event.stopPropagation();
        viewImage(item.id);
      });
      card.appendChild(img);
    } else {
      const placeholder = document.createElement('span');
      placeholder.className = 'placeholder';
      placeholder.textContent = '图片';
      card.appendChild(placeholder);
    }
    const edit = document.createElement('button');
    edit.type = 'button';
    edit.className = 'edit';
    edit.textContent = '编辑';
    edit.title = '在编辑窗里改这张；改完点「存回一摞」';
    edit.addEventListener('click', event => {
      event.stopPropagation();
      editItem(item.id);
    });
    edit.addEventListener('keydown', event => event.stopPropagation());
    card.appendChild(edit);
  } else {
    const text = document.createElement('p');
    text.className = 'text-preview';
    text.textContent = item.preview || '';
    card.appendChild(text);
  }
  const check = document.createElement('span');
  check.className = 'check';
  check.setAttribute('aria-hidden', 'true');
  // 图片卡点缩略图是看大图，所以右上角这块要能单独点选/取消。
  check.addEventListener('click', event => {
    event.stopPropagation();
    toggle(item.id);
  });
  card.appendChild(check);
  card.addEventListener('click', () => {
    if (item.kind === 'text') editItem(item.id);
    else toggle(item.id);
  });
  card.addEventListener('keydown', event => {
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault();
      if (item.kind === 'text') editItem(item.id);
      else toggle(item.id);
    }
  });
  return card;
}

function syncCards() {
  const items = Array.isArray(state.items) ? state.items : [];
  const key = items.map(item => `${item.id}:${item.kind}:${item.thumb ? 't' : ''}:${item.preview || ''}`).join('|');
  if (key !== structureKey) {
    structureKey = key;
    cardById.clear();
    const fragment = document.createDocumentFragment();
    for (const item of items) {
      const card = buildCard(item);
      cardById.set(item.id, card);
      fragment.appendChild(card);
    }
    cardsEl.replaceChildren(fragment);
    return;
  }
  for (const item of items) {
    const card = cardById.get(item.id);
    if (!card) continue;
    card.setAttribute('aria-pressed', item.selected ? 'true' : 'false');
    card.setAttribute('aria-label', ariaLabel(item));
  }
}

// 键盘选按钮/卡片：左右键在面板里能到达的控件间循环（顶栏按钮 → 卡片 → 底栏按钮），
// 按回车/空格再用；不然开面板后左右键没反应、也不知道当前选的是谁。
function focusableControls() {
  if (typeof document.querySelectorAll !== 'function') return [];
  const list = [];
  for (const el of document.querySelectorAll('#bar-top button, #cards .card, #bar-actions button')) {
    if (!el || el.disabled || el.hidden) continue;
    if (typeof el.closest === 'function' && el.closest('[hidden]')) continue;
    list.push(el);
  }
  return list;
}

function moveFocus(step) {
  const list = focusableControls();
  if (!list.length) return;
  const current = typeof document.activeElement === 'object' ? document.activeElement : null;
  const index = list.indexOf(current);
  const next = index < 0
    ? (step > 0 ? 0 : list.length - 1)
    : (index + step + list.length) % list.length;
  const el = list[next];
  if (el && typeof el.focus === 'function') {
    el.focus();
    if (typeof el.scrollIntoView === 'function') el.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }
}

// 面板刚弹出来（焦点还在页面本身）时，先把焦点放到主按钮上，键盘/回车直接能用。
function ensureDefaultFocus() {
  if (typeof document.activeElement === 'undefined' || !document.activeElement) return;
  const active = document.activeElement;
  const body = typeof document.body === 'undefined' ? null : document.body;
  if (body && active !== body && active !== document.documentElement) return;
  if (state.busy || !state.count) return;
  const target = !pasteBtn.disabled ? pasteBtn
    : (!latestBtn.hidden && !latestBtn.disabled ? latestBtn
      : (!cancelBtn.disabled ? cancelBtn : null));
  if (target && typeof target.focus === 'function') target.focus();
}

function render() {
  summaryEl.textContent = notice || `这一摞 · ${state.count} 项`;
  pasteBtn.disabled = state.busy || state.selected < 1;
  pasteBtn.textContent = state.busy ? '正在粘贴…' : `粘贴 ${state.selected} 项`;
  latestBtn.hidden = state.count < 2;
  latestBtn.disabled = state.busy || state.count < 1;
  cancelBtn.disabled = state.busy;
  clearBtn.disabled = state.busy || state.count < 1;
  clearBtn.textContent = clearArmed ? '再点一次清空' : '清空';
  holdoffBtn.disabled = state.busy || state.count < 1;
  syncCards();
  ensureDefaultFocus();
}

function applyState(next) {
  const count = Number(next?.count);
  const selected = Number(next?.selected);
  const busy = next?.busy === true;
  const items = Array.isArray(next?.items) ? next.items : [];
  const changed = count !== state.count || selected !== state.selected;
  state = {
    count: Number.isFinite(count) && count > 0 ? Math.floor(count) : 0,
    selected: Number.isFinite(selected) && selected > 0 ? Math.floor(selected) : 0,
    busy,
    items,
  };
  if (changed && !busy) { notice = ''; disarmClear(); }
  render();
}

try {
  window.stashBar.onState(next => applyState(next));
  Promise.resolve(window.stashBar.state?.()).then(next => { if (next && next.count !== undefined) applyState(next); }).catch(() => {});
} catch { /* 状态推送接不上时，按钮还能按当前显示尝试一次。 */ }

pasteBtn.addEventListener('click', async () => {
  if (state.busy) return;
  disarmClear();
  try {
    const result = await window.stashBar.send();
    if (result && result.pasted !== true && result.message) setNotice(result.message);
  } catch (error) {
    setNotice(`没能粘贴：${error?.message || error}`);
  }
});

latestBtn.addEventListener('click', async () => {
  if (state.busy) return;
  disarmClear();
  try {
    const result = await window.stashBar.sendLatest();
    if (result && result.pasted !== true && result.message) setNotice(result.message);
  } catch (error) {
    setNotice(`没能粘贴：${error?.message || error}`);
  }
});

cancelBtn.addEventListener('click', () => {
  disarmClear();
  Promise.resolve(window.stashBar.cancel()).catch(error => setNotice(`没能收起：${error?.message || error}`));
});

clearBtn.addEventListener('click', async () => {
  if (state.busy || state.count < 1) return;
  if (!clearArmed) {
    clearArmed = true;
    clearTimeout(clearTimer);
    clearTimer = setTimeout(() => { clearArmed = false; render(); }, 2600);
    render();
    return;
  }
  clearArmed = false;
  clearTimeout(clearTimer);
  try {
    const result = await window.stashBar.clear();
    if (result?.ok) notice = '';
  } catch (error) {
    setNotice(`没能清空：${error?.message || error}`);
  }
  render();
});

holdoffBtn.addEventListener('click', async () => {
  if (state.busy || state.count < 1) return;
  disarmClear();
  try {
    const result = await window.stashBar.holdOff();
    if (result && result.ok === false && result.message) setNotice(result.message);
  } catch (error) {
    setNotice(`没能暂停攒摞：${error?.message || error}`);
  }
});

window.addEventListener('keydown', event => {
  if (event.key === 'Escape') {
    event.preventDefault();
    disarmClear();
    Promise.resolve(window.stashBar.cancel()).catch(() => {});
    return;
  }
  if (event.key === 'ArrowRight' || event.key === 'ArrowLeft') {
    if (event.ctrlKey || event.altKey || event.metaKey) return;
    if (!focusableControls().length) return;
    event.preventDefault();
    moveFocus(event.key === 'ArrowRight' ? 1 : -1);
  }
});

render();
