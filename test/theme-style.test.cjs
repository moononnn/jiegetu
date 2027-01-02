'use strict';
// 深色主题的样式契约：dark-only 共享 theme.css + 每页最后引入 + 透明根/整图不加滤镜。
// 这些断言只读 CSS/HTML 文本，不启动 Electron，也不需要真实绘制。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const renderer = path.join(__dirname, '..', 'renderer');
const read = name => fs.readFileSync(path.join(renderer, name), 'utf8');
const stripComments = css => css.replace(/\/\*[\s\S]*?\*\//g, '');
const theme = stripComments(read('theme.css'));

// 取出 @media (prefers-color-scheme: dark) 的完整块（配平花括号）。
function darkBlock(css) {
  const start = css.indexOf('@media (prefers-color-scheme: dark)');
  assert.ok(start >= 0, 'theme.css 必须有 @media (prefers-color-scheme: dark)');
  const from = css.indexOf('{', start) + 1;
  let depth = 1;
  for (let i = from; i < css.length; i += 1) {
    if (css[i] === '{') depth += 1;
    else if (css[i] === '}') { depth -= 1; if (depth === 0) return { before: css.slice(0, start), inside: css.slice(from, i) }; }
  }
  throw new Error('@media (prefers-color-scheme: dark) 没有配平');
}
const split = darkBlock(theme);
const rules = css => [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map(([, head, body]) => ({ selector: head.trim().replace(/\s+/g, ' '), body }));
const rule = (css, selector) => {
  const hit = rules(css).find(item => item.selector === selector);
  assert.ok(hit, '缺少规则：' + selector);
  return hit.body;
};
const DARK = split.inside;

test('theme.css 只在 dark media 里改样式，浅色只声明 color-scheme:light', () => {
  assert.match(split.before, /:root\{color-scheme:light\}/);
  assert.equal(rules(split.before).length, 1, 'dark media 之外只允许那条 color-scheme:light');
  assert.match(rule(DARK, ':root'), /color-scheme:dark/);
});

test('深色核心色板落在 token 上：共享 --ui-* 一组镜像，其余每页仍各自落 token', () => {
  const shared = rule(DARK, 'body[data-ui]');
  for (const [name, value] of Object.entries({
    '--ui-paper': '#17231f', '--ui-card': '#202f29', '--ui-ink': '#e0eee5', '--ui-ink-soft': '#acbfb4', '--ui-ink-faint': '#7f9489',
    '--ui-line': '#405d4e', '--ui-mint': '#7cc3a1', '--ui-selected': '#355747', '--ui-hover': '#30483d',
    '--ui-focus': '#9ed3b6', '--ui-primary': '#b6dbc6', '--ui-on-primary': '#17231f', '--ui-warn': '#f4a8b9', '--ui-warn-soft': '#3b2730'
  })) assert.ok(shared.includes(`${name}:${value}`), `${name} 应为 ${value}`);
  const editor = rule(DARK, '.image-editor');
  for (const [name, value] of Object.entries({
    '--ie-paper': '#17231f', '--ie-ink': '#e0eee5', '--ie-muted': '#acbfb4', '--ie-line': '#405d4e',
    '--ie-mint': '#355747', '--ie-edge': '#486959', '--ie-focus': '#e89bb0', '--ie-white': '#202f29'
  })) assert.ok(editor.includes(`${name}:${value}`), `${name} 应为 ${value}`);
  assert.match(rule(DARK, 'body:has(> #record)'), /--mint:#355747/);
  assert.match(rule(DARK, 'body:has(> header > #height)'), /--ink:#e0eee5/);
});

test('主按钮是浅绿底深绿字，选中/悬停用暗绿面', () => {
  assert.match(rule(DARK, '#actions #copy'), /background:#b6dbc6/);
  assert.match(rule(DARK, '#actions #copy'), /color:#17231f/);
  assert.match(rule(DARK, '.image-editor button.ie-primary'), /background:#b6dbc6/);
  assert.match(rule(DARK, '.image-editor button.ie-primary'), /color:#17231f/);
  assert.match(rule(DARK, '.image-editor button[aria-pressed=true]'), /background:#355747/);
  assert.match(rule(DARK, '.image-editor button:hover:not(:disabled)'), /background:#30483d/);
  assert.match(rule(DARK, 'body:has(> #record) #copy,body:has(> #record) #start,body:has(> #record) #stop'), /background:#b6dbc6/);
});

test('深色覆盖了标题栏、提示、动作条、预览壳、确认面板与时间轴', () => {
  for (const selector of ['#hint', '#long-capture-tip', '#actions', '#long-preview', '#viewer-status',
    '.window-titlebar', '.exit-confirm-panel', '#gif-editor', '.image-editor .ie-warning']) {
    const body = rule(DARK, selector);
    assert.match(body, /background:#/, selector + ' 要有自己的深色底');
  }
  assert.match(rule(DARK, '.window-titlebar'), /background:#21382d/);
  assert.match(rule(DARK, '#hint'), /color:#e0eee5/);
  assert.match(rule(DARK, '.exit-confirm-panel'), /color:#e0eee5|border-color:#486959/);
  assert.match(rule(DARK, '#gif-editor'), /color:#e0eee5/);
});

test('透明根不被铺底：不给 :root/html/body 通用背景，遮罩与预览外壳只换色', () => {
  const banned = rules(DARK).filter(item => ['html', 'body', ':root'].includes(item.selector) && /(^|;)background(:|-color)?:/.test(item.body));
  assert.deepEqual(banned.map(item => item.selector), [], '透明根/页面根不允许写 background');
  assert.equal(rules(DARK).filter(item => ['#veil', '#box', '.shade', '.exit-confirm-overlay', '#image-viewer'].includes(item.selector)
    && /(^|;)background:/.test(item.body)).length, 0, '遮罩/整屏层不能改 background（alpha 与黑蒙版必须原样）');
  assert.match(rule(DARK, '.exit-confirm-overlay'), /^color:/);
});

test('不给图片和画布加滤镜，也不碰绘图/导出路径', () => {
  const flat = DARK.replace(/\s+/g, '');
  assert.doesNotMatch(flat, /(?:^|[;{])filter:/);
  assert.doesNotMatch(flat, /backdrop-filter/);
  assert.doesNotMatch(flat, /(?:^|[;{])opacity:/);
  assert.doesNotMatch(DARK, /(^|[\s,{}])(img|canvas|video)\b/i, 'theme.css 不应直接选中 img/canvas/video');
  for (const name of ['image-editor.js', 'gif-editor.js', 'selection.js', 'scroll-bar.js']) {
    assert.doesNotMatch(read(name), /theme\.css|data-theme/, name + ' 不应出现主题脚本/主题属性');
  }
});

test('接入主题的页面都在最后引入 theme.css（共享基础 ui.css 在前）', () => {
  const pages = ['index.html', 'selection.html', 'image-editor-window.html', 'gif-recorder.html', 'scroll-bar.html', 'scroll-mask.html', 'welcome.html', 'tray-menu.html'];
  for (const page of pages) {
    const html = read(page);
    const links = [...html.matchAll(/<link[^>]*rel="stylesheet"[^>]*href="([^"]+)"/g)].map(match => match[1]);
    assert.ok(links.length > 0, page + ' 没有任何样式表');
    assert.equal(links[links.length - 1], 'theme.css', page + ' 的 theme.css 必须是最后一个样式表');
    assert.equal(links.filter(href => href === 'theme.css').length, 1, page + ' 只能引入一次 theme.css');
  }
});

test('深色 token 的页钩子在各页 DOM 里真的成立（#height 不是 body 直接子元素）', () => {
  const index = read('index.html');
  assert.match(index, /<body[^>]*>\s*<header id="titlebar"/, 'index 的 #titlebar 必须是 body 直接子元素');
  const bar = read('scroll-bar.html');
  assert.match(bar, /<header[^>]*>\s*<strong id="height"/, 'scroll-bar 的 #height 在 header 里');
  assert.match(read('gif-recorder.html'), /<body>\s*<section id="record"/, 'gif-recorder 的 #record 必须是 body 直接子元素');
  assert.match(read('image-editor-window.html'), /<section id="editor-root"/, '编辑窗要有 #editor-root');
});

test('不改探针/边框页：gif-border、target、overlay 不引入 theme.css', () => {
  for (const page of ['gif-border.html', 'target.html', 'overlay.html']) {
    assert.doesNotMatch(read(page), /theme\.css/, page + ' 不应引入主题样式');
  }
  assert.doesNotMatch(read('gif-border.css'), /var\(--(?:theme|paper|bg|ink)/, '录制边框色保持原常量');
});

test('每个有 UI 深色版的页面都覆盖到：一摞三窗、欢迎页、视频剪辑、托盘、剪贴板、工作台', () => {
  assert.match(DARK, /body:has\(> #stash-panel\) #stash-panel\{box-shadow:/, '一摞面板只留窗影，颜色走共享镜像');
  assert.match(DARK, /body:has\(> #text-editor\) #text-editor\{box-shadow:/, '编辑文字窗只留窗影');
  assert.match(DARK, /body:has\(> #viewer\) #viewer\{box-shadow:/, '看大图窗只留窗影');
  assert.match(DARK, /\.clip-modal\{background:rgba\(0,0,0,\.4\)\}/, '剪贴板弹窗深色罩更沉');
  assert.match(DARK, /#actions #copy-rounded\[aria-pressed="true"\]\{color:#e0eee5;background:#355747;box-shadow:inset 0 0 0 1px #486959\}/);
  assert.match(DARK, /#actions #favorite\[aria-pressed="true"\]\{color:#b6dbc6\}/);
  assert.doesNotMatch(DARK, /#actions #favorite\[aria-pressed="true"\]\{[^}]*background:/, '收藏亮起在深色也不铺底');
  assert.match(DARK, /#actions #favorite-more\[aria-expanded="true"\]\{background:#30483d;color:#b6dbc6\}/);
  assert.match(DARK, /#actions \.action-group > button:hover:not\(:disabled\),#actions \.bar-split > button:hover:not\(:disabled\)\{background:#30483d\}/, '工具条按钮悬停不掉回浅底');
  assert.match(DARK, /#actions #retake:hover:not\(:disabled\)\{background:#30483d\}/);
  assert.match(DARK, /#actions \.bar-sep\{background:#405d4e\}/, '分隔线跟深色细线');
  assert.match(DARK, /#actions \.bar-ic,#actions \.bar-caret\{color:#acbfb4\}/, '图标在深色下看得见');
  assert.match(DARK, /#actions \.bar-menu\{background:#202f29;border-color:#405d4e;box-shadow:/, '另存菜单有深色底');
  assert.match(DARK, /#actions \.bar-note\{color:#acbfb4\}/, '菜单次要说明可读');
  assert.match(DARK, /#gif-editor \.ge-actions \[data-ge="remove"\]\{background:#3b2730;border-color:#6d4253;color:#f4a8b9\}/);
  assert.match(DARK, /#gif-editor \.ge-actions \[data-ge="remove"\]:hover:not\(:disabled\)\{background:#4a2f3a\}/);
  assert.match(DARK, /body:has\(> #record\) #gif-close-confirm\{border-color:#486959;box-shadow:/);
  assert.match(DARK, /body:has\(> #record\) #discard-gif\{background:#3b2730;border-color:#6d4253;color:#f4a8b9\}/);
  for (const page of ['video-editor.css', 'workspace.css']) {
    const css = stripComments(read(page));
    assert.match(css, /@media \(prefers-color-scheme:\s*dark\)/, page + ' 要有自己的深色媒体查询');
  }
  // 设置/欢迎/托盘/剪贴板/一摞三窗已改由共享令牌 + theme.css 的 body[data-ui] 镜像，不再各自写一套深色值。
  for (const page of ['style.css', 'welcome.css', 'tray-menu.css', 'clipboard-history.css', 'stash-bar.css', 'stash-preview.css', 'stash-text-edit.css']) {
    assert.equal(/@media \(prefers-color-scheme:\s*dark\)/.test(stripComments(read(page))), false, page + ' 的深色不写在自己文件里');
  }
  for (const page of ['index.html', 'welcome.html', 'tray-menu.html', 'clipboard-history.html', 'stash-bar.html', 'stash-preview.html', 'stash-text-edit.html']) {
    const html = read(page);
    assert.match(html, /<body[^>]*data-ui="/, page + ' 要显式声明 data-ui 才接入共享视觉基础');
    assert.ok(html.indexOf('href="ui.css"') > 0 && html.indexOf('href="ui.css"') < html.indexOf('href="theme.css"'), page + ' 先引 ui.css 再引 theme.css');
  }
  assert.match(stripComments(read('video-editor.css')), /@media \(prefers-color-scheme:\s*dark\)[\s\S]*--bg: #17231f/);
  for (const page of ['tray-menu.html', 'workspace.html', 'clipboard-history.html', 'welcome.html', 'video-editor.html']) {
    assert.ok(read(page).length > 0, page + ' 存在');
  }
});

test('其他页深色悬停/选中也不掉回浅底浅字', () => {
  // 剪贴板/一摞改用共享令牌后，浅深两套走同一对令牌：主按钮、提示条、危险按钮都从 --ui-* 取色。
  const clip = stripComments(read('clipboard-history.css'));
  assert.equal(/@media \(prefers-color-scheme:\s*dark\)/.test(clip), false, '剪贴板自己的深色块已撤，统一进 theme.css');
  assert.match(clip, /\.clip-toast \{[^}]*background: var\(--ui-ink\); color: var\(--ui-paper\)/, '提示条底色/字色走令牌');
  assert.match(clip, /\.clip-toast\[data-tone="warn"\] \{ background: var\(--ui-warn\); color: var\(--ui-paper\); \}/);
  assert.match(clip, /button\.danger\.strong \{[^}]*background: var\(--ui-warn-soft\); color: var\(--ui-warn\)/, '危险按钮亮色深色共用一对警示令牌');
  assert.match(clip, /button\.danger\.strong:hover:not\(:disabled\) \{[^}]*background: var\(--ui-warn\); border-color: var\(--ui-warn\); color: var\(--ui-paper\)/);
  for (const file of ['stash-bar.css', 'stash-preview.css', 'stash-text-edit.css']) {
    assert.match(stripComments(read(file)), /var\(--ui-/, file + ' 用共享令牌取色');
  }
  // 欢迎页/托盘的深色镜像：主按钮梯度换浅绿底深绿字、开关钮跟纸面走、hero 阴影加深（都在共享镜像里）。
  assert.match(DARK, /--ui-primary:#b6dbc6;--ui-primary-hover:#c9e6d6;--ui-primary-active:#a9d5bd;--ui-on-primary:#17231f/);
  assert.match(DARK, /--ui-knob:#e0eee5/);
  assert.match(DARK, /--ui-shadow-hero:0 6px 18px rgba\(0,0,0,\.35\)/);
});
