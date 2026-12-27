'use strict';
// 剪贴板行内小按钮的悬浮微动效：静态核对样式与图标结构对得上。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const ROOT = path.join(__dirname, '..');
const css = fs.readFileSync(path.join(ROOT, 'renderer', 'clipboard-history.css'), 'utf8');
const html = fs.readFileSync(path.join(ROOT, 'renderer', 'clipboard-history.html'), 'utf8');

test('每个行内按钮都有对应的 @keyframes 和 :hover 动效规则', () => {
  const pairs = [
    ['copy', 'jg-copy'],
    ['edit-text', 'jg-edit'],
    ['note', 'jg-pop'],
    ['lock', 'jg-lock'],
    ['panel', 'jg-square'],
    ['remove', 'jg-trash'],
  ];
  for (const [act, keyframe] of pairs) {
    assert.match(css, new RegExp(`@keyframes ${keyframe}\\b`), `${keyframe} 关键帧要在`);
    const rule = css.match(new RegExp(`\\.clip-act\\[data-act="${act}"\\]:hover[^{]*\\{([^}]*)\\}`));
    assert.ok(rule, `${act} 按钮要有 :hover 动效规则`);
    assert.match(rule[1], new RegExp(`animation:\\s*${keyframe}\\b`), `${act} 的 hover 要挂上 ${keyframe}`);
    assert.match(rule[1], /\binfinite\b/, `${act} 的动效要一直循环`);
  }
  assert.match(css, /@keyframes jg-star\b/);
  assert.match(css, /\.clip-act\.star:hover[^{]*\{[^}]*animation:\s*jg-star\b[^}]*(infinite)/, '星标动效要一直循环');
  assert.match(css, /@keyframes jg-pulse\b/, '锁扣小圆点要有脉冲');
  assert.match(css, /\.clip-act\[data-act="lock"\]:hover svg circle[^{]*\{[^}]*animation:\s*jg-pulse\b[^}]*\binfinite\b/, '锁眼脉冲要一直循环');
});

test('动效依赖的图标部件确实在模板里', () => {
  const svg = name => {
    const match = html.match(new RegExp(`<svg data-icon="${name}"[^>]*>([\\s\\S]*?)</svg>`));
    assert.ok(match, `模板里要有 data-icon="${name}"`);
    return match[1];
  };
  const lock = svg('lock');
  assert.match(lock, /<path /, '锁要有锁梁 path 才能摆动');
  assert.match(lock, /<circle /, '锁要有锁眼 circle 才能脉动');
  assert.equal((svg('panel').match(/<rect /g) || []).length, 4, '便签墙图标要有四格 rect');
  assert.ok(svg('note'), '批注图标要有');
  assert.ok(svg('copy'), '复制图标要有');
  assert.ok(svg('remove'), '删除图标要有');
  assert.ok(svg('edit'), '改字图标要有');
});

test('尊重 prefers-reduced-motion：减少动效时关掉这些悬浮动效', () => {
  assert.match(css, /@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{[\s\S]*?\.clip-act:hover svg[\s\S]*?animation:\s*none;/);
});
