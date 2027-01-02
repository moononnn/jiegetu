/* 剪贴板历史页：只通过窄 IPC 取列表与动作；不碰 fs、不拼绝对路径、不执行 HTML。
   交互模型：点行选中，双击或回车粘贴；复制/收藏/删除在行内，备注与置顶在底部选中条。
   搜索 200ms 防抖；旧查询结果不能覆盖新查询；过滤/翻页时明确清空选择。 */
(() => {
  'use strict';
  const host = window.clipboardHost;
  const el = id => document.getElementById(id);
  const list = el('list');
  const empty = el('empty');
  const statusLine = el('status');
  const statusDot = el('statusDot');
  const gate = el('gate');
  const search = el('search');
  const kinds = el('kinds');
  const sourceFilter = el('sourceFilter');
  const sourceTrigger = el('sourceTrigger');
  const sourceLabel = el('sourceLabel');
  const sourceMenu = el('sourceMenu');
  const prev = el('prev');
  const next = el('next');
  const pageInfo = el('pageInfo');
  const selectionBar = el('selectionBar');
  const noteButton = el('note');
  const lockButton = el('lock');
  const pinButton = el('pin');
  const pickedBar = el('pickedBar');
  const annotateButton = el('annotate');
  const copyManyButton = el('copyMany');
  const sendManyButton = el('sendMany');
  const clearPickButton = el('clearPick');
  const pickInfo = el('pickInfo');
  const panel = el('panel');
  const panelBoard = el('panelBoard');
  const panelGrid = el('panelGrid');
  const panelHint = el('panelHint');
  const panelImageInput = el('panelImageInput');
  let panelImageOrder = 0;
  let panelImageBusy = false;
  let imageDropCell;
  const settingsModal = el('settingsModal');
  const textModal = el('textModal');
  const confirmModal = el('confirmModal');
  const confirmTitle = el('confirmTitle');
  const confirmMessage = el('confirmMessage');
  const confirmDetail = el('confirmDetail');
  const confirmOk = el('confirmOk');
  let confirmResolve = null;
  const textInput = el('textInput');
  const textHint = el('textHint');
  const staleRefresh = el('staleRefresh');
  const stashModal = el('stashModal');
  const stashList = el('stashList');
  const lightbox = el('lightbox');
  const stage = el('lightboxStage');
  const lightboxImage = el('lightboxImage');
  const lightboxBack = el('lightboxBack');
  let previewTrigger;
  const toast = el('toast');
  let toastTimer;
  // 收藏分组：标签栏、选分组菜单、新建/改名弹窗。
  const favGroupsBar = el('favGroups');
  const favPickMenu = el('favPickMenu');
  const favPickButton = el('favPick');
  const pickGroupButton = el('pickGroup');
  const favGroupModal = el('favGroupModal');
  const favGroupInput = el('favGroupInput');
  const favGroupHint = el('favGroupHint');
  const favGroupTitle = el('favGroupTitle');
  const favGroupSave = el('favGroupSave');
  favPickMenu.hidden = true;
  favGroupModal.hidden = true;

  const state = {
    clipboard: undefined,
    phase: 'stopped',
    tab: 'history',
    query: '',
    kind: '',
    // 按来源筛：空字符串是“全部来源”。sources 是菜单用的清单，只在开窗/刷新时拉。
    source: '',
    sources: [],
    page: 1,
    rows: [],
    stashes: [],
    total: 0,
    pages: 1,
    selectedId: null,
    detail: undefined,
    // 多选只用于“一起批注”：选图不改变当前单击选中。
    picked: new Set(),
    groups: [],
    // 便签墙：panelRows 按摆放顺序排好，panelMax 是格子上限。
    panelRows: [],
    panelMax: 9,
    // 正在拖的那一格（pointer 自己算，不用原生 draggable）；拖完的短暂时间里不算点击。
    slotDrag: null,
    slotClickGuardAt: 0,
    requestSeq: 0,
    objectUrls: new Map(),
    // 收藏分组：favGroup 是正在看的分组（-1 默认，正数自定义组 id），一进来就看默认。
    favGroup: -1,
    favGroups: [],
    favTotal: 0,
    favDefault: 0,
    busy: false,
    revision: null,
    lightboxUrl: null,
    // 看大图时的缩放/平移：scale 相对“适应窗口”，1 就是刚打开看到的那个大小。
    view: { scale: 1, x: 0, y: 0, dragging: false, moved: false, lastDragAt: 0, startX: 0, startY: 0, originX: 0, originY: 0 },
    lightboxId: null,
    // 预览请求代次：关窗/关预览/另开一张都会 +1，晚到的 image/imageFull 回包对不上就丢弃。
    previewSeq: 0,
    fullRequested: false,
    // 正在改文字的那条记录；关弹窗就置空，回包对不上时不算数。
    editingId: null,
    // 正在便签墙的空格子上写新的（跟“改已有的那条”共用同一个输入框）。
    writingNew: false,
    // 一摞预览里正在看的那一摞，以及预览图片的 blob URL（关预览时一起回收）。
    stashDetail: null,
    stashUrls: []
  };
  let searchTimer = null;
  let hidden = false;
  let hiddenVisibility = 0;
  let hiddenReleaseSent = 0;
  let lastKeep = '';
  let initialStateReady = false;
  let pendingResume;
  let deferredRefresh = false;
  let pendingOps = 0;
  const KIND_MARK = { text: '字', link: '链', image: '图', files: '件', stash: '摞' };
  const fileName = value => String(value || '').split(/[\\/]/).pop() || String(value || '');
  const iconTemplates = el('iconTemplates');
  function iconNode(name) {
    const source = iconTemplates.content.querySelector(`[data-icon="${name}"]`);
    return source ? source.cloneNode(true) : null;
  }

  let transientUntil = 0;
  // 阶段状态：每次 syncChrome 都会刷新，不保留。
  function setStatus(text, tone = '') {
    transientUntil = 0;
    statusLine.textContent = text || '';
    statusLine.dataset.tone = tone;
    statusDot.dataset.tone = tone;
  }
  // 操作结果：停留几秒，期间 syncChrome 不覆盖。
  function setResult(text, tone = '', holdMs = 4200) {
    transientUntil = Date.now() + holdMs;
    statusLine.textContent = text || '';
    statusLine.dataset.tone = tone;
    statusDot.dataset.tone = tone;
  }

  // 贴在列表顶部的小提示，几秒后自己收；只用于失败这种“你已经看不到窗口”的事。
  function showToast(text, tone = '', ms = 3200) {
    if (!text) return;
    toast.textContent = text;
    toast.dataset.tone = tone;
    toast.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { toast.hidden = true; }, ms);
  }

  // 悬停提示统一交给页面引入的 tooltip.js（#app-tooltip），这里不再自己画一层。

  function formatTime(ms) {
    if (!Number.isFinite(ms)) return '';
    const date = new Date(ms);
    const now = new Date();
    const sameDay = date.toDateString() === now.toDateString();
    const pad = value => String(value).padStart(2, '0');
    if (sameDay) return `${pad(date.getHours())}:${pad(date.getMinutes())}`;
    if (date.getFullYear() === now.getFullYear()) return `${date.getMonth() + 1}月${date.getDate()}日 ${pad(date.getHours())}:${pad(date.getMinutes())}`;
    return `${date.getFullYear()}年${date.getMonth() + 1}月${date.getDate()}日`;
  }

  function phaseText() {
    const clipboard = state.clipboard;
    if (!clipboard || !clipboard.enabled) return { text: '记录未开启 · 历史仍可查看和复制', tone: 'warn' };
    if (state.phase === 'interrupted') return { text: '记录已中断 · 关掉再打开记录能重启监听', tone: 'warn' };
    if (clipboard.paused || state.phase === 'paused') return { text: '已暂停记录 · 新的复制不会入库', tone: 'warn' };
    if (state.phase === 'ready') return { text: '正在记录 · 只存在本机', tone: 'ok' };
    return { text: '正在准备监听…', tone: '' };
  }

  // —— 来源下拉 ——
  // 选项只在打开菜单那一刻按最新数据画：切类型/删条目都会改掉各来源的条数，
  // 平时只存一份缓存，不每次刷新都重建 DOM。
  function sourceText(name) { return String(name || '').replace(/\.exe$/i, ''); }

  async function loadSources() {
    try {
      const list = await host.sources();
      state.sources = Array.isArray(list) ? list : [];
      // 选中的来源一条都不剩了，就回到全部，免得卡在一个空筛里。
      if (state.source && !state.sources.some(item => item.source === state.source)) {
        state.source = '';
        syncChrome();
      }
    } catch { /* 读不到来源清单不影响列表本身 */ }
  }

  function renderSourceMenu() {
    sourceMenu.textContent = '';
    const make = (value, name, count) => {
      const item = document.createElement('button');
      item.type = 'button';
      item.className = 'clip-source-item';
      item.dataset.source = value;
      item.setAttribute('role', 'option');
      item.setAttribute('aria-selected', state.source === value ? 'true' : 'false');
      const label = document.createElement('span');
      label.className = 'clip-source-name';
      label.textContent = name;
      const num = document.createElement('span');
      num.className = 'clip-source-count';
      num.textContent = String(count);
      item.append(label, num);
      return item;
    };
    const total = state.sources.reduce((sum, item) => sum + (item.count || 0), 0);
    sourceMenu.append(make('', '全部来源', total));
    for (const item of state.sources) sourceMenu.append(make(item.source, sourceText(item.source), item.count || 0));
  }

  function setSourceMenu(open) {
    if (open) renderSourceMenu();
    sourceMenu.hidden = !open;
    sourceTrigger.setAttribute('aria-expanded', open ? 'true' : 'false');
  }

  // 设置里关掉「一摞」时，页签藏起来、不在那一页上停留；已有摞记录还在库里。
  const stashTabButton = [...document.querySelectorAll('.clip-tabs button')].find(tab => tab.dataset.tab === 'stash') || null;
  function syncStashTab() {
    const on = !(state.clipboard && state.clipboard.stashEnabled === false);
    if (stashTabButton) stashTabButton.hidden = !on;
    if (on || state.tab !== 'stash') return;
    state.tab = 'history';
    state.page = 1;
    for (const tab of document.querySelectorAll('.clip-tabs button')) {
      tab.setAttribute('aria-selected', tab.dataset.tab === 'history' ? 'true' : 'false');
    }
  }

  function syncChrome() {
    syncStashTab();
    const clipboard = state.clipboard;
    const enabled = Boolean(clipboard && clipboard.enabled);
    gate.hidden = enabled;
    const status = phaseText();
    if (Date.now() >= transientUntil) setStatus(status.text, status.tone);

    const selected = state.rows.find(row => row.id === state.selectedId);
    const isGroups = state.tab === 'groups';
    const isStash = state.tab === 'stash';
    // 面板和批注组都不是“一页历史”：不翻页、不勾选、不筛选。
    const noRowsView = isGroups || state.tab === 'panel';
    const pickedCount = state.picked.size;
    // 单条动作与批量动作不并列：一开始勾选，底栏就整套换成批量工具条。
    selectionBar.hidden = !selected || noRowsView || pickedCount > 0;
    if (selected) {
      pinButton.textContent = selected.pinned ? '取消置顶' : '置顶';
      pinButton.hidden = false;
      // 锁着（还没点开）的条不摆批注入口，不然弹窗会把批注原文露出来。
      noteButton.hidden = isRowLocked(selected);
      lockButton.textContent = selected.locked ? '解锁' : '加锁';
      lockButton.dataset.tip = selected.locked
        ? '解锁这一条，恢复正常显示'
        : '锁上后平时只显示马赛克，点一下才看原文';
      lockButton.hidden = false;
    }
    prev.disabled = state.page <= 1 || state.busy || noRowsView;
    next.disabled = state.page >= state.pages || state.busy || noRowsView;
    // 面板视图没有“页”这回事，箭头留着只会让人以为还有下一页。
    prev.hidden = state.tab === 'panel';
    next.hidden = state.tab === 'panel';
    pageInfo.textContent = isGroups ? `共 ${state.groups.length} 个批注组`
      : state.tab === 'panel' ? `便签墙 ${state.panelRows.length} / ${state.panelMax} 格`
      : isStash ? `${state.page} / ${state.pages} 页 · ${state.total} 摞`
      : `${state.page} / ${state.pages} 页 · ${state.total} 条`;

    // 只有历史/收藏吃列表数据，其它页面上那个“有新复制”按了也没用。
    if (noRowsView) staleRefresh.hidden = true;
    const pickedImages = state.rows.filter(row => state.picked.has(row.id) && row.kind === 'image').length;
    pickedBar.hidden = noRowsView || pickedCount === 0;
    annotateButton.disabled = state.busy || pickedImages < 2;
    annotateButton.dataset.tip = pickedImages >= 2
      ? '把勾选的图片放进一个批注组'
      : '至少勾两张图才能一起批注';
    copyManyButton.disabled = state.busy;
    sendManyButton.disabled = state.busy;
    clearPickButton.disabled = state.busy;
    pickInfo.textContent = pickedCount ? `已勾 ${pickedCount} 条` : '';
    kinds.hidden = noRowsView || isStash;
    // 收藏分组标签只在收藏页签露出来；底栏的「分组」按钮跟着选中/勾选与忙闲变。
    favGroupsBar.hidden = state.tab !== 'favorite';
    favPickButton.disabled = state.busy;
    pickGroupButton.disabled = state.busy;
    // 批注组和便签墙不是“一页历史”，来源筛选在这里没意义；一摞页也不按类型/来源筛。
    sourceFilter.hidden = noRowsView || isStash;
    sourceFilter.classList.toggle('is-filtered', Boolean(state.source));
    sourceLabel.textContent = state.source ? sourceText(state.source) : '来源';
    maybeReleaseHidden();
  }

  function clearSelection() {
    pendingResume = undefined;
    state.selectedId = null;
    state.detail = undefined;
    state.picked.clear();
    for (const url of state.objectUrls.values()) { try { URL.revokeObjectURL(url); } catch { /* 已释放。 */ } }
    state.objectUrls.clear();
  }

  function revokeFor(id) {
    const url = state.objectUrls.get(id);
    if (url) { try { URL.revokeObjectURL(url); } catch { /* 已释放。 */ } state.objectUrls.delete(id); }
  }

  async function refresh({ keepScroll = false } = {}) {
    if (hidden) { deferredRefresh = true; maybeReleaseHidden(); return; }
    const seq = ++state.requestSeq;
    // 自动刷新时记下滚动位置：新内容不该把正在看的这一屏撞回顶部。
    const resume = pendingResume;
    const scroller = state.tab === 'panel' ? panelBoard : list;
    const scrollTop = resume ? resume.scrollTop : keepScroll ? scroller.scrollTop : 0;
    state.busy = true;
    syncChrome();
    try {
      if (state.tab === 'groups') {
        const groups = await host.groups();
        if (seq !== state.requestSeq) return;
        if (hidden) { deferredRefresh = true; return; }
        state.groups = Array.isArray(groups) ? groups : [];
        state.rows = [];
        renderGroups();
        return;
      }
      if (state.tab === 'panel') {
        const board = await host.panelList();
        if (seq !== state.requestSeq) return;
        if (hidden) { deferredRefresh = true; return; }
        state.panelMax = board?.max || 9;
        state.panelRows = Array.isArray(board?.rows) ? board.rows : [];
        state.rows = [];
        renderPanel();
        return;
      }
      if (state.tab === 'favorite') await loadFavoriteGroups();
      if (seq !== state.requestSeq) return;
      const result = await host.list({
        query: state.query,
        kind: state.tab === 'stash' ? 'stash' : state.kind,
        source: state.tab === 'stash' ? undefined : (state.source || undefined),
        favorite: state.tab === 'favorite', page: state.page,
        ...(state.tab === 'favorite' ? { group: state.favGroup } : {})
      });
      if (seq !== state.requestSeq) return; // 旧查询结果直接丢弃
      if (hidden) { deferredRefresh = true; return; }
      state.rows = Array.isArray(result.rows) ? result.rows : [];
      state.stashes = Array.isArray(result.stashes) ? result.stashes : [];
      state.total = result.total || 0;
      state.pages = result.pages || 1;
      state.page = result.page || 1;
      if (state.tab === 'stash') renderStashes(); else render();
      loadSources();
      if (resume?.selectedId && state.rows.some(row => row.id === resume.selectedId)) select(resume.selectedId);
      if (state.tab === 'history' || state.tab === 'favorite' || state.tab === 'stash') staleRefresh.hidden = true;
    } catch (error) {
      if (seq !== state.requestSeq) return;
      if (hidden) { deferredRefresh = true; return; }
      state.rows = [];
      state.stashes = [];
      state.total = 0;
      state.pages = 1;
      render();
      setResult(`读取历史失败：${error?.message || error}`, 'warn');
    } finally {
      if (seq === state.requestSeq) {
        if (!hidden && resume) {
          pendingResume = undefined;
          if (resume.tab === state.tab) scroller.scrollTop = scrollTop;
        } else if (!hidden && keepScroll) scroller.scrollTop = scrollTop;
        state.busy = false;
        syncChrome();
      }
    }
  }

  function isPositiveVisibility(value) {
    return Number.isSafeInteger(value) && value > 0;
  }

  // 普通浏览只需四个定位字段。输入、勾选、待确认和在途操作仍保留原页面。
  function keepReason() {
    if (state.query || search.value || searchTimer) return 'search';
    if (state.kind || state.source || !sourceMenu.hidden) return 'filter';
    if (state.picked.size) return 'picked';
    if (!panel.hidden || !textModal.hidden || !settingsModal.hidden || !confirmModal.hidden || !stashModal.hidden || confirmResolve ||
        state.editingId !== null || state.writingNew || textInput.value) return 'editing';
    if (state.slotDrag || panelImageBusy || state.busy || pendingOps > 0) return 'busy';
    if (!initialStateReady) return 'transition';
    return '';
  }

  function maybeReleaseHidden(retry = true) {
    // 老预载只认代次，不能把“保留”发给它，否则会被当成同意释放。
    if (!hidden || !isPositiveVisibility(hiddenVisibility) || !host.supportsHiddenResume || typeof host.releaseHidden !== 'function') return;
    if (hiddenReleaseSent === hiddenVisibility) return;
    const keep = keepReason();
    if (keep && keep === lastKeep) return;
    lastKeep = keep;
    if (!keep) hiddenReleaseSent = hiddenVisibility;
    const resume = keep ? undefined : pendingResume || {
      tab: state.tab, page: state.page, selectedId: state.selectedId,
      scrollTop: Math.max(0, (state.tab === 'panel' ? panelBoard : list).scrollTop || 0)
    };
    const visibility = hiddenVisibility;
    const retryOnce = () => {
      if (!retry || keep) return;
      setTimeout(() => {
        if (!hidden || visibility !== hiddenVisibility || hiddenReleaseSent !== visibility) return;
        hiddenReleaseSent = 0;
        maybeReleaseHidden(false);
      }, 1000);
    };
    try { host.releaseHidden(visibility, resume, keep)?.catch?.(retryOnce); }
    catch { retryOnce(); }
  }

  function beginPendingOp() { pendingOps += 1; }
  function endPendingOp() {
    pendingOps = Math.max(0, pendingOps - 1);
    if (pendingOps === 0) maybeReleaseHidden();
  }

  // 会动的 GIF 条目：主进程标了 animation，页面就按动图处理，不把它当静态截图。
  const isAnimation = row => Boolean(row && row.animation === true);

  function buildThumb(row, locked = false) {
    const thumb = document.createElement('div');
    thumb.className = 'clip-thumb';
    thumb.dataset.id = String(row.id);
    const animated = isAnimation(row);
    const mark = document.createElement('span');
    mark.className = animated ? 'clip-mark clip-mark-gif' : 'clip-mark';
    if (locked) {
      // 锁住：不拿缩略图，也不接「看大图」的 click，点它跟点整行一样先解锁。
      thumb.classList.add('is-locked');
      thumb.dataset.tip = '已锁住，点一下解锁';
      mark.textContent = '锁';
      thumb.append(mark);
      return thumb;
    }
    mark.textContent = animated ? 'GIF' : row.kind === 'image' ? '图' : (KIND_MARK[row.kind] || '字');
    thumb.append(mark);
    // 文件条目只有“整条都是图片文件”才会带上封面缩略图。
    if (row.kind === 'image' || row.thumbHash || animated) {
      thumb.classList.add('zoomable');
      thumb.dataset.tip = animated ? '点开看动图' : '点开看大图';
      thumb.addEventListener('click', event => { event.stopPropagation(); openLightbox(row.id); });
    }
    return thumb;
  }

  // —— 看大图 ——
  const ZOOM_MIN = 0.3, ZOOM_MAX = 8, ZOOM_STEP = 1.18;
  // 拖动不能把图拖出去：图片大于舞台时才允许平移，并且边缘不能进到舞台里面。
  // 这就是“看大图该有的手感”：没放大时拖不动（因为整张已经看得见），缩小到适应时自动居回来。
  function clampView() {
    const view = state.view;
    const rect = stage.getBoundingClientRect();
    const baseW = (lightboxImage.offsetWidth || 0) * view.scale;
    const baseH = (lightboxImage.offsetHeight || 0) * view.scale;
    if (!baseW || !baseH || !rect.width || !rect.height) { view.x = 0; view.y = 0; return false; }
    const maxX = Math.max(0, (baseW - rect.width) / 2);
    const maxY = Math.max(0, (baseH - rect.height) / 2);
    view.x = Math.min(maxX, Math.max(-maxX, view.x));
    view.y = Math.min(maxY, Math.max(-maxY, view.y));
    return maxX > 0 || maxY > 0;
  }
  function applyView() {
    const view = state.view;
    // 整张都看得见就不该能拖，光标也不该是抓手。
    const pannable = clampView();
    lightboxImage.style.transform = `translate(${view.x}px, ${view.y}px) scale(${view.scale})`;
    const percent = Math.round(view.scale * 100);
    el('zoomReset').textContent = view.scale === 1 ? '适应' : `${percent}%`;
    stage.classList.toggle('zoomed', view.scale > 1.02);
    stage.classList.toggle('pannable', pannable);
  }
  function resetView() {
    state.view.scale = 1; state.view.x = 0; state.view.y = 0;
    applyView();
  }
  // 以指针为不动点缩放：放大时指着哪里，哪里就留在原地。
  function zoomAt(nextScale, offsetX, offsetY) {
    const view = state.view;
    const scale = Math.min(ZOOM_MAX, Math.max(ZOOM_MIN, nextScale));
    if (scale === view.scale) return;
    const ratio = scale / view.scale;
    view.x = offsetX - (offsetX - view.x) * ratio;
    view.y = offsetY - (offsetY - view.y) * ratio;
    view.scale = scale;
    applyView();
    // 放大超过一点就换原图：预览图最长边只有 1600，再放就是糊的。
    if (scale > 1.2) ensureFullImage();
  }
  // 原图按需加载，只取一次；拿不到就继续用预览图，不报错。
  async function ensureFullImage() {
    if (state.fullRequested) return;
    const id = state.lightboxId;
    if (!id || typeof host.imageFull !== 'function') return;
    // 动图手上已经是原始 GIF，没有“更高清的那一份”可换。
    const row = state.rows.find(item => item.id === id);
    if (isAnimation(row)) return;
    state.fullRequested = true;
    const seq = state.previewSeq;
    let bytes;
    try { bytes = await host.imageFull(id); }
    catch { return; }
    // 先守住空/无效字节：空响应不能顶掉已经在看的那张预览。
    if (!bytes || !bytes.length) return;
    // 期间关掉了预览/换了图/收回窗口：晚到的回包不能把大图又打开。
    if (seq !== state.previewSeq || state.lightboxId !== id || lightbox.hidden) return;
    const url = URL.createObjectURL(new Blob([bytes], { type: 'image/png' }));
    const previous = state.lightboxUrl;
    state.lightboxUrl = url;
    lightboxImage.src = url;
    if (previous) { try { URL.revokeObjectURL(previous); } catch { /* 已释放。 */ } }
  }
  function centerOffset() {
    const rect = stage.getBoundingClientRect();
    return { x: rect.width / 2, y: rect.height / 2, rect };
  }
  async function openLightbox(id, fallbackRow) {
    const row = state.rows.find(item => item.id === id) || fallbackRow;
    if (!row || (row.kind !== 'image' && !row.thumbHash && !isAnimation(row))) return;
    const seq = ++state.previewSeq;
    const animated = isAnimation(row);
    let bytes, mime = 'image/png', frames = null;
    // 动图拿原文件字节直接播，不转成 PNG（转了动画就没了）。
    if (animated && typeof host.animation === 'function') {
      try { frames = await host.animation(id); } catch { frames = null; }
      // 读图期间关掉预览、关窗或另开了一张：这次回包作废。
      if (seq !== state.previewSeq) return;
      if (frames && frames.bytes && frames.bytes.length) { bytes = frames.bytes; mime = frames.mime || 'image/gif'; }
    }
    if (!bytes) {
      try { bytes = await host.image(id); }
      catch (error) {
        // 这次请求已经作废（关了预览/换了图/收了窗口）就别用旧错误去盖当前状态。
        if (seq === state.previewSeq) setResult(`大图没读出来：${error?.message || error}`, 'warn');
        return;
      }
      // 读图期间关掉预览、关窗或另开了一张：这次回包作废。
      if (seq !== state.previewSeq) return;
    }
    if (!bytes || !bytes.length) {
      setResult(animated ? '这个 GIF 的原文件不在了，这条只剩名字了。' : '这张图读不出来，可能原件已经不在了。', 'warn');
      return;
    }
    closeLightbox();
    state.lightboxId = id;
    // 动图手上的已经是原始 GIF，不需要再换“原图”那一层。
    state.fullRequested = animated;
    state.lightboxUrl = URL.createObjectURL(new Blob([bytes], { type: mime }));
    lightboxImage.src = state.lightboxUrl;
    // 图还没布局时 offsetWidth 是 0，居中与边界要等它真出尺寸再算一次。
    // 只重算不重置：放大后换原图也会触发 onload，那一下把使用者刚放大的视图回正很吓人。
    lightboxImage.onload = () => { if (state.lightboxId === id) applyView(); };
    const shownWidth = (frames && frames.width) || row.width;
    const shownHeight = (frames && frames.height) || row.height;
    const stamp = formatTime(row.lastUsedAt || row.createdAt);
    el('lightboxMeta').textContent = shownWidth && shownHeight
      ? `${animated ? 'GIF 动图 · ' : ''}${shownWidth} × ${shownHeight} · ${stamp}`
      : `${animated ? 'GIF 动图 · ' : ''}${stamp}`;
    lightbox.hidden = false;
    resetView();
    // 动图不进图片编辑页：编辑页只吃静态图，进去就只剩首帧。
    el('lightboxEdit').hidden = !host.openEditor || animated;
    previewTrigger = document.activeElement;
    lightboxBack.focus({ preventScroll: true });
  }
  function closeLightbox() {
    // 无论原本开没开，关一次就作废所有在途的 image/imageFull 回包。
    state.previewSeq += 1;
    if (lightbox.hidden) return false;
    lightbox.hidden = true;
    state.lightboxId = null;
    resetView();
    if (state.lightboxUrl) { try { URL.revokeObjectURL(state.lightboxUrl); } catch { /* 已释放。 */ } state.lightboxUrl = null; }
    lightboxImage.removeAttribute('src');
    if (previewTrigger?.isConnected) previewTrigger.focus({ preventScroll: true });
    previewTrigger = null;
    return true;
  }

  function buildActions(row) {
    const actions = document.createElement('div');
    actions.className = 'clip-actions';
    const make = (act, title, icon, extra = '') => {
      const button = document.createElement('button');
      button.type = 'button';
      button.className = `clip-act${extra}`;
      button.dataset.act = act;
      button.dataset.tip = title;
      button.setAttribute('aria-label', title);
      const node = icon ? iconNode(icon) : null;
      if (node) button.append(node);
      return button;
    };
    actions.append(
      make('copy', '复制到剪贴板', 'copy'),
      // 只有文字类才能改内容：图片、文件改了也没地方存。
      ...(row.kind === 'text' || row.kind === 'link' ? [make('edit-text', '修改内容', 'edit')] : []),
      // 批注与加锁直接摆在行上：底栏要选中一条才露，而点行会直接粘走收窗。
      make('note', row.note ? '改批注' : '写批注', 'note'),
      make('lock', '加锁', 'lock'),
      make('favorite', '收藏', 'star', ' star'),
      make('panel', row.panelOrder > 0 ? '从便签墙拿下来' : '贴进便签墙', 'panel'),
      make('remove', '删除这条', 'remove', ' clip-act-danger')
    );
    const star = actions.querySelector('[data-act="favorite"]');
    star.setAttribute('aria-pressed', row.favorite ? 'true' : 'false');
    actions.querySelector('[data-act="panel"]').setAttribute('aria-pressed', row.panelOrder > 0 ? 'true' : 'false');
    return actions;
  }

  // 锁着的条目：只露马赛克。
  function isRowLocked(row) {
    return Boolean(row && row.locked);
  }

  // 列表当前用的缩略图观察器。
  let rowObserver = null;

  // 点一下解锁：直接取消这条的锁、恢复正常显示，下次呼出也不会再糊上。
  async function unlockRow(id) {
    const row = state.rows.find(item => item.id === id);
    if (!row || !row.locked) return;
    try {
      await host.locked(id, false);
      await refresh({ keepScroll: true });
      select(id);
      setResult('已解锁，这条恢复正常显示。', 'ok');
    } catch (error) { setResult(`解锁没成功：${error?.message || error}`, 'warn'); }
  }

  function render() {
    list.textContent = '';
    panelBoard.hidden = true;
    if (state.tab === 'favorite') renderFavGroups();
    list.hidden = state.rows.length === 0;
    for (const id of [...state.objectUrls.keys()]) revokeFor(id);
    if (!state.rows.length) {
      empty.hidden = false;
      empty.textContent = state.query || state.kind || state.source || state.tab === 'favorite'
        ? '这个筛选下还没有记录。'
        : (state.clipboard && state.clipboard.enabled ? '还没有记录。复制点什么，它会自己出现在这里。' : '记录未开启，所以这里还是空的。');
    } else empty.hidden = true;

    const observer = new IntersectionObserver(entries => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        const node = entry.target;
        observer.unobserve(node);
        const id = Number(node.dataset.id);
        if (id) loadThumb(id, node);
      }
    }, { root: list, threshold: 0.01 });
    rowObserver = observer;

    for (const row of state.rows) list.append(buildRow(row));
    syncChrome();
  }

  // 列表里的一条：锁着的只摆马赛克和解锁提示，原文、备注、标签都不放进 DOM。
  function buildRow(row) {
    const locked = isRowLocked(row);
    const item = document.createElement('article');
    item.className = 'clip-row';
    if (locked) item.classList.add('is-locked');
    item.setAttribute('role', 'option');
    item.dataset.id = String(row.id);
    item.dataset.pinned = row.pinned ? 'true' : 'false';
    item.dataset.locked = locked ? 'true' : 'false';
    item.setAttribute('aria-selected', state.selectedId === row.id ? 'true' : 'false');
    item.setAttribute('tabindex', '-1');

    const pick = document.createElement('input');
    pick.type = 'checkbox';
    pick.className = 'clip-pick';
    pick.checked = state.picked.has(row.id);
    pick.dataset.tip = row.kind === 'image' ? '勾上用于一起批注' : '这条不是图片，不会进批注组';
    pick.addEventListener('click', event => { event.stopPropagation(); togglePick(row.id, pick.checked); });

    const thumb = buildThumb(row, locked);
    if (!locked && rowObserver && (row.kind === 'image' || row.thumbHash || isAnimation(row))) rowObserver.observe(thumb);

    const main = document.createElement('div');
    main.className = 'clip-main';
    if (locked) {
      const preview = document.createElement('p');
      preview.className = 'clip-preview clip-preview-locked';
      const long = document.createElement('span');
      long.className = 'clip-mosaic';
      long.setAttribute('aria-hidden', 'true');
      const short = document.createElement('span');
      short.className = 'clip-mosaic clip-mosaic-short';
      short.setAttribute('aria-hidden', 'true');
      preview.append(long, short);
      const meta = document.createElement('div');
      meta.className = 'clip-meta';
      const hint = document.createElement('span');
      hint.className = 'clip-locked-hint';
      hint.textContent = '已锁住';
      // 光写“点一下解锁”不算按钮，摆个真按钮出来，点哪里都行。
      const unlock = document.createElement('button');
      unlock.type = 'button';
      unlock.className = 'clip-unlock';
      unlock.textContent = '解锁查看';
      unlock.dataset.tip = '先显示原文，不粘贴；再点这一条才粘走';
      unlock.addEventListener('click', event => { event.stopPropagation(); unlockRow(row.id); });
      meta.append(hint, unlock);
      main.append(preview, meta);
    } else {
      const preview = document.createElement('p');
      preview.className = 'clip-preview';
      const animated = isAnimation(row);
      const text = row.kind === 'files'
        ? (animated
          ? `GIF 动图 · ${row.files?.length ? fileName(row.files[0]) : '原文件'}`
          : (row.files?.length ? `${row.files.length} 个文件 · ${fileName(row.files[0])}` : '文件列表'))
        : (row.preview || row.text);
      if (text) preview.textContent = text;
      // 列表里只放文件名，完整路径留在悬停提示里，想知道在哪个文件夹再生开看。
      else if (row.kind === 'image') preview.textContent = '图片';
      else { preview.textContent = '（没有文字）'; preview.classList.add('empty'); }
      if (row.kind === 'files' && row.files?.length) preview.dataset.tip = row.files.join('\n');
      main.append(preview);

      // 批注单独一行，挂在预览下面；它不是元数据，不跟标签挤在一块。
      if (row.note) {
        const note = document.createElement('p');
        note.className = 'clip-note';
        note.textContent = row.note;
        main.append(note);
      }

      const meta = document.createElement('div');
      meta.className = 'clip-meta';
      const source = document.createElement('span');
      source.textContent = row.source ? row.source.replace(/\.exe$/i, '') : '来源未知';
      meta.append(source);
      const time = document.createElement('span');
      time.textContent = formatTime(row.lastUsedAt || row.createdAt);
      meta.append(time);
      if (row.stashId) {
        // 这条属于一摞：在行尾标上「一摞 n/N」，左侧加一道绿边；点标签跳到一摞分类。
        item.classList.add('in-stash');
        const stashTag = document.createElement('button');
        stashTag.type = 'button';
        stashTag.className = 'clip-stash-tag';
        stashTag.textContent = `一摞 ${row.stashPos}/${row.stashCount}`;
        stashTag.dataset.tip = '这条属于一摞，点一下到「一摞」分类';
        stashTag.addEventListener('click', event => {
          event.stopPropagation();
          if (stashTabButton && stashTabButton.hidden) return;
          switchTab('stash');
        });
        meta.append(stashTag);
      }
      if (row.kind === 'image' && row.width && row.height) {
        const size = document.createElement('span');
        size.textContent = `${row.width} × ${row.height}`;
        meta.append(size);
      }
      for (const tag of row.tags || []) {
        const chip = document.createElement('span');
        chip.className = 'tag';
        chip.textContent = tag;
        meta.append(chip);
      }
      // 收藏页里把这条挂的自定义分组用小字列出来（默认分组不列）。
      if (state.tab === 'favorite' && row.favorite && Array.isArray(row.favGroups)) {
        for (const group of row.favGroups) {
          const chip = document.createElement('span');
          chip.className = 'clip-fav-tag';
          chip.textContent = group.name;
          meta.append(chip);
        }
      }
      main.append(meta);
    }

    item.append(pick, thumb, main);
    // 锁着的时候不给行内动作（改文字、看大图都会露出内容），解锁后再出现。
    if (!locked) item.append(buildActions(row));
    // 点一下就用：选中的同时直接粘到刚才那个窗口，粘贴成功面板自己收起。
    // 按钮、勾选框、缩略图各有自己的动作，不往这里冒。
    item.addEventListener('click', event => {
      if (event.target instanceof Element && event.target.closest('.clip-act, .clip-pick')) return;
      // 勾着多选（准备一起批注）时点整条就是勾/取消这一条，不粘贴。
      if (state.picked.size > 0) { togglePick(row.id, !state.picked.has(row.id)); return; }
      // 锁着的先解锁，看原文；再点一下才粘走。
      if (isRowLocked(row)) { unlockRow(row.id); return; }
      select(row.id);
      pasteSelected();
    });
    return item;
  }

  // 一摞分类：每条摞记录是一组引用，点一下整摞粘到刚才的窗口。
  function renderStashes() {
    list.textContent = '';
    panelBoard.hidden = true;
    list.hidden = state.stashes.length === 0;
    for (const id of [...state.objectUrls.keys()]) revokeFor(id);
    if (!state.stashes.length) {
      empty.hidden = false;
      empty.textContent = state.query ? '这个搜索下还没有一摞。' : '还没有一摞。连续复制或截图两样，就会记在这里。';
    } else empty.hidden = true;
    const observer = new IntersectionObserver(entries => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        const node = entry.target;
        observer.unobserve(node);
        const id = Number(node.dataset.historyId);
        if (id) loadStashThumb(id, node);
      }
    }, { root: list, threshold: 0.01 });
    for (const group of state.stashes) {
      const item = document.createElement('article');
      item.className = 'clip-row clip-stash-row';
      item.setAttribute('role', 'option');
      item.dataset.id = String(group.id);
      item.dataset.stash = 'true';
      item.setAttribute('aria-selected', 'false');
      item.setAttribute('tabindex', '-1');
      const strip = document.createElement('div');
      strip.className = 'clip-stash-members';
      for (const member of group.members || []) {
        const cell = document.createElement('span');
        cell.className = 'clip-stash-cell' + (member.deleted ? ' is-deleted' : '');
        if (!member.deleted && member.kind === 'image' && member.historyId) {
          cell.dataset.historyId = String(member.historyId);
          observer.observe(cell);
        } else {
          cell.textContent = member.deleted ? '已删' : (KIND_MARK[member.kind] || '字');
        }
        strip.append(cell);
      }
      const main = document.createElement('div');
      main.className = 'clip-main';
      const preview = document.createElement('p');
      preview.className = 'clip-preview';
      preview.textContent = group.summary || `一摞 · ${group.count} 项`;
      const meta = document.createElement('div');
      meta.className = 'clip-meta';
      const label = document.createElement('span');
      label.className = 'clip-stash-label';
      label.textContent = `一摞 · ${group.count} 项`;
      meta.append(label);
      if (group.missing) {
        const gone = document.createElement('span');
        gone.className = 'warn';
        gone.textContent = `${group.missing} 项已删`;
        meta.append(gone);
      }
      const time = document.createElement('span');
      time.textContent = formatTime(group.updatedAt || group.createdAt);
      meta.append(time);
      main.append(preview, meta);
      const actions = document.createElement('div');
      actions.className = 'clip-actions';
      const makeAct = (act, title, icon) => {
        const button = document.createElement('button');
        button.type = 'button';
        button.className = 'clip-act' + (act === 'stash-remove' ? ' clip-act-danger' : '');
        button.dataset.act = act;
        button.dataset.tip = title;
        button.setAttribute('aria-label', title);
        const node = icon ? iconNode(icon) : null;
        if (node) button.append(node);
        return button;
      };
      actions.append(makeAct('stash-remove', '删除这一摞记录（单条历史还在）', 'remove'));
      item.append(strip, main, actions);
      // 点一下先看预览，再决定要不要复制激活。
      item.addEventListener('click', event => {
        if (event.target instanceof Element && event.target.closest('.clip-act')) return;
        openStashPreview(group);
      });
      list.append(item);
    }
    syncChrome();
  }

  async function loadStashThumb(id, node) {
    let url = state.objectUrls.get(id);
    if (!url) {
      try {
        const bytes = await host.thumb(id);
        if (!bytes || !bytes.length) return;
        url = URL.createObjectURL(new Blob([bytes], { type: blobType(bytes) }));
        state.objectUrls.set(id, url);
      } catch { return; }
    }
    node.textContent = '';
    const image = document.createElement('img');
    image.src = url;
    image.alt = '';
    node.append(image);
  }

  // 行内动作统一走委托：按钮是每次渲染新建的，不逐个挂监听。
  list.addEventListener('click', event => {
    const action = event.target instanceof Element ? event.target.closest('.clip-act') : null;
    if (!action) return;
    event.stopPropagation();
    const item = action.closest('.clip-row');
    const id = Number(item?.dataset.id);
    if (!id) return;
    const act = action.dataset.act;
    if (act === 'stash-remove') { removeStashById(id); return; }
    const row = state.rows.find(entry => entry.id === id);
    if (!row) return;
    switch (action.dataset.act) {
      case 'copy': select(id); copyById(id); break;
      case 'edit-text': select(id); openTextEditor(id); break;
      case 'note': select(id); openPanel(); break;
      case 'lock': toggleLock(row); break;
      case 'favorite': toggleFavorite(id, !row.favorite); break;
      case 'panel': togglePanel(id, !(row.panelOrder > 0)); break;
      case 'remove': removeById(id); break;
      default: break;
    }
  });

  // 封面可能是 PNG（保透明）或 JPEG（照片省空间），按文件头认一下。
  function blobType(bytes) {
    if (bytes.length > 1 && bytes[0] === 0xff && bytes[1] === 0xd8) return 'image/jpeg';
    return 'image/png';
  }

  // GIF 的真实尺寸要等原文件字节到手才准，回来后补到这一行的时间后面。
  function fillAnimationSize(id, width, height) {
    if (!width || !height) return;
    const item = list.querySelector(`.clip-row[data-id="${id}"]`);
    const meta = item ? item.querySelector('.clip-meta') : null;
    if (!meta) return;
    let node = meta.querySelector('.clip-anim-size');
    if (!node) { node = document.createElement('span'); node.className = 'clip-anim-size'; meta.append(node); }
    node.textContent = `${width} × ${height}`;
  }

  async function loadThumb(id, node) {
    if (state.objectUrls.has(id)) return;
    const row = state.rows.find(entry => entry.id === id);
    // 锁着的条目不取缩略图，免得图片字节在解锁前就被读出来。
    if (isRowLocked(row)) return;
    // GIF 优先拿原文件播动画（缩略图也是动的）；拿不到再退回静态封面，不硬撑着显示坏图。
    if (isAnimation(row) && typeof host.animation === 'function') {
      try {
        const animated = await host.animation(id);
        if (animated && animated.bytes && animated.bytes.length) {
          const url = URL.createObjectURL(new Blob([animated.bytes], { type: animated.mime || 'image/gif' }));
          state.objectUrls.set(id, url);
          node.textContent = '';
          const image = document.createElement('img');
          image.src = url;
          image.alt = '';
          node.append(image);
          // 图上盖一个角标：动态缩略图也一眼能认出是 GIF，不是一张截图。
          const badge = document.createElement('span');
          badge.className = 'clip-mark clip-mark-gif';
          badge.textContent = 'GIF';
          node.append(badge);
          fillAnimationSize(id, animated.width, animated.height);
          return;
        }
      } catch { /* 落到静态封面。 */ }
    }
    try {
      const bytes = await host.thumb(id);
      if (!bytes || !bytes.length) return;
      const url = URL.createObjectURL(new Blob([bytes], { type: blobType(bytes) }));
      state.objectUrls.set(id, url);
      node.textContent = '';
      const image = document.createElement('img');
      image.src = url;
      image.alt = '';
      node.append(image);
    } catch { /* 缩略图失败不影响文字列表。 */ }
  }

  function togglePick(id, on) {
    if (on) state.picked.add(id); else state.picked.delete(id);
    // 前面那个小方框跟着对齐：点整条也能勾/取消，不只靠小方框。
    const box = list.querySelector(`.clip-row[data-id="${id}"] .clip-pick`);
    if (box) box.checked = on;
    syncChrome();
  }

  // 底栏的“取消勾选”：一次清空整组选择，勾选框跟着归位，列表不重拉也不跳位。
  function clearPicked() {
    if (!state.picked.size) return;
    state.picked.clear();
    for (const box of list.querySelectorAll('.clip-pick')) box.checked = false;
    syncChrome();
  }

  function renderGroups() {
    list.textContent = '';
    panelBoard.hidden = true;
    list.hidden = state.groups.length === 0;
    for (const id of [...state.objectUrls.keys()]) revokeFor(id);
    if (!state.groups.length) {
      empty.hidden = false;
      empty.textContent = '还没有批注组。勾选两张以上图片，点“一起批注”。';
    } else empty.hidden = true;
    for (const group of state.groups) {
      const item = document.createElement('article');
      item.className = 'clip-row clip-group';
      item.dataset.id = String(group.id);
      item.setAttribute('role', 'option');
      item.setAttribute('tabindex', '-1');
      const thumb = document.createElement('div');
      thumb.className = 'clip-thumb';
      const mark = document.createElement('span');
      mark.className = 'clip-mark';
      mark.textContent = '组';
      thumb.append(mark);
      const main = document.createElement('div');
      main.className = 'clip-main';
      const title = document.createElement('p');
      title.className = 'clip-preview';
      title.textContent = group.title || '批注组';
      const meta = document.createElement('div');
      meta.className = 'clip-meta';
      const time = document.createElement('span');
      time.textContent = `上次保存 ${formatTime(group.updatedAt)} · 第 ${group.revision} 版`;
      meta.append(time);
      main.append(title, meta);
      item.append(thumb, main);
      item.addEventListener('click', () => openGroup(group.id));
      list.append(item);
    }
    syncChrome();
  }

  // —— 便签墙 ——
  // 九格从上到下、从左到右就是便签墙上的摆放顺序。这里不放副本：格子指向的还是历史里那一条。
  function renderPanel() {
    // 重建前先收尾：万一拖着的时候被别的路径叫来重建，格子不能留着临时样式。
    resetSlotDrag();
    list.textContent = '';
    list.hidden = true;
    empty.hidden = true;
    panelBoard.hidden = false;
    panelGrid.textContent = '';
    // 不在这里清缩略图：拖动后重建面板时直接复用已有的 blob URL，不然九张图会闪一下。
    // （切回历史页时 render() 会统一回收。）
    panelHint.textContent = state.panelRows.length
      ? '便签墙按 Ctrl 拖出来的就是这九格。可以拖动换位，或把图片文件拖进空格。'
      : '便签墙还空着。可以写一句、选图片，也可以直接把图片文件拖进空格。';
    // 按格位摆：panelOrder 是 1..9 的具体位置，空位就留空槽，不往前挤。
    const byOrder = new Map(state.panelRows.map(row => [row.panelOrder, row]));
    for (let order = 1; order <= state.panelMax; order++) panelGrid.append(buildSlot(order - 1, byOrder.get(order) || null));
    syncChrome();
  }

  // 格脚的小动作：铅笔和 × 同一尺寸，hover 颜色分开（改是薄荷，拿下来是警示）。
  function slotAction(kind, tip, onClick) {
    const button = document.createElement('button');
    button.type = 'button';
    button.className = kind === 'edit' ? 'clip-slot-act clip-slot-edit' : 'clip-slot-act clip-slot-off';
    button.dataset.tip = tip;
    button.setAttribute('aria-label', tip);
    if (kind === 'edit') button.append(iconNode('edit'));
    else button.append(iconNode('close'));
    button.addEventListener('click', event => { event.stopPropagation(); onClick(); });
    return button;
  }

  function buildSlot(index, row) {
    const cell = document.createElement('article');
    cell.className = 'clip-slot';
    cell.setAttribute('role', 'listitem');
    const num = document.createElement('span');
    num.className = 'clip-slot-num';
    num.textContent = String(index + 1);
    if (!row) {
      cell.classList.add('is-blank');
      cell.dataset.emptyOrder = String(index + 1);
      const actions = document.createElement('div');
      actions.className = 'clip-slot-blank-row';
      const write = document.createElement('button');
      write.type = 'button';
      write.textContent = '写一句';
      write.addEventListener('click', openWriter);
      const pick = document.createElement('button');
      pick.type = 'button';
      pick.textContent = '选图片';
      pick.addEventListener('click', () => {
        if (panelImageBusy) return;
        panelImageOrder = index + 1;
        panelImageInput.value = '';
        panelImageInput.click();
      });
      actions.append(num, write, pick);
      cell.append(actions);
      return cell;
    }
    // 图片有两种来源：剪贴板里的图（kind=image）和从资源管理器复制的图片文件（kind=files），
    // 后者也有封面缩略图，便签墙上同样按图处理。
    const imageSlot = row.kind === 'image' || Boolean(row.thumbHash);
    cell.dataset.id = String(row.id);
    // 不用原生 draggable：拖动改由 pointer 自己算，才有跟手和让位动画。
    cell.dataset.tip = imageSlot ? '拖动换位置' : '拖动换位置，点一下改字';

    const stage = document.createElement('div');
    stage.className = 'clip-slot-stage';
    if (imageSlot) loadSlotThumb(row.id, stage);
    else {
      const text = document.createElement('p');
      text.className = 'clip-slot-text';
      text.textContent = (row.text || row.preview || '').replace(/\s+/g, ' ').slice(0, 80);
      stage.append(text);
    }
    const foot = document.createElement('div');
    foot.className = 'clip-slot-foot';
    const kind = document.createElement('span');
    kind.className = 'clip-slot-kind';
    kind.textContent = imageSlot ? '图片' : '文字';
    foot.append(num, kind);
    // 铅笔跟 × 并排：能改字这件事得看得见，不用猜。点格子本身也还是能改。
    if (!imageSlot) foot.append(slotAction('edit', '改这一格的字', () => openTextEditor(row.id)));
    foot.append(slotAction('off', '从便签墙拿下来', () => togglePanel(row.id, false)));
    cell.append(stage, foot);

    // 文字格点一下就能改内容（图片没文字可改，点它不管）。
    // 刚拖动过就不算点击，否则拖完会弹编辑框。
    if (!imageSlot) {
      cell.addEventListener('click', event => {
        if (event.target instanceof Element && event.target.closest('.clip-slot-act')) return;
        if (Date.now() - state.slotClickGuardAt < 320) return;
        openTextEditor(row.id);
      });
    }

    // 拖动自己算：原生 draggable 只给一张半透明快照，格子硬跳，没有跟手感。
    cell.addEventListener('pointerdown', event => {
      if (event.button !== 0) return;
      if (event.target instanceof Element && event.target.closest('.clip-slot-act')) return;
      beginSlotDrag(event, row, cell);
    });
    return cell;
  }

  async function importPanelImage(files, order) {
    if (panelImageBusy || !order || !files.length) return;
    if (files.length !== 1) { setResult('每格放一张图片，请一次选或拖一张。', 'warn'); return; }
    const file = files[0];
    const maxBytes = 32 * 1024 * 1024;
    if (!/\.(png|jpe?g|webp|bmp)$/i.test(file.name)) {
      setResult('请选择 PNG、JPG、WebP 或 BMP 图片。', 'warn'); return;
    }
    if (!file.size || file.size > maxBytes) { setResult('图片为空或超过 32 MB。', 'warn'); return; }
    panelImageBusy = true;
    beginPendingOp();
    setResult('正在贴图片…');
    try {
      let bitmap;
      try { bitmap = await createImageBitmap(file); } catch { throw new Error('读不出这张图片，请换个文件试试'); }
      let png;
      const canvas = document.createElement('canvas');
      try {
        if (bitmap.width * bitmap.height > 16_000_000) throw new Error('图片尺寸太大，缩小一点再贴');
        canvas.width = bitmap.width;
        canvas.height = bitmap.height;
        canvas.getContext('2d').drawImage(bitmap, 0, 0);
        png = await new Promise(resolve => canvas.toBlob(resolve, 'image/png'));
      } finally { bitmap.close(); canvas.width = canvas.height = 0; }
      if (!png || png.size > maxBytes) throw new Error('转成便签图片后超过 32 MB，缩小一点再贴');
      const result = await host.panelImage(order, new Uint8Array(await png.arrayBuffer()));
      await refresh();
      if (!result?.exported?.file || result.exported.skipped?.includes(result.row.id)) {
        setResult('已贴进便签墙，但暂未同步。', 'warn');
      }
      else setResult(`图片已贴进第 ${order} 格。`, 'ok');
    } catch (error) { setResult(error?.message || '没能贴上这张图片。', 'warn'); }
    finally { panelImageBusy = false; endPendingOp(); }
  }

  panelImageInput.addEventListener('change', () => {
    const files = Array.from(panelImageInput.files);
    panelImageInput.value = '';
    if (state.tab === 'panel') void importPanelImage(files, panelImageOrder);
  });

  function markImageDrop(cell) {
    if (imageDropCell === cell) return;
    imageDropCell?.classList.remove('image-drop-target');
    imageDropCell = cell;
    imageDropCell?.classList.add('image-drop-target');
  }
  const isFileDrag = event => Array.from(event.dataTransfer?.types || []).includes('Files');
  document.addEventListener('dragover', event => {
    if (state.tab !== 'panel' || !isFileDrag(event)) return;
    event.preventDefault(); // Never let a file drop navigate away from the wall.
    const cell = !panelImageBusy && event.target.closest?.('[data-empty-order]');
    event.dataTransfer.dropEffect = cell ? 'copy' : 'none';
    markImageDrop(cell || undefined);
  });
  document.addEventListener('dragleave', event => { if (!event.relatedTarget) markImageDrop(undefined); });
  document.addEventListener('drop', event => {
    if (state.tab !== 'panel' || !isFileDrag(event)) return;
    event.preventDefault();
    markImageDrop(undefined);
    const cell = event.target.closest?.('[data-empty-order]');
    if (cell) void importPanelImage(Array.from(event.dataTransfer.files), Number(cell.dataset.emptyOrder));
    else setResult('请把图片拖进空格；有内容的格子不会被覆盖。', 'warn');
  });

  async function loadSlotThumb(id, stage) {
    // 已经拿过这张就直接用，重建时不会重拉。
    const cached = state.objectUrls.get(id);
    if (cached) { paintSlotImage(stage, cached); return; }
    try {
      const bytes = await host.thumb(id);
      if (!bytes || !bytes.length) { stage.textContent = '图片'; return; }
      revokeFor(id);
      const url = URL.createObjectURL(new Blob([bytes], { type: blobType(bytes) }));
      state.objectUrls.set(id, url);
      paintSlotImage(stage, url);
    } catch { stage.textContent = '图片'; }
  }

  function paintSlotImage(stage, url) {
    const image = document.createElement('img');
    image.src = url;
    image.alt = '';
    image.draggable = false;
    stage.textContent = '';
    stage.append(image);
  }

  // —— 拖动换位置：跟手 + 自由排布 ——
  // 不用原生 draggable：它只给一张半透明快照，格子硬跳，没有手感。
  // 语义是“拖到哪格就占哪格”：可以拖到空格上，原位置就空着，不自动挤紧。
  function beginSlotDrag(event, row, cell) {
    // 上一次如果因为丢事件没收拾干净（格子粘在屏上、拖不动），这次先自愈再开始。
    if (state.slotDrag) resetSlotDrag();
    if (state.busy) return;
    // 捕获指针：拖到窗口外再松手也能收到 pointerup，不会抱着一格不动。
    try { cell.setPointerCapture(event.pointerId); } catch { /* 捕不到也能拖，只是出窗容易断。 */ }
    const startX = event.clientX;
    const startY = event.clientY;
    const rect = cell.getBoundingClientRect();
    let started = false;
    const onMove = moveEvent => {
      // 手指/鼠标已经松开却没收到 pointerup（拖到窗口外常见）：当这里结束，不拖着不放。
      if (started && moveEvent.buttons === 0) { onEnd(); return; }
      if (!started) {
        // 动过 5px 才算拖：不然手指（或鼠标）一歪就变成拖拽，单击改字就点不到了。
        if (Math.abs(moveEvent.clientX - startX) + Math.abs(moveEvent.clientY - startY) < 5) return;
        started = true;
        startSlotDrag(row, cell, rect, startX, startY);
      }
      moveSlotDrag(moveEvent.clientX, moveEvent.clientY);
    };
    const onEnd = () => {
      window.removeEventListener('pointermove', onMove);
      window.removeEventListener('pointerup', onEnd);
      window.removeEventListener('pointercancel', onEnd);
      try { cell.releasePointerCapture(event.pointerId); } catch { /* 已经释放了。 */ }
      if (started) endSlotDrag();
    };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onEnd);
    window.addEventListener('pointercancel', onEnd);
  }

  function startSlotDrag(row, cell, rect, x, y) {
    // 占位块就钉在起始格不动（像把纸拿走留下的空位），拖动中其他纸不跟着抽。
    // 松手才结算一次：目标格的内容跟它互换，避免一路经过的格子被逐个推走。
    const anchor = document.createElement('div');
    anchor.className = 'clip-slot-placeholder';
    anchor.style.width = `${rect.width}px`;
    anchor.style.height = `${rect.height}px`;
    cell.after(anchor);
    cell.classList.add('dragging');
    cell.style.width = `${rect.width}px`;
    cell.style.height = `${rect.height}px`;
    document.body.classList.add('slot-dragging');
    state.slotDrag = {
      id: row.id,
      cell,
      anchor,
      placeholder: anchor,
      grabX: x - rect.left,
      grabY: y - rect.top,
      width: rect.width,
      height: rect.height,
      origin: rect,
      target: null
    };
    moveSlotDrag(x, y);
  }

  function moveSlotDrag(x, y) {
    const drag = state.slotDrag;
    if (!drag) return;
    drag.cell.style.left = `${x - drag.grabX}px`;
    drag.cell.style.top = `${y - drag.grabY}px`;
    // 落点看指针压在哪个格子上（空格也算）：高亮它，松手才真换。
    const target = slotAtPoint(x, y);
    if (target === drag.target) return;
    if (drag.target) drag.target.classList.remove('drop-target');
    drag.target = target || null;
    if (drag.target) drag.target.classList.add('drop-target');
  }

  // 指针下那一格（拖动自己不算：它 fixed 盖在指针上；占位块也不是格子）。
  function slotAtPoint(x, y) {
    const drag = state.slotDrag;
    for (const node of panelGrid.children) {
      if (!node.classList.contains('clip-slot')) continue;
      if (drag && node === drag.cell) continue;
      const box = node.getBoundingClientRect();
      if (x >= box.left && x <= box.right && y >= box.top && y <= box.bottom) return node;
    }
    return null;
  }

  // 把 target 和起始格互换，两边都从原位滑到新位（FLIP），而不是一下子瞬移。
  function flipFrom(node, before) {
    if (!before) return;
    const after = node.getBoundingClientRect();
    const dx = before.left - after.left;
    const dy = before.top - after.top;
    if (!dx && !dy) return;
    node.style.transition = 'none';
    node.style.transform = `translate(${dx}px, ${dy}px)`;
    requestAnimationFrame(() => {
      node.style.transition = 'transform 260ms cubic-bezier(.22, .61, .36, 1)';
      node.style.transform = '';
    });
  }

  // FLIP：先量旧位置，改完 DOM 后用反向位移补偿，再让浏览器补间过去。
  function flipSlots(nodes, mutate) {
    const before = new Map();
    for (const node of nodes) before.set(node, node.getBoundingClientRect());
    mutate();
    for (const node of nodes) {
      const start = before.get(node);
      if (!start) continue;
      const end = node.getBoundingClientRect();
      const dx = start.left - end.left;
      const dy = start.top - end.top;
      if (!dx && !dy) continue;
      node.style.transition = 'none';
      node.style.transform = `translate(${dx}px, ${dy}px)`;
      requestAnimationFrame(() => {
        node.style.transition = 'transform 260ms cubic-bezier(.22, .61, .36, 1)';
        node.style.transform = '';
      });
    }
  }

  async function endSlotDrag() {
    const drag = state.slotDrag;
    if (!drag) return;
    state.slotDrag = null;
    // 松手后这次点击不算“点格子”：否则拖完会弹编辑框。
    state.slotClickGuardAt = Date.now();
    const cell = drag.cell;
    const anchor = drag.anchor;
    const target = drag.target;
    if (target) target.classList.remove('drop-target');
    // 先把两个格子的旧位置量下来，再动 DOM；两边的动画都靠这两个值补。
    const cellBefore = cell.getBoundingClientRect();
    const targetBefore = target ? target.getBoundingClientRect() : null;
    cell.classList.remove('dragging');
    cell.style.cssText = '';
    document.body.classList.remove('slot-dragging');

    // 指针没落在任何格子上（拖到面板外）= 取消，格子滑回原位。
    if (!target) {
      anchor.replaceWith(cell);
      flipFrom(cell, cellBefore);
      return;
    }

    // 占格：拖的那条去目标格，目标格的内容补到空出来的位置。
    // 目标格是空格子就不必给它做动画：里面什么都没有，滑过去只是多一下晃眼。
    const targetIsBlank = target.classList.contains('is-blank');
    target.replaceWith(cell);
    anchor.replaceWith(target);
    flipFrom(cell, cellBefore);
    if (!targetIsBlank) flipFrom(target, targetBefore);

    // 按格子位置读布局：DOM 里的顺序就是 1..9 格，空槽不参与提交。
    const slots = [];
    let index = 0;
    for (const node of panelGrid.children) {
      if (!node.classList.contains('clip-slot')) continue;
      index += 1;
      const id = Number(node.dataset.id);
      if (id) slots.push({ id, order: index });
    }
    const before = state.panelRows.map(row => `${row.id}@${row.panelOrder}`).join(',');
    const after = slots.map(slot => `${slot.id}@${slot.order}`).join(',');
    if (before === after) return;
    await commitLayout(slots);
  }

  async function commitLayout(slots) {
    state.busy = true;
    syncChrome();
    try {
      const result = await host.panelLayout(slots);
      state.panelRows = Array.isArray(result?.rows) ? result.rows : [];
      setResult('便签墙顺序已更新。', 'ok');
      // 等两边的滑行动画跑完再重建（重建只为了把格子上的序号对齐到新位置）。
      setTimeout(() => { if (!state.slotDrag) renderPanel(); }, 320);
    } catch (error) {
      setResult(`顺序没改成功：${error?.message || error}`, 'warn');
      await refresh();
    } finally {
      state.busy = false;
      syncChrome();
    }
  }

  // 拖动异常中断（丢 pointerup、窗口失焦）时的自愈：格子回网格、临时样式全清。
  function resetSlotDrag() {
    const drag = state.slotDrag;
    state.slotDrag = null;
    document.body.classList.remove('slot-dragging');
    if (drag) {
      if (drag.placeholder.parentElement) drag.placeholder.replaceWith(drag.cell);
      drag.cell.classList.remove('dragging');
      drag.cell.style.cssText = '';
    }
    for (const node of panelGrid.querySelectorAll('.clip-slot-placeholder')) node.remove();
    for (const node of panelGrid.querySelectorAll('.clip-slot.dragging')) {
      node.classList.remove('dragging');
      node.style.cssText = '';
    }
    for (const node of panelGrid.children) {
      node.style.transition = '';
      node.style.transform = '';
    }
  }

  // 进/出面板。满了或这条放不上去（比如一堆文件）时，把存储层的原因原样告诉用户。
  async function togglePanel(id, value) {
    state.busy = true;
    syncChrome();
    try {
      await host.panelSet(id, value);
      await refresh();
      setResult(value ? '已贴进便签墙。' : '已从便签墙拿下来。', 'ok');
    } catch (error) {
      const message = error?.message || '便签墙没改成功';
      setResult(message, 'warn');
      showToast(message, 'warn');
    } finally {
      state.busy = false;
      syncChrome();
    }
  }

  async function openGroup(groupId) {
    beginPendingOp();
    try { await host.openGroup(groupId); setResult('已打开这个批注组。', 'ok'); }
    catch (error) { setResult(`没能打开批注组：${error?.message || error}`, 'warn'); }
    finally { endPendingOp(); }
  }

  async function annotatePicked() {
    const images = state.rows.filter(row => state.picked.has(row.id) && row.kind === 'image');
    const others = state.picked.size - images.length;
    if (others > 0) setResult(`其中 ${others} 条不是静态图片，没有带进批注组。`, 'warn');
    if (images.length < 2) return;
    if (images.length > 16) { setResult('一组最多 16 张图，先少勾几张。', 'warn'); return; }
    state.busy = true;
    syncChrome();
    try {
      await host.openWorkspace(images.map(row => row.id));
      setResult(`已在新工作台里打开 ${images.length} 张图。`, 'ok');
    } catch (error) { setResult(`没能打开工作台：${error?.message || error}`, 'warn'); }
    finally { state.busy = false; syncChrome(); }
  }

  function select(id) {
    state.selectedId = id;
    // 换了一条就丢掉上一条的详情，弹批注/标签时不会预填成别的行。
    state.detail = undefined;
    for (const node of list.querySelectorAll('.clip-row')) {
      node.setAttribute('aria-selected', node.dataset.id === String(id) ? 'true' : 'false');
    }
    syncChrome();
    host.get(id).then(row => {
      if (state.selectedId !== id) return;
      state.detail = row;
      if (row?.missingFiles?.length) {
        setResult(row.usingBackup
          ? '原文件不在原位置了，这条用的是复制时存下的副本，照样能看能复制。'
          : `这条文件里有 ${row.missingFiles.length} 个已经不在原位置了；复制只会给出旧路径。`,
        row.usingBackup ? '' : 'warn');
      }
    }).catch(() => {});
  }

  function moveSelection(step) {
    if (!state.rows.length) return;
    const index = state.rows.findIndex(row => row.id === state.selectedId);
    const nextIndex = Math.max(0, Math.min(state.rows.length - 1,
      index < 0 ? (step > 0 ? 0 : state.rows.length - 1) : index + step));
    select(state.rows[nextIndex].id);
    const node = list.querySelector(`.clip-row[data-id="${state.rows[nextIndex].id}"]`);
    node?.scrollIntoView({ block: 'nearest' });
  }

  async function copyById(id) {
    state.busy = true; syncChrome();
    try {
      const result = await host.copy(id);
      setResult(result?.copied ? '已复制到系统剪贴板。' : '复制没有完成。', result?.copied ? 'ok' : 'warn');
    } catch (error) { setResult(`复制失败：${error?.message || error}`, 'warn'); }
    finally { state.busy = false; syncChrome(); }
  }

  async function pasteById(id) {
    state.busy = true; syncChrome();
    // 粘贴时窗口会先收起来，成功与否当场看不到，所以成功不吐提示，只在没粘进去时提醒。
    try {
      const result = await host.paste(id);
      if (result?.pasted) return;
      const message = result?.message || '内容已复制；目标窗口没接住，自己按 Ctrl+V 就行。';
      setResult(message, 'warn');
      showToast(message, 'warn');
    } catch (error) {
      const message = `粘贴没有完成：${error?.message || error}`;
      setResult(message, 'warn');
      showToast(message, 'warn');
    } finally {
      state.busy = false;
      syncChrome();
    }
  }

  function copySelected() { if (state.selectedId) copyById(state.selectedId); }
  function pasteSelected() {
    if (!state.selectedId || state.busy) return;
    // 回车对锁着的条目也是先解锁，不直接粘。
    const row = state.rows.find(item => item.id === state.selectedId);
    if (isRowLocked(row)) { unlockRow(state.selectedId); return; }
    pasteById(state.selectedId);
  }

  // —— 一摞预览：先看里面具体有什么，点「复制这一摞」才装回当前一摞 ——
  function closeStashPreview() {
    if (stashModal.hidden) return false;
    stashModal.hidden = true;
    state.stashDetail = null;
    for (const url of state.stashUrls) { try { URL.revokeObjectURL(url); } catch { /* 已释放。 */ } }
    state.stashUrls = [];
    stashList.textContent = '';
    return true;
  }

  async function loadStashPreviewImage(holder, historyId) {
    try {
      const bytes = await host.image(historyId);
      if (!bytes || !bytes.length) { holder.textContent = '图片读不出来'; return; }
      const url = URL.createObjectURL(new Blob([bytes], { type: blobType(bytes) }));
      state.stashUrls.push(url);
      holder.textContent = '';
      const image = document.createElement('img');
      image.src = url;
      image.alt = '';
      holder.append(image);
    } catch { holder.textContent = '图片读不出来'; }
  }

  function openStashPreview(group) {
    if (!group) return;
    closeStashPreview();
    state.stashDetail = group;
    el('stashTitle').textContent = `一摞 · ${group.count} 项`;
    el('stashInfo').textContent = group.missing
      ? `有 ${group.missing} 项已经不在历史里了，复制时会跳过。点「复制这一摞」后，随时按 Ctrl+V 弹出面板来贴；面板开着时再按一下 Ctrl+V，只贴最新那一张。`
      : '点「复制这一摞」把它装回当前一摞，之后随时按 Ctrl+V 弹出面板来贴；面板开着时再按一下 Ctrl+V，只贴最新那一张。';
    stashList.textContent = '';
    for (const member of group.members || []) {
      const item = document.createElement('div');
      item.className = 'clip-stash-item' + (member.deleted ? ' is-deleted' : '');
      if (member.deleted) {
        item.textContent = '这一项已经不在历史里了';
      } else {
        const head = document.createElement('div');
        head.className = 'clip-stash-item-head';
        const kind = document.createElement('span');
        kind.className = 'clip-stash-item-kind';
        kind.textContent = member.kind === 'image' ? '图片' : member.kind === 'files' ? '文件' : '文字';
        head.append(kind);
        if (member.kind === 'image' && member.historyId) {
          const edit = document.createElement('button');
          edit.type = 'button';
          edit.className = 'clip-stash-edit';
          edit.textContent = '编辑图片';
          edit.dataset.tip = '在编辑页里批注、裁切、遮盖';
          edit.addEventListener('click', event => { event.stopPropagation(); editStashImage(member); });
          head.append(edit);
          const holder = document.createElement('div');
          holder.className = 'clip-stash-item-image';
          holder.textContent = '图片';
          holder.dataset.tip = '点一下看大图';
          holder.addEventListener('click', () => openStashMemberLightbox(member, group));
          item.append(head, holder);
          loadStashPreviewImage(holder, member.historyId);
        } else if (member.kind === 'files') {
          const body = document.createElement('p');
          body.className = 'clip-stash-item-text';
          body.textContent = (member.files || []).join('\n') || member.preview || '文件';
          item.append(head, body);
        } else {
          item.classList.add('is-editable');
          item.dataset.tip = '点一下编辑这段文字';
          item.addEventListener('click', event => {
            if (event.target instanceof Element && event.target.closest('.clip-stash-edit')) return;
            editStashText(member);
          });
          const edit = document.createElement('button');
          edit.type = 'button';
          edit.className = 'clip-stash-edit';
          edit.textContent = '编辑文字';
          edit.dataset.tip = '改这段文字';
          edit.addEventListener('click', event => { event.stopPropagation(); editStashText(member); });
          head.append(edit);
          const body = document.createElement('p');
          body.className = 'clip-stash-item-text';
          body.textContent = member.text || member.preview || '';
          item.append(head, body);
        }
      }
      stashList.append(item);
    }
    stashModal.hidden = false;
    el('stashClose').focus?.();
  }

  // 预览里点图片看大图（灯箱里也有编辑按钮）。
  function openStashMemberLightbox(member, group) {
    if (!member || member.deleted || !member.historyId) return;
    openLightbox(member.historyId, {
      id: member.historyId, kind: member.kind, width: member.width, height: member.height,
      thumbHash: member.thumbHash, files: member.files || [],
      createdAt: group?.createdAt, lastUsedAt: group?.updatedAt
    });
  }

  // 预览里点文字：先关预览，再用现有的「修改内容」弹窗改这条历史。
  function editStashText(member) {
    if (!member || member.deleted || !member.historyId) return;
    closeStashPreview();
    openTextEditor(member.historyId, {
      id: member.historyId, kind: member.kind, text: member.text || member.preview || '', preview: member.preview || ''
    });
  }

  // 预览里点「编辑图片」：关预览，开图片编辑窗（与历史列表灯箱里的编辑一致）。
  async function editStashImage(member) {
    if (!member || member.deleted || !member.historyId) return;
    if (typeof host.openEditor !== 'function') { setResult('当前版本不支持编辑图片。', 'warn'); return; }
    closeStashPreview();
    try { await host.openEditor(member.historyId); }
    catch (error) { setResult(`没打开编辑页：${error?.message || error}`, 'warn'); }
  }

  // 复制这一摞：激活成当前一摞（窗口会收起、焦点回到原窗口），之后随时 Ctrl+V 弹面板。
  async function activateStashById(id) {
    if (state.busy) return;
    if (typeof host.activateStash !== 'function') { setResult('当前版本不支持激活这一摞。', 'warn'); return; }
    state.busy = true;
    syncChrome();
    try {
      const result = await host.activateStash(id);
      if (result && result.ok === false) throw new Error(result.message || '没能激活这一摞');
      closeStashPreview();
    } catch (error) {
      const message = `激活没有完成：${error?.message || error}`;
      setResult(message, 'warn');
      showToast(message, 'warn');
    } finally {
      state.busy = false;
      syncChrome();
    }
  }

  async function removeStashById(id) {
    beginPendingOp();
    try {
      const ok = await askConfirm({
        title: '删除这一摞记录？',
        message: '只删这条摞记录，里面的单条历史还在。',
        detail: '以后不能再整摞粘贴，单条照常能复制。'
      });
      if (!ok) return;
      try {
        await host.removeStash(id);
        closeStashPreview();
        await refresh();
        setResult('已删除这一摞记录。', 'ok');
      } catch (error) { setResult(`删除失败：${error?.message || error}`, 'warn'); }
    } finally { endPendingOp(); }
  }

  // 多条合并复制：文本拼成一段，多张图只能作为文件，粘进聊天窗就是多个文件。
  // paste=true 时复制完直接粘到呼出历史窗前的那个窗口（上个窗口）。
  async function copyPicked(paste = false) {
    const ids = state.rows.filter(row => state.picked.has(row.id)).map(row => row.id);
    if (!ids.length || state.busy) return;
    state.busy = true;
    syncChrome();
    setResult(`正在${paste ? '复制并粘贴' : '复制'} ${ids.length} 条…`);
    try {
      const result = await host.copyMany(ids, { paste });
      if (result?.pasted) return;
      const note = result?.imagesAsFiles ? `，其中 ${result.images} 张图已存成文件` : '';
      const where = result?.folder ? `（在 ${result.folder}）` : '';
      const fallback = paste
        ? `已复制 ${ids.length} 条${note}，但没粘贴到上个窗口，请按 Ctrl+V。`
        : `已复制 ${ids.length} 条${note}，按 Ctrl+V 粘贴。`;
      const message = result?.message || fallback;
      setResult(result?.message ? message : `${message}${where}`, result?.message || paste ? 'warn' : 'ok');
    } catch (error) {
      setResult(`复制失败：${error?.message || error}`, 'warn');
    } finally {
      state.busy = false;
      syncChrome();
    }
  }

  // 行内与底栏共用：改锁后恒重拉列表，保持滚动位置和当前选中。
  async function toggleLock(row) {
    if (!row) return;
    const next = !row.locked;
    try {
      await host.locked(row.id, next);
      await refresh({ keepScroll: true });
      setResult(next ? '已加锁：平时只显示马赛克，点一下才看。' : '已取消锁。', 'ok');
    } catch (error) { setResult(`锁没改成功：${error?.message || error}`, 'warn'); }
  }

  async function toggleFavorite(id, value) {
    beginPendingOp();
    try { await host.favorite(id, value); await refresh(); }
    catch (error) { setResult(`收藏没改成功：${error?.message || error}`, 'warn'); }
    finally { endPendingOp(); }
  }

  // —— 收藏分组：标签栏、弹窗、选分组菜单 ——
  async function loadFavoriteGroups() {
    if (typeof host.favoriteGroups !== 'function') return null;
    try {
      const data = await host.favoriteGroups();
      state.favGroups = Array.isArray(data?.groups) ? data.groups : [];
      state.favTotal = Number(data?.total) || 0;
      state.favDefault = Number(data?.default) || 0;
      if (state.favGroup > 0 && !state.favGroups.some(group => Number(group.id) === state.favGroup)) state.favGroup = -1;
      return data;
    } catch { return null; }
  }

  function renderFavGroups() {
    if (!favGroupsBar) return;
    favGroupsBar.textContent = '';
    const addChip = (value, name, count) => {
      const chip = document.createElement('button');
      chip.type = 'button';
      chip.className = 'clip-fav-chip';
      chip.dataset.favGroup = String(value);
      chip.setAttribute('aria-pressed', state.favGroup === value ? 'true' : 'false');
      const label = document.createElement('span');
      label.className = 'clip-fav-name';
      label.textContent = name;
      const num = document.createElement('span');
      num.className = 'clip-fav-count';
      num.textContent = String(count ?? 0);
      chip.append(label, num);
      favGroupsBar.append(chip);
    };
    // 不再放「全部」：默认就是兜底，没挂自定义分组的收藏都在这儿。
    addChip(-1, '默认', state.favDefault);
    for (const group of state.favGroups) addChip(Number(group.id), group.name, group.count);
    const add = document.createElement('button');
    add.type = 'button';
    add.className = 'clip-fav-chip clip-fav-add';
    add.dataset.favAct = 'new';
    add.setAttribute('aria-label', '新建收藏分组');
    add.dataset.tip = '新建收藏分组';
    add.textContent = '＋ 新分组';
    favGroupsBar.append(add);
    if (state.favGroup > 0) {
      const active = state.favGroups.find(group => Number(group.id) === state.favGroup);
      if (active) {
        const manage = document.createElement('span');
        manage.className = 'clip-fav-manage';
        const rename = document.createElement('button');
        rename.type = 'button';
        rename.dataset.favAct = 'rename';
        rename.textContent = '改名';
        rename.dataset.tip = '给当前分组改个名字';
        const remove = document.createElement('button');
        remove.type = 'button';
        remove.dataset.favAct = 'delete';
        remove.className = 'is-danger';
        remove.textContent = '删除';
        remove.dataset.tip = '删掉这个分组；里面的收藏还在，会回到默认分组';
        manage.append(rename, remove);
        favGroupsBar.append(manage);
      }
    }
  }

  // 新建 / 改名弹窗：同一个输入框，按 favGroupEditing.mode 分。
  let favGroupEditing = null;
  function openFavGroupModal(editing) {
    favGroupEditing = editing;
    const rename = editing.mode === 'rename';
    favGroupTitle.textContent = rename ? '改收藏分组名' : '新建收藏分组';
    favGroupSave.textContent = rename ? '保存' : '新建';
    const current = rename ? state.favGroups.find(group => Number(group.id) === editing.id) : null;
    favGroupInput.value = current ? String(current.name || '') : '';
    favGroupHint.textContent = '';
    favGroupModal.hidden = false;
    favGroupInput.focus?.();
  }
  function closeFavGroupModal() {
    favGroupEditing = null;
    favGroupModal.hidden = true;
    favGroupInput.value = '';
    favGroupHint.textContent = '';
    favGroupSave.disabled = false;
  }
  async function saveFavGroupModal() {
    if (!favGroupEditing || state.busy || favGroupSave.disabled) return;
    const editing = favGroupEditing;
    const name = String(favGroupInput.value ?? '').trim();
    if (!name) { favGroupHint.textContent = '分组名不能为空。'; favGroupInput.focus?.(); return; }
    favGroupSave.disabled = true;
    beginPendingOp();
    try {
      if (editing.mode === 'rename') {
        await host.renameFavoriteGroup(editing.id, name);
        closeFavGroupModal();
        setResult(`分组改名为「${name}」。`, 'ok');
        await refresh({ keepScroll: true });
      } else {
        const created = await host.createFavoriteGroup(name);
        const createdId = Number(created?.id) || 0;
        closeFavGroupModal();
        setResult(`已新建「${created?.name || name}」分组。`, 'ok');
        if (editing.assignIds?.length && createdId) {
          for (const id of editing.assignIds) {
            const row = state.rows.find(entry => entry.id === id);
            const current = Array.isArray(row?.favGroups) ? row.favGroups.map(group => Number(group.id)) : [];
            if (current.includes(createdId)) continue;
            await host.setFavoriteGroups(id, [...current, createdId]);
          }
        } else if (createdId && state.tab === 'favorite') {
          state.favGroup = createdId;
          state.page = 1;
          clearSelection();
        }
        await refresh({ keepScroll: true });
      }
    } catch (error) {
      favGroupHint.textContent = `${error?.message || error}`;
    } finally {
      favGroupSave.disabled = false;
      endPendingOp();
    }
  }
  async function deleteFavGroup(group) {
    if (!group || state.busy) return;
    const ok = await askConfirm({
      title: `删除收藏分组「${group.name}」？`,
      message: `里面 ${group.count || 0} 条收藏还在，只是不再挂这个分组；没挂别的组的会回到默认分组。`,
      detail: '图和剪贴板历史都不会删。',
      okText: '删除分组'
    });
    if (!ok) return;
    beginPendingOp();
    try {
      await host.deleteFavoriteGroup(group.id);
      if (state.favGroup === Number(group.id)) state.favGroup = -1;
      setResult(`已删除分组「${group.name}」，里面的收藏还在。`, 'ok');
      await refresh({ keepScroll: true });
    } catch (error) { setResult(`删分组没成：${error?.message || error}`, 'warn'); }
    finally { endPendingOp(); }
  }

  // 选分组弹出菜单：单条底栏「分组」与批量「分组」共用；勾上就加入，取消勾就移出。
  let favPickFor = null;
  function pickGroupChecked(groupId) {
    if (!favPickFor || !favPickFor.ids.length) return false;
    return favPickFor.ids.every(id => {
      const row = state.rows.find(entry => entry.id === id);
      return Array.isArray(row?.favGroups) && row.favGroups.some(group => Number(group.id) === groupId);
    });
  }
  function closeFavPickMenu() {
    if (favPickMenu.hidden) return;
    favPickFor = null;
    favPickMenu.hidden = true;
    favPickMenu.textContent = '';
    favPickButton.setAttribute('aria-expanded', 'false');
    pickGroupButton.setAttribute('aria-expanded', 'false');
  }
  function renderFavPickMenu() {
    favPickMenu.textContent = '';
    const title = document.createElement('p');
    title.className = 'clip-favpick-title';
    title.textContent = favPickFor && favPickFor.ids.length > 1 ? `给勾选的 ${favPickFor.ids.length} 条选分组` : '收藏分组（可多选）';
    favPickMenu.append(title);
    if (!state.favGroups.length) {
      const empty = document.createElement('p');
      empty.className = 'clip-favpick-empty';
      empty.textContent = '还没有自定义分组';
      favPickMenu.append(empty);
    }
    for (const group of state.favGroups) {
      const item = document.createElement('button');
      item.type = 'button';
      item.setAttribute('role', 'menuitemcheckbox');
      item.setAttribute('aria-checked', pickGroupChecked(Number(group.id)) ? 'true' : 'false');
      item.dataset.pickGroup = String(group.id);
      const mark = document.createElement('span');
      mark.className = 'clip-favpick-check';
      mark.setAttribute('aria-hidden', 'true');
      const name = document.createElement('span');
      name.textContent = group.name;
      item.append(mark, name);
      favPickMenu.append(item);
    }
    const add = document.createElement('button');
    add.type = 'button';
    add.className = 'clip-favpick-add';
    add.dataset.pickAdd = 'new';
    add.textContent = '＋ 新建分组…';
    favPickMenu.append(add);
  }
  function positionFavPickMenu(anchor) {
    if (!favPickMenu || typeof anchor?.getBoundingClientRect !== 'function') return;
    const rect = anchor.getBoundingClientRect();
    const width = favPickMenu.offsetWidth || 180;
    const height = favPickMenu.offsetHeight || 200;
    const viewportW = window.innerWidth || 800;
    const viewportH = window.innerHeight || 600;
    const right = Number.isFinite(rect.right) ? rect.right : rect.left + width;
    const left = Math.max(8, Math.min(viewportW - width - 8, right - width));
    const above = rect.top - height - 8;
    const below = rect.bottom + 8;
    const top = above >= 8 ? above : Math.max(8, Math.min(viewportH - height - 8, below));
    favPickMenu.style.left = `${left}px`;
    favPickMenu.style.top = `${top}px`;
  }
  async function openFavPickMenu(anchor, ids, trigger) {
    const list = ids.filter(id => Number.isFinite(id));
    if (!list.length || state.busy) return;
    await loadFavoriteGroups();
    favPickFor = { ids: list, anchor, trigger };
    renderFavPickMenu();
    favPickMenu.hidden = false;
    positionFavPickMenu(anchor);
    if (trigger) trigger.setAttribute('aria-expanded', 'true');
  }
  async function applyFavPick(groupId) {
    if (!favPickFor || state.busy) return;
    const ids = [...favPickFor.ids];
    state.busy = true;
    syncChrome();
    try {
      for (const id of ids) {
        const row = state.rows.find(entry => entry.id === id);
        if (!row) continue;
        const current = Array.isArray(row.favGroups) ? row.favGroups.map(group => Number(group.id)) : [];
        const has = current.includes(groupId);
        const next = has ? current.filter(entry => entry !== groupId) : [...current, groupId];
        await host.setFavoriteGroups(id, next);
      }
      const group = state.favGroups.find(entry => Number(entry.id) === groupId);
      setResult(`已更新 ${ids.length} 条的分组${group ? `（${group.name}）` : ''}。`, 'ok');
      await refresh({ keepScroll: true });
      if (favPickFor) {
        const stillVisible = favPickFor.ids.every(id => state.rows.some(row => row.id === id));
        if (stillVisible) { renderFavPickMenu(); positionFavPickMenu(favPickFor.anchor); }
        else closeFavPickMenu();
      }
    } catch (error) {
      setResult(`分组没改成功：${error?.message || error}`, 'warn');
    } finally {
      state.busy = false;
      syncChrome();
    }
  }
  favGroupsBar.addEventListener('click', event => {
    if (!(event.target instanceof Element)) return;
    const actButton = event.target.closest('[data-fav-act]');
    if (actButton) {
      const act = actButton.dataset.favAct;
      if (act === 'new') { openFavGroupModal({ mode: 'new' }); return; }
      const active = state.favGroups.find(group => Number(group.id) === state.favGroup);
      if (!active) return;
      if (act === 'rename') { openFavGroupModal({ mode: 'rename', id: Number(active.id) }); return; }
      if (act === 'delete') deleteFavGroup(active);
      return;
    }
    const chip = event.target.closest('button[data-fav-group]');
    if (!chip) return;
    const next = Number(chip.dataset.favGroup);
    if (!Number.isFinite(next) || next === state.favGroup) return;
    state.favGroup = next;
    state.page = 1;
    clearSelection();
    closeFavPickMenu();
    syncChrome();
    refresh();
  });
  favPickButton.addEventListener('click', () => {
    if (state.selectedId == null) return;
    if (!favPickMenu.hidden) { closeFavPickMenu(); return; }
    openFavPickMenu(favPickButton, [state.selectedId], favPickButton);
  });
  pickGroupButton.addEventListener('click', () => {
    const ids = state.rows.filter(row => state.picked.has(row.id)).map(row => row.id);
    if (!ids.length) return;
    if (!favPickMenu.hidden) { closeFavPickMenu(); return; }
    openFavPickMenu(pickGroupButton, ids, pickGroupButton);
  });
  favPickMenu.addEventListener('click', event => {
    event.stopPropagation();
    if (!(event.target instanceof Element)) return;
    const addButton = event.target.closest('[data-pick-add]');
    if (addButton) {
      const ids = favPickFor ? [...favPickFor.ids] : [];
      closeFavPickMenu();
      openFavGroupModal({ mode: 'new', assignIds: ids });
      return;
    }
    const item = event.target.closest('button[data-pick-group]');
    if (!item) return;
    applyFavPick(Number(item.dataset.pickGroup));
  });
  favGroupSave.addEventListener('click', saveFavGroupModal);
  el('favGroupCancel').addEventListener('click', closeFavGroupModal);
  el('favGroupClose').addEventListener('click', closeFavGroupModal);
  favGroupInput.addEventListener('keydown', event => {
    if (event.key === 'Enter') { event.preventDefault(); saveFavGroupModal(); }
  });
  document.addEventListener('click', event => {
    if (favPickMenu.hidden) return;
    if (event.target instanceof Element && (favPickMenu.contains(event.target) || event.target.closest('#favPick, #pickGroup'))) return;
    closeFavPickMenu();
  });

  async function removeById(id) {
    beginPendingOp();
    try {
      const row = state.rows.find(entry => entry.id === id);
      const locked = Boolean(row?.favorite || row?.pinned);
      const ok = await askConfirm({
        title: '删除这条历史？',
        message: locked ? '这条已经收藏或置顶，删了也一起没。' : '删了就从历史里拿不回来了。',
        detail: '它不会删你磁盘上的原文件。'
      });
      if (!ok) return;
      try {
        await host.remove(id);
        if (state.selectedId === id) clearSelection();
        await refresh();
        setResult('已删除这条历史。', 'ok');
      } catch (error) { setResult(`删除失败：${error?.message || error}`, 'warn'); }
    } finally { endPendingOp(); }
  }

  // —— 确认卡：删历史、清旧记录这类不可撤销的动作 ——
  // 返回 Promise：点确认 resolve(true)，取消、Esc、点遮罩都 resolve(false)。
  function askConfirm({ title, message, detail = '', okText = '删除' }) {
    if (confirmResolve) settleConfirm(false);
    confirmTitle.textContent = title;
    confirmMessage.textContent = message;
    confirmDetail.textContent = detail;
    confirmDetail.hidden = !detail;
    confirmOk.textContent = okText;
    // 叠在别的模态上时去掉自己那层遮罩，不然两层一叠就发灰。
    const stacked = !settingsModal.hidden || !panel.hidden || !textModal.hidden || !lightbox.hidden || !stashModal.hidden;
    confirmModal.classList.toggle('over-modal', stacked);
    // 焦点先落在“取消”：框后面跟着的事不可撤销，不能一回车就删。
    confirmModal.hidden = false;
    el('confirmCancel').focus();
    return new Promise(resolve => { confirmResolve = resolve; });
  }

  function settleConfirm(answer) {
    if (!confirmResolve) return false;
    const resolve = confirmResolve;
    confirmResolve = null;
    confirmModal.hidden = true;
    resolve(answer);
    return true;
  }

  // —— 批注/标签模态 ——
  function openPanel() {
    const row = state.rows.find(item => item.id === state.selectedId);
    if (!row) return;
    el('noteInput').value = state.detail?.note ?? row.note ?? '';
    el('tagInput').value = (state.detail?.tags ?? row.tags ?? []).join(', ');
    el('panelHint').textContent = '';
    panel.hidden = false;
    el('noteInput').focus();
  }
  function closePanel() { panel.hidden = true; }

  // —— 改文字内容 ——
  async function openTextEditor(id, fallbackRow) {
    // 便签墙上的格子取自 panelRows，历史页取自 rows，两处都找一下；一摞预览里传进来的行作兜底。
    const row = state.rows.find(item => item.id === id) || state.panelRows.find(item => item.id === id) || fallbackRow;
    if (!row) return;
    state.writingNew = false;
    state.editingId = id;
    el('textTitle').textContent = '修改内容';
    el('textSave').textContent = '保存修改';
    textHint.textContent = '';
    textInput.value = row.text || row.preview || '';
    textModal.hidden = false;
    textInput.focus();
    // 列表行可能只有预览，完整内容再单独取一次；取不到就先用手里这份。
    try {
      const detail = await host.get(id);
      if (state.editingId === id && detail && typeof detail.text === 'string') textInput.value = detail.text;
    } catch { /* 取不到完整内容也不耽误改。 */ }
  }
  // 便签墙空格子上现写一句：同一个输入框，保存目标换成“新建一条并贴上墙”。
  // 它会存进剪贴板历史（来源记便签墙），不是另开一套便签数据。
  function openWriter() {
    state.editingId = null;
    state.writingNew = true;
    el('textTitle').textContent = '写一句贴上去';
    el('textSave').textContent = '贴上去';
    textInput.value = '';
    textHint.textContent = '一句最多 500 字；会存进剪贴板历史，来源记成便签墙。';
    textModal.hidden = false;
    textInput.focus();
  }
  function closeTextEditor() {
    state.editingId = null;
    state.writingNew = false;
    textModal.hidden = true;
    textInput.value = '';
    textHint.textContent = '';
  }
  async function saveText() {
    const value = textInput.value;
    if (!value.trim()) { textHint.textContent = state.writingNew ? '写一句再贴上去嘛。' : '内容不能改成空的。'; return; }
    const button = el('textSave');
    button.disabled = true;
    beginPendingOp();
    try {
      if (state.writingNew) {
        await host.panelCreate(value);
        closeTextEditor();
        setResult('已经贴到便签墙上了。', 'ok');
      } else {
        const id = state.editingId;
        if (!id) { closeTextEditor(); return; }
        await host.setText(id, value);
        closeTextEditor();
        setResult('内容已改好，下次粘贴就是新的了。', 'ok');
      }
      await refresh();
    } catch (error) {
      textHint.textContent = `没保存成功：${error?.message || error}`;
    } finally { button.disabled = false; endPendingOp(); }
  }
  async function savePanel() {
    if (!state.selectedId) return;
    const tags = el('tagInput').value.split(/[,，]/).map(item => item.trim()).filter(Boolean).slice(0, 20);
    beginPendingOp();
    try {
      await host.note(state.selectedId, el('noteInput').value.slice(0, 4000));
      await host.tags(state.selectedId, tags);
      closePanel();
      setResult('批注和标签已保存。', 'ok');
      await refresh();
    } catch (error) { el('panelHint').textContent = `没保存成功：${error?.message || error}`; }
    finally { endPendingOp(); }
  }

  // —— 设置模态 ——
  function readSeg(id) {
    const seg = el(id);
    const on = seg.querySelector('button[aria-selected="true"]');
    return on ? Number(on.dataset.value) : null;
  }
  function setSeg(id, value) {
    const seg = el(id);
    const buttons = [...seg.querySelectorAll('button')];
    const values = buttons.map(button => Number(button.dataset.value));
    let target = values.includes(Number(value)) ? Number(value) : null;
    // 旧设置可能停在不在档位里的值：就近落到不小于它的一档，没有就取最大档。
    if (target === null) {
      target = values.find(item => item >= Number(value));
      if (target === undefined) target = values[values.length - 1];
    }
    for (const button of buttons) {
      button.setAttribute('aria-selected', Number(button.dataset.value) === target ? 'true' : 'false');
    }
  }
  function bindSeg(id) {
    el(id).addEventListener('click', event => {
      const button = event.target instanceof Element ? event.target.closest('button[data-value]') : null;
      if (!button) return;
      for (const other of el(id).querySelectorAll('button')) {
        other.setAttribute('aria-selected', other === button ? 'true' : 'false');
      }
    });
  }

  async function openSettings() {
    const clipboard = state.clipboard || {};
    setSeg('retention', clipboard.retentionDays || 30);
    setSeg('maxItems', clipboard.maxHistoryItems || 1000);
    setSeg('maxBytes', clipboard.maxStorageBytes || 2147483648);
    el('excluded').value = (clipboard.excludedApps || []).join('\n');
    el('cleanupRun').disabled = true;
    settingsModal.hidden = false;
    updateUsage();
    el('settingsClose').focus?.();
  }
  function closeSettings() { settingsModal.hidden = true; }
  async function updateUsage() {
    beginPendingOp();
    try {
      const stats = await host.stats();
      const size = value => (value >= 1073741824
        ? `${(value / 1073741824).toFixed(1)} GB`
        : `${Math.max(1, Math.round(value / 1048576))} MB`);
      el('usageInfo').textContent = `现在存了 ${stats.history} 条，原件占 ${size(stats.blobs)}，数据库 ${size(stats.dbBytes)}。`;
    } catch { el('usageInfo').textContent = '暂时读不到占用信息。'; }
    finally { endPendingOp(); }
  }
  async function saveSettings() {
    const excludedApps = el('excluded').value.split(/\r?\n/).map(item => item.trim()).filter(Boolean);
    beginPendingOp();
    try {
      // 快捷键只由主设置管理：这里做局部更新，不带 hotkey，不改写已有快捷键。
      await host.updateClipboard({
        retentionDays: readSeg('retention'),
        maxHistoryItems: readSeg('maxItems'),
        maxStorageBytes: readSeg('maxBytes'),
        excludedApps
      });
      closeSettings();
      setResult('设置已保存。', 'ok');
      await refresh();
    } catch (error) {
      el('usageInfo').textContent = `设置没保存成功：${error?.message || error}`;
    } finally { endPendingOp(); }
  }
  async function cleanupPreview() {
    beginPendingOp();
    try {
      const result = await host.cleanupPreview();
      const count = result?.count || 0;
      el('cleanupRun').disabled = count <= 0;
      el('usageInfo').textContent = count
        ? `按现在的范围可以清掉 ${count} 条旧记录。收藏、置顶、被批注组引用的不会动。`
        : '按现在的范围，没有需要清理的记录。';
    } catch (error) { el('usageInfo').textContent = `清理预检出错了：${error?.message || error}`; }
    finally { endPendingOp(); }
  }
  async function cleanupRun() {
    beginPendingOp();
    try {
      const ok = await askConfirm({
        title: '清理旧记录？',
        message: '按现在的范围清掉的旧记录，找不回来了。',
        detail: '收藏、置顶和被批注组引用的不会删。',
        okText: '清理'
      });
      if (!ok) return;
      try {
        const result = await host.cleanup();
        setResult(`已清理 ${result?.removed || 0} 条旧记录。`, 'ok');
        await updateUsage();
        await refresh();
      } catch (error) { el('usageInfo').textContent = `清理失败：${error?.message || error}`; }
    } finally { endPendingOp(); }
  }

  // —— 事件绑定 ——
  el('close').addEventListener('click', () => {
    // 标题栏叉叉始终收起整个面板；预览的返回按钮和 Esc 只退出预览。
    closeLightbox();
    host.hide();
  });
  // 切到某个分类页：页签高亮、回第一页、清选中，再拉那一页的数据。
  function switchTab(name) {
    state.tab = name;
    closeFavPickMenu();
    for (const tab of document.querySelectorAll('.clip-tabs button')) {
      tab.setAttribute('aria-selected', tab.dataset.tab === name ? 'true' : 'false');
    }
    state.page = 1;
    clearSelection();
    refresh();
  }

  for (const tab of document.querySelectorAll('.clip-tabs button')) {
    tab.addEventListener('click', () => switchTab(tab.dataset.tab));
  }
  kinds.addEventListener('click', event => {
    const button = event.target instanceof Element ? event.target.closest('button[data-kind]') : null;
    if (!button) return;
    state.kind = button.dataset.kind || '';
    for (const other of kinds.querySelectorAll('button')) other.setAttribute('aria-selected', other === button ? 'true' : 'false');
    state.page = 1;
    clearSelection();
    refresh();
  });
  // 来源下拉：点开时按最新清单重画，选完全部刷新；点空白、Esc 都收起。
  sourceTrigger.addEventListener('click', event => {
    event.stopPropagation();
    setSourceMenu(sourceMenu.hidden);
  });
  sourceMenu.addEventListener('click', event => {
    const item = event.target instanceof Element ? event.target.closest('.clip-source-item') : null;
    if (!item) return;
    event.stopPropagation();
    setSourceMenu(false);
    const next = item.dataset.source || '';
    if (next === state.source) return;
    state.source = next;
    state.page = 1;
    clearSelection();
    syncChrome();
    refresh();
  });
  document.addEventListener('click', event => {
    if (sourceMenu.hidden) return;
    if (event.target instanceof Element && event.target.closest('#sourceFilter')) return;
    setSourceMenu(false);
  });
  search.addEventListener('input', () => {
    clearTimeout(searchTimer);
    searchTimer = setTimeout(() => {
      searchTimer = null;
      state.query = search.value.trim();
      state.page = 1;
      clearSelection();
      refresh();
    }, 200);
  });
  prev.addEventListener('click', () => { if (state.page > 1) { state.page -= 1; clearSelection(); refresh(); } });
  next.addEventListener('click', () => { if (state.page < state.pages) { state.page += 1; clearSelection(); refresh(); } });
  pinButton.addEventListener('click', async () => {
    const row = state.rows.find(item => item.id === state.selectedId);
    if (!row) return;
    try { await host.pinned(row.id, !row.pinned); await refresh(); setResult(row.pinned ? '已取消置顶。' : '已置顶。', 'ok'); }
    catch (error) { setResult(`置顶没改成功：${error?.message || error}`, 'warn'); }
  });
  noteButton.addEventListener('click', openPanel);
  lockButton.addEventListener('click', () => {
    const row = state.rows.find(item => item.id === state.selectedId);
    if (row) toggleLock(row);
  });
  el('textSave').addEventListener('click', saveText);
  el('textCancel').addEventListener('click', closeTextEditor);
  el('textClose').addEventListener('click', closeTextEditor);
  annotateButton.addEventListener('click', annotatePicked);
  copyManyButton.addEventListener('click', () => copyPicked(false));
  sendManyButton.addEventListener('click', () => copyPicked(true));
  clearPickButton.addEventListener('click', clearPicked);
  el('enable').addEventListener('click', async () => {
    try { await host.setEnabled(true); setResult('记录已开启；从现在开始的复制会存进本机历史。', 'ok'); await refresh(); }
    catch (error) { setResult(`开启失败：${error?.message || error}`, 'warn'); }
  });
  el('stay-off').addEventListener('click', () => { gate.hidden = true; });
  el('panelClose').addEventListener('click', closePanel);
  el('panelCancel').addEventListener('click', closePanel);
  el('panelSave').addEventListener('click', savePanel);
  el('openSettings').addEventListener('click', openSettings);
  el('settingsClose').addEventListener('click', closeSettings);
  el('settingsCancel').addEventListener('click', closeSettings);
  el('settingsSave').addEventListener('click', saveSettings);
  el('cleanupPreview').addEventListener('click', cleanupPreview);
  // 窗口失焦（切到别的程序）时把拖拽收尾：不然回来会发现格子还粘在鼠标上。
  window.addEventListener('blur', () => { if (state.slotDrag) resetSlotDrag(); });
  el('cleanupRun').addEventListener('click', cleanupRun);
  for (const id of ['retention', 'maxItems', 'maxBytes']) bindSeg(id);
  staleRefresh.addEventListener('click', () => { clearSelection(); refresh(); });
  // 关闭入口就是窗口右上角那个 ×，外加点空白与 Esc；栏里不再放重复的“关闭”。
  // 滚轮缩放：以指针为中心；按住拖动平移；双击在适应与 2 倍之间切换。
  stage.addEventListener('wheel', event => {
    if (lightbox.hidden) return;
    event.preventDefault();
    const { x, y, rect } = centerOffset();
    const factor = event.deltaY < 0 ? ZOOM_STEP : 1 / ZOOM_STEP;
    zoomAt(state.view.scale * factor, event.clientX - rect.left - x, event.clientY - rect.top - y);
  }, { passive: false });
  stage.addEventListener('pointerdown', event => {
    if (lightbox.hidden || event.button !== 0) return;
    // 整张都看得见时拖不动：按住也不该进入拖拽态。
    if (!stage.classList.contains('pannable')) return;
    const view = state.view;
    view.dragging = true; view.moved = false;
    view.startX = event.clientX; view.startY = event.clientY;
    view.originX = view.x; view.originY = view.y;
    stage.classList.add('dragging');
    try { stage.setPointerCapture?.(event.pointerId); } catch { /* 没捕获也能拖。 */ }
  });
  stage.addEventListener('pointermove', event => {
    const view = state.view;
    if (!view.dragging) return;
    const dx = event.clientX - view.startX;
    const dy = event.clientY - view.startY;
    // 超过几个像素就当成拖拽，松手时那次 click 不算“点空白”。
    if (Math.abs(dx) + Math.abs(dy) > 4) view.moved = true;
    view.x = view.originX + dx;
    view.y = view.originY + dy;
    applyView();
  });
  const stopDrag = () => {
    if (!state.view.dragging) return;
    state.view.dragging = false;
    // 用时间戳而不是一次性的布尔：万一 click 没来，350 毫秒后自动失效，不会把下一次点空白挡掉。
    if (state.view.moved) state.view.lastDragAt = Date.now();
    stage.classList.remove('dragging');
  };
  stage.addEventListener('pointerup', stopDrag);
  stage.addEventListener('pointercancel', stopDrag);
  stage.addEventListener('dblclick', event => {
    if (lightbox.hidden) return;
    event.preventDefault();
    if (state.view.scale > 1.02) resetView();
    else { const { rect } = centerOffset(); zoomAt(2, event.clientX - rect.left - rect.width / 2, event.clientY - rect.top - rect.height / 2); }
  });
  el('zoomIn').addEventListener('click', () => { const { x, y } = centerOffset(); zoomAt(state.view.scale * ZOOM_STEP, x, y); });
  el('zoomOut').addEventListener('click', () => { const { x, y } = centerOffset(); zoomAt(state.view.scale / ZOOM_STEP, x, y); });
  el('zoomReset').addEventListener('click', resetView);
  el('lightboxEdit').addEventListener('click', async () => {
    const id = state.lightboxId;
    if (!id) return;
    closeLightbox();
    try { await host.openEditor(id); }
    catch (error) { setResult(`没打开编辑页：${error?.message || error}`, 'warn'); }
  });
  lightboxBack.addEventListener('click', closeLightbox);
  lightbox.addEventListener('click', event => {
    // 拖完松手也会跟一次 click；刚拖过的这一下不算点空白，否则一拖就把图关了。
    if (Date.now() - state.view.lastDragAt < 350) return;
    // 点图片本身不关，点周围空白才关。
    if (event.target === lightbox || event.target === stage) closeLightbox();
  });
  // 点遮罩收起模态，点卡片内部不关。
  for (const modal of [settingsModal, panel, textModal, stashModal, favGroupModal]) {
    modal.addEventListener('click', event => {
      if (event.target !== modal) return;
      if (modal === textModal) closeTextEditor();
      else if (modal === stashModal) closeStashPreview();
      else if (modal === favGroupModal) closeFavGroupModal();
      else modal.hidden = true;
    });
  }
  // 确认卡不能直接 hidden：要先把这个决定交回去，否则等它结果的代码会一直挂着。
  confirmModal.addEventListener('click', event => { if (event.target === confirmModal) settleConfirm(false); });
  confirmOk.addEventListener('click', () => settleConfirm(true));
  el('stashClose').addEventListener('click', closeStashPreview);
  el('stashActivate').addEventListener('click', () => { if (state.stashDetail) activateStashById(state.stashDetail.id); });
  el('stashRemove').addEventListener('click', () => { if (state.stashDetail) removeStashById(state.stashDetail.id); });
  el('confirmCancel').addEventListener('click', () => settleConfirm(false));
  el('confirmClose').addEventListener('click', () => settleConfirm(false));

  document.addEventListener('keydown', event => {
    if (event.key === 'Escape') {
      if (settleConfirm(false)) { event.preventDefault(); return; }
      if (!favPickMenu.hidden) { closeFavPickMenu(); event.preventDefault(); return; }
      if (!sourceMenu.hidden) { setSourceMenu(false); event.preventDefault(); return; }
      if (closeLightbox()) { event.preventDefault(); return; }
      if (closeStashPreview()) { event.preventDefault(); return; }
      if (!favGroupModal.hidden) { closeFavGroupModal(); event.preventDefault(); return; }
      if (!panel.hidden) { closePanel(); event.preventDefault(); return; }
      if (!textModal.hidden) { closeTextEditor(); event.preventDefault(); return; }
      if (!settingsModal.hidden) { closeSettings(); event.preventDefault(); return; }
      host.hide();
      event.preventDefault();
      return;
    }
    if (event.target && (event.target.tagName === 'INPUT' || event.target.tagName === 'TEXTAREA' || event.target.tagName === 'SELECT')) return;
    if (!panel.hidden || !settingsModal.hidden || !textModal.hidden || !lightbox.hidden || !stashModal.hidden || !favGroupModal.hidden) return;
    if (!confirmModal.hidden || !sourceMenu.hidden) return;
    if (event.key === 'ArrowDown') { moveSelection(1); event.preventDefault(); }
    else if (event.key === 'ArrowUp') { moveSelection(-1); event.preventDefault(); }
    else if (event.key === 'Enter') { pasteSelected(); event.preventDefault(); }
    else if (event.key === 'Delete' && state.selectedId) { removeById(state.selectedId); event.preventDefault(); }
  });

  // 新记录进来不让她点一下：合并短时间内的多次复制，刷完把滚动位置放回去。
  // 真抢手的时候（在打字、看图、开着弹窗、拖着格子）不刷，退回那个按钮。
  let autoRefreshTimer;
  function interactiveBusy() {
    return Boolean(state.query) || !lightbox.hidden || !textModal.hidden || !settingsModal.hidden
      || !panel.hidden || !confirmModal.hidden || !stashModal.hidden || !favGroupModal.hidden || !favPickMenu.hidden
      || Boolean(state.slotDrag) || state.busy;
  }
  function scheduleAutoRefresh() {
    clearTimeout(autoRefreshTimer);
    autoRefreshTimer = setTimeout(() => {
      autoRefreshTimer = null;
      if (hidden) { deferredRefresh = true; return; }
      if (interactiveBusy()) { staleRefresh.hidden = false; return; }
      staleRefresh.hidden = true;
      refresh({ keepScroll: true });
    }, 400);
  }

  host.onState(next => {
    // DOM 就绪广播可能先于带浏览位置的首次 State 回包，不要抢先发默认页查询。
    if (!initialStateReady) return;
    const wasEnabled = state.clipboard && state.clipboard.enabled;
    const stashWas = !(state.clipboard && state.clipboard.stashEnabled === false);
    const previousRevision = state.revision;
    state.clipboard = next.clipboard;
    state.phase = next.phase;
    if (Number.isFinite(next.historyRevision)) state.revision = next.historyRevision;
    syncChrome();
    if (!wasEnabled && next.clipboard && next.clipboard.enabled) refresh();
    if (wasEnabled && next.clipboard && !next.clipboard.enabled) { clearSelection(); refresh(); }
    const stashNow = !(next.clipboard && next.clipboard.stashEnabled === false);
    if (stashWas !== stashNow) { clearSelection(); refresh(); }
    // 新记录入库：便签墙和批注组不吃列表数据，不该出现刷新提示；其他地方能自动刷就自动刷。
    if (previousRevision !== null && state.revision !== previousRevision) {
      if (state.tab !== 'history' && state.tab !== 'favorite' && state.tab !== 'stash') return;
      if (hidden) { deferredRefresh = true; return; }
      if (interactiveBusy()) { staleRefresh.hidden = false; return; }
      scheduleAutoRefresh();
    }
  });

  // 窗口每次重新呼出：先清掉上一次的预览（含在途请求），不把旧大图带到新一次里。
  // 也不碰搜索/筛选/选中/分页这些列表状态。
  if (typeof host.onShown === 'function') {
    host.onShown(() => {
      const wasHidden = hidden;
      hidden = false;
      hiddenVisibility = 0;
      hiddenReleaseSent = 0;
      const needsRefresh = wasHidden || deferredRefresh;
      deferredRefresh = false;
      closeLightbox();
      if (needsRefresh) refresh({ keepScroll: true });
    });
  }
  // 原生关闭/Alt+F4 也走这里：预览开着就先回列表，不直接收起窗口。
  if (typeof host.onCloseRequest === 'function') {
    host.onCloseRequest(id => {
      // 预览开着：只关预览，回执 stay，窗口留着用。
      if (closeLightbox()) {
        syncChrome();
        try { host.ackCloseRequest?.(id, 'stay'); } catch { /* 回执失败不影响已关的预览。 */ }
        return;
      }
      // 列表状态：告诉主进程可以收起；收起动作由主进程做，两边不重复 hide。
      try { host.ackCloseRequest?.(id, 'hide'); } catch { /* 回执失败时主进程会超时收起。 */ }
    });
  }

  // 窗口收起：同样作废在途请求；晚到的图不能在看不到的时候把预览打开。
  if (typeof host.onHidden === 'function') {
    host.onHidden(visibility => {
      hidden = true;
      const nextVisibility = isPositiveVisibility(visibility) ? visibility : 0;
      if (nextVisibility !== hiddenVisibility) {
        hiddenReleaseSent = 0;
        lastKeep = '';
      }
      hiddenVisibility = nextVisibility;
      deferredRefresh = false;
      clearTimeout(autoRefreshTimer);
      autoRefreshTimer = null;
      closeLightbox();
      maybeReleaseHidden();
    });
  }

  // 初次加载：先拿状态，再拉列表。
  host.state().then(next => {
    state.clipboard = next.clipboard;
    state.phase = next.phase;
    if (Number.isFinite(next.historyRevision)) state.revision = next.historyRevision;
    const resume = next.resume;
    if (resume && !state.requestSeq && ['history', 'favorite', 'panel', 'groups', 'stash'].includes(resume.tab)) {
      state.tab = resume.tab;
      state.page = resume.page;
      pendingResume = resume;
      for (const tab of document.querySelectorAll('.clip-tabs button')) {
        tab.setAttribute('aria-selected', tab.dataset.tab === state.tab ? 'true' : 'false');
      }
    }
    initialStateReady = true;
    syncChrome();
    refresh();
  }).catch(error => setResult(`历史窗没准备好：${error?.message || error}`, 'warn'));
})();
