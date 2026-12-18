// 离屏核对宿主和页面的窗口契约；实际拖动与 DPI 仍须上屏验收。
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const read = name => fs.readFileSync(path.join(__dirname, name), 'utf8');

test('图片编辑沿用页面标题，隐藏系统标题且保留同高窗控', () => {
  const host = read('editor_service.go').split('func (s *webShell) openEditorWindow(')[1].split('if win == nil')[0];
  const css = read('../renderer/image-editor-window.css');
  const height = css.match(/\.window-titlebar\{[^}]*height:(\d+)px/)[1];
  assert.match(host, /TitleBarStyle:\s*mygo\.TitleBarHidden,/);
  assert.equal(host.match(/TitleBarHeight:\s*(\d+),/)[1], height);
  assert.doesNotMatch(host, /(?:Frameless|HideWindowButtons|DisableMove|DisableResize):\s*true/);
  assert.match(css, /\.window-titlebar-drag\{[^}]*--app-region:drag/);
});

test('GIF 只有预览和剪辑面板开启拖动，按钮、时间轴和重录浮条不参与', () => {
  const go = read('webgif.go');
  const css = read('../renderer/gif-recorder.css');
  assert.match(go.split('func (s *webShell) layoutGIFPanel(')[1].split('func ')[0], /win\.SetMovable\(true\)/);
  assert.match(go.split('case "retry":')[1].split('case "save"')[0], /win\.SetMovable\(false\)[\s\S]*win\.SetBounds/);
  assert.match(css, /#preview > \.row,#gif-editor \.ie-header\{--app-region:drag\}/);
  assert.match(css, /#preview \.actions,#gif-editor \.ie-header :is\(button,[^}]*--app-region:no-drag/);
  assert.doesNotMatch(css, /(?:#record|\.ge-track|\.ie-workspace)[^{}]*\{[^}]*--app-region:drag/);
});
