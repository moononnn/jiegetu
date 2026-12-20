// 自绘悬停气泡：接管页面里所有 title / data-tip 提示。
// - 委托在 document 上，动态插入的元素（编辑器工具条、工作台列表等）也会生效；
// - 第一次悬停时把 title 收进 data-tip 并摘掉 title 属性，原生黑色提示不会再冒出来；
// - 鼠标停一小会儿才显示，键盘 Tab 聚焦也会显示；滚动、点击、Esc、移开都收起。
'use strict';
(() => {
  if (window.__jiegetuTooltip) return;
  window.__jiegetuTooltip = true;

  const HOVER_DELAY = 360;
  const FOCUS_DELAY = 80;
  let tip = null;
  let owner = null;
  let showTimer = 0;

  function ensureTip() {
    if (tip && tip.isConnected) return tip;
    tip = document.createElement('div');
    tip.id = 'app-tooltip';
    tip.setAttribute('role', 'tooltip');
    tip.setAttribute('aria-hidden', 'true');
    tip.dataset.show = 'false';
    document.body.appendChild(tip);
    return tip;
  }

  function clearShow() {
    if (showTimer) { clearTimeout(showTimer); showTimer = 0; }
  }

  function hideTip() {
    clearShow();
    owner = null;
    if (!tip) return;
    tip.dataset.show = 'false';
    tip.setAttribute('aria-hidden', 'true');
  }

  // 读提示文字：data-tip 优先；没有就把 title 挪过去并删掉 title，挡住原生提示。
  function textOf(el) {
    let text = (el.getAttribute('data-tip') || '').trim();
    const title = el.getAttribute('title');
    if (title !== null) {
      const trimmed = title.trim();
      if (trimmed && !text) text = trimmed;
      if (trimmed) el.setAttribute('data-tip', text);
      el.removeAttribute('title');
    }
    return text;
  }

  function targetFrom(node) {
    if (!node || node.nodeType !== 1 || !node.closest) return null;
    const el = node.closest('[data-tip], [title]');
    if (!el || el === tip) return null;
    return el;
  }

  function place(el, text) {
    if (!el || !el.isConnected) return;
    const el2 = ensureTip();
    el2.textContent = text;
    el2.dataset.show = 'false';
    const r = el.getBoundingClientRect();
    const vw = window.innerWidth || document.documentElement.clientWidth || 0;
    const vh = window.innerHeight || document.documentElement.clientHeight || 0;
    if (!vw || !vh) return;
    const gap = 7, edge = 8;
    const tw = el2.offsetWidth, th = el2.offsetHeight;
    let side = 'below';
    let top = r.bottom + gap;
    if (top + th > vh - edge) {
      if (r.top - gap - th >= edge) {
        side = 'above';
        top = r.top - gap - th;
      } else {
        // 上下都放不下（很矮的窗，比如录制浮条）：宁可不弹，也别盖住控件。
        el2.dataset.show = 'false';
        return;
      }
    }
    let left = r.left + (r.width - tw) / 2;
    left = Math.max(edge, Math.min(vw - tw - edge, left));
    el2.dataset.side = side;
    el2.style.left = `${Math.round(left)}px`;
    el2.style.top = `${Math.round(top)}px`;
    el2.setAttribute('aria-hidden', 'false');
    // 下一帧再亮出来，让位移和淡入走过渡；期间如果换了目标就不亮。
    requestAnimationFrame(() => {
      if (owner === el && el2.textContent === text) el2.dataset.show = 'true';
    });
  }

  function schedule(el, delay, text) {
    if (!el || !text) return;
    clearShow();
    if (owner && owner !== el) hideTip();
    owner = el;
    showTimer = setTimeout(() => {
      showTimer = 0;
      if (owner === el) place(el, text);
    }, delay);
  }

  document.addEventListener('pointerover', event => {
    const el = targetFrom(event.target);
    if (!el) { hideTip(); return; }
    if (owner === el) return;
    const text = textOf(el);
    if (!text) return;
    schedule(el, HOVER_DELAY, text);
  }, true);

  document.addEventListener('pointerout', event => {
    if (!owner) return;
    const to = event.relatedTarget;
    if (to && (owner === to || (owner.contains && owner.contains(to)))) return;
    hideTip();
  }, true);

  document.addEventListener('pointercancel', hideTip, true);
  document.addEventListener('pointerdown', hideTip, true);
  document.addEventListener('keydown', event => { if (event.key === 'Escape') hideTip(); }, true);

  function focusVisible(el) {
    try { return typeof el.matches === 'function' && el.matches(':focus-visible'); }
    catch { return false; }
  }

  document.addEventListener('focusin', event => {
    const el = targetFrom(event.target);
    if (!el || !focusVisible(el)) return;
    const text = textOf(el);
    if (text) schedule(el, FOCUS_DELAY, text);
  }, true);

  document.addEventListener('focusout', event => {
    if (!owner) return;
    const target = event.target;
    if (target && (owner === target || (owner.contains && owner.contains(target)))) hideTip();
  }, true);

  window.addEventListener('scroll', hideTip, true);
  window.addEventListener('resize', hideTip);
  window.addEventListener('blur', hideTip);
})();
