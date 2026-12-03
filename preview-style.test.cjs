'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const css = fs.readFileSync(path.join(__dirname, '../renderer/selection.css'), 'utf8');
const block = selector => {
  const match = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].find(([, head]) => head.trim() === selector);
  assert.ok(match, selector);
  return match[2];
};
test('长图预览仅背景半透明，不降低整层或截图的不透明度', () => {
  const viewer = block('#image-viewer');
  assert.match(viewer, /background:rgba\(10,31,25,\.34\)/);
  assert.doesNotMatch(viewer, /(?:^|;)opacity:/);
  const image = block('#viewer-image');
  assert.match(image, /background:#f7faf6/);
  assert.doesNotMatch(image, /(?:^|;)opacity:/);
});
test('顶栏不再整屏铺实色，控件和提示各保留可读底色', () => {
  assert.match(block('.viewer-header'), /background:transparent/);
  assert.match(block('.viewer-controls'), /background:#f7faf6/);
  assert.match(block('#viewer-status'), /width:max-content/);
});
test('仅移除滚动区整屏系统焦点边线，保留局部键盘焦点提示与按钮轮廓', () => {
  assert.match(block('#viewer-scroll:focus'), /outline:none/);
  assert.match(block('body:has(#viewer-scroll:focus-visible) #viewer-status'), /box-shadow:0 0 0 2px #a8cbb9/);
  assert.match(block('.viewer-controls button:focus-visible'), /outline:3px solid #e89bb0/);
  assert.match(block('#viewer-scroll'), /cursor:grab/);
});
test('预览打开时隐藏底下缩略图及旧遮罩，关闭时由CSS自动恢复', () => {
  for (const id of ['long-preview', 'hint', 'veil', 'box']) {
    assert.ok(css.includes(`body:has(#image-viewer:not([hidden])) #${id}`));
  }
  assert.match(css, /#box\{visibility:hidden\}/);
  assert.match(css, /@media\(max-width:640px\).*max-width:calc\(100% - 32px\)/);
});
