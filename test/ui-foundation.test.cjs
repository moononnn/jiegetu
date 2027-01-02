'use strict';
// 共享视觉基础（ui.css）的静态契约：令牌完整、深色镜像齐全、按 data-ui 显式接入、未接入页面不受影响。
// 只读 CSS/HTML 文本，不启动窗口；真实的亮/暗渲染由 Edge headless 脚本另行实测。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const RENDERER = path.join(__dirname, '..', 'renderer');
const read = name => fs.readFileSync(path.join(RENDERER, name), 'utf8');
const strip = css => css.replace(/\/\*[\s\S]*?\*\//g, '');
const ui = strip(read('ui.css'));
const theme = strip(read('theme.css'));
const DARK = (() => {
  const start = theme.indexOf('@media (prefers-color-scheme: dark)');
  assert.ok(start >= 0, 'theme.css 必须有深色媒体');
  const from = theme.indexOf('{', start) + 1;
  let depth = 1;
  for (let i = from; i < theme.length; i += 1) {
    if (theme[i] === '{') depth += 1;
    else if (theme[i] === '}') { depth -= 1; if (depth === 0) return theme.slice(from, i); }
  }
  throw new Error('theme.css 深色块没配平');
})();
const rootTokens = css => {
  const block = css.match(/:root\s*\{([^}]*)\}/);
  assert.ok(block, '缺少 :root 令牌块');
  return [...block[1].matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+);/g)].map(([, name, value]) => [name, value.trim()]);
};
const lightTokens = Object.fromEntries(rootTokens(ui));
const darkMirror = Object.fromEntries([...DARK.match(/:root\s*\{([^}]*)\}/g) || []]
  .flatMap(block => [...block.matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+)/g)].map(([, name, value]) => [name, value.trim()])));
const darkShared = (() => {
  const block = DARK.match(/body\[data-ui\]\s*\{([^}]*)\}/);
  assert.ok(block, 'theme.css 的深色里要有 body[data-ui] 的共享镜像');
  return Object.fromEntries([...block[1].matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+?)(?=;|$)/g)].map(([, name, value]) => [name, value.trim()]));
})();

test('共享令牌：奶白纸面 / 墨绿字 / 薄荷选中 / 14-10-8 圆角层次 / 间距字重图标刻度', () => {
  assert.equal(lightTokens['--ui-paper'], '#fbf8f2');
  assert.equal(lightTokens['--ui-card'], '#fffdf8');
  assert.equal(lightTokens['--ui-ink'], '#2f3a34');
  assert.equal(lightTokens['--ui-ink-soft'], '#6d7d73');
  assert.equal(lightTokens['--ui-mint'], '#4f8f77');
  assert.equal(lightTokens['--ui-selected'], 'linear-gradient(180deg, #eaf5ef 0%, #ddeee5 100%)');
  assert.equal(lightTokens['--ui-primary'], 'linear-gradient(180deg, #5b9f87 0%, #4b8d74 100%)', '主按钮与 AB14 复制键同一梯度');
  assert.equal(lightTokens['--ui-r-1'], '14px');
  assert.equal(lightTokens['--ui-r-2'], '10px');
  assert.equal(lightTokens['--ui-r-3'], '8px');
  for (const name of ['--ui-sp-1', '--ui-sp-3', '--ui-sp-5', '--ui-fw-1', '--ui-fw-2', '--ui-fw-3', '--ui-icon', '--ui-icon-sm', '--ui-icon-xs', '--ui-stroke', '--ui-font', '--ui-font-mono', '--ui-focus', '--ui-line', '--ui-warn']) {
    assert.ok(lightTokens[name], `缺令牌 ${name}`);
  }
  assert.equal(lightTokens['--ui-stroke'], '1.6', '线性图标统一 1.6 线宽');
});

test('深色镜像：浅色里每个颜色令牌都在 theme.css 的 body[data-ui] 里有对应深色值', () => {
  const nonColor = new Set(['--ui-r-1', '--ui-r-2', '--ui-r-3', '--ui-r-full', '--ui-sp-1', '--ui-sp-2', '--ui-sp-3', '--ui-sp-4', '--ui-sp-5', '--ui-sp-6',
    '--ui-fw-1', '--ui-fw-2', '--ui-fw-3', '--ui-font', '--ui-font-mono', '--ui-icon', '--ui-icon-sm', '--ui-icon-xs', '--ui-stroke', '--ui-ease', '--ui-fast']);
  const missing = Object.keys(lightTokens).filter(name => !nonColor.has(name) && !(name in darkShared));
  assert.deepEqual(missing, [], '这些颜色令牌缺深色镜像：' + missing.join('、'));
  assert.equal(darkShared['--ui-paper'], '#17231f');
  assert.equal(darkShared['--ui-card'], '#202f29');
  assert.equal(darkShared['--ui-ink'], '#e0eee5');
  assert.equal(darkShared['--ui-selected'], '#355747');
  assert.equal(darkShared['--ui-primary'], '#b6dbc6', '深色主按钮是浅绿底');
  assert.equal(darkShared['--ui-on-primary'], '#17231f', '深色主按钮是深绿字');
  assert.match(DARK, /body\[data-ui\]\{[^}]*--ui-primary-hover:#c9e6d6;--ui-primary-active:#a9d5bd/);
});

test('ui.css 只有浅色令牌与复用配方，按 data-ui 显式作用域，不加滤镜/动画/脚本', () => {
  assert.equal(/@media\s*\(prefers-color-scheme/.test(ui), false, '深色只能写在 theme.css');
  assert.equal(/@keyframes|animation\s*:/.test(ui), false, '热路径不新增动画');
  assert.equal(/backdrop-filter|filter\s*:/.test(ui), false, '不做大面积模糊');
  assert.equal(/<script|url\(/.test(ui), false, '纯 CSS，不引外链');
  for (const recipe of [/\[data-ui\]\s*\.primary\s*\{/, /\[data-ui\]\s*\.switch\s*\{/, /\[data-ui\]\s*\.switch\s*>\s*span\s*\{/, /:where\(\[data-ui\]\)\s*svg\s*\{/, /:where\(\[data-ui\]\s*:is\(button, summary, kbd, a\)\):focus-visible\s*\{/]) {
    assert.match(ui, recipe, '配方要显式挂在 [data-ui] 上：' + recipe);
  }
  assert.equal(/^\s*(?:button|svg|\.primary|\.switch)\s*\{/m.test(ui), false, '配方不能写成全局裸选择器');
});

test('接入页面显式写 data-ui 并先引 ui.css：设置、欢迎、托盘、剪贴板、一摞三窗；未接入页面完全不受影响', () => {
  const pages = { 'index.html': 'settings', 'welcome.html': 'welcome', 'tray-menu.html': 'tray', 'clipboard-history.html': 'clipboard', 'stash-bar.html': 'stash-bar', 'stash-preview.html': 'stash-preview', 'stash-text-edit.html': 'stash-text-edit', 'image-editor-window.html': 'image-editor' };
  for (const [page, scope] of Object.entries(pages)) {
    const html = read(page);
    assert.match(html, new RegExp(`<body[^>]*data-ui="${scope}"`), `${page} 要写 data-ui="${scope}"`);
    const links = [...html.matchAll(/<link[^>]*rel="stylesheet"[^>]*href="([^"]+)"/g)].map(item => item[1]);
    assert.equal(links[0], 'ui.css', `${page} 先引 ui.css`);
    assert.equal(links.at(-1), 'theme.css', `${page} 最后引 theme.css（深色镜像要在最后生效）`);
  }
  // 第三批里不写 data-ui 的页面只拿令牌（ui.css 在最前），不开共享配方与 svg 基线，避开编辑器/内容层。
  for (const page of ['gif-recorder.html', 'scroll-bar.html', 'video-indicator.html', 'workspace.html', 'video-editor.html', 'selection.html']) {
    const html = read(page);
    const links = [...html.matchAll(/<link[^>]*rel="stylesheet"[^>]*href="([^"]+)"/g)].map(item => item[1]);
    assert.equal(links[0], 'ui.css', page + ' 令牌表排最前');
    assert.doesNotMatch(html, /<body[^>]*data-ui=/, page + ' 不写 data-ui，共享配方与 svg 基线不落到它身上');
  }
  const editor = read('image-editor-window.html');
  assert.ok(editor.indexOf('href="ui.css"') < editor.indexOf('href="image-editor.css"'), '编辑窗先引共享令牌');
  assert.match(editor, /<body data-ui="image-editor"/, '编辑窗显式接入（图标 svg 与共享基线同值，内容全是 canvas）');
});

test('设置/欢迎/托盘不再各写一套深色与重复按钮色：几何留着，颜色圆角走令牌', () => {
  for (const file of ['style.css', 'welcome.css', 'tray-menu.css', 'clipboard-history.css']) {
    assert.equal(/@media\s*\(prefers-color-scheme:\s*dark\)/.test(strip(read(file))), false, file + ' 的深色只在 theme.css');
  }
  const clip = strip(read('clipboard-history.css'));
  assert.match(clip, /--paper: var\(--ui-paper\); --surface: var\(--ui-card\); --ink: var\(--ui-ink\)/, '剪贴板页内旧变量指向共享令牌');
  assert.match(clip, /\.clip-tabs button\[aria-selected="true"\] \{[^}]*background: var\(--ui-selected\); color: var\(--ui-selected-ink\)/, '分类页签选中是薄荷选中底，不再抢主按钮实心色');
  assert.match(clip, /\.clip-row \{[^}]*background: var\(--ui-card\); border: 1px solid transparent; border-radius: var\(--ui-r-2\)/, '列表行卡 10px、默认不画框');
  assert.match(clip, /\.clip-row\[aria-selected="true"\] \{[^}]*background: var\(--ui-selected\); border-color: var\(--ui-mint\)/, '选中行可辨：薄荷选中底 + 实边');
  assert.match(clip, /\.clip-modal-card \{[^}]*border-radius: var\(--ui-r-1\)/, '弹窗面板 14px');
  assert.match(clip, /\.clip-icon-button \{[^}]*border: 1px solid transparent; background: transparent/, '工具区图标按钮无框幽灵态');
  assert.match(clip, /\.clip-act\.star\[aria-pressed="true"\] svg \{ fill: currentColor; \}/, '收藏星形亮起是填实的线性图标');
  const style = strip(read('style.css'));
  assert.match(style, /--paper: var\(--ui-paper\)/);
  assert.equal(/--paper:\s*#/.test(style), false, '设置页不再自带裸色令牌');
  assert.match(style, /\.nav-item\[aria-current='page'\]\s*\{[^}]*background: var\(--ui-selected\)/, '选中态用薄荷选中底');
  assert.match(style, /#theme-group button\[aria-pressed='true'\]\s*\{[^}]*var\(--ui-selected\)/);
  assert.match(style, /\.update-banner\s*\{[^}]*border-radius: var\(--ui-r-1\)/, '横幅是面板层 14px');
  assert.match(style, /border: 1px solid var\(--ui-line\); border-radius: var\(--ui-r-2\);/, '普通按钮 10px');
  assert.match(style, /\.keycap\s*\{[^}]*border-radius: var\(--ui-r-3\)/, '键帽 8px');
  const welcome = strip(read('welcome.css'));
  assert.match(welcome, /\.primary \{ width: 100%; min-height: 38px; \}/, '主按钮只留尺寸，颜色/圆角由共享配方给');
  assert.equal(/\.switch/.test(welcome), false, '欢迎页开关用共享配方');
  assert.match(welcome, /\.options \{[^}]*border-radius: var\(--ui-r-1\)/);
  const tray = strip(read('tray-menu.css'));
  assert.equal(/\.switch/.test(tray), false);
  assert.match(tray, /min-height: 34px/, '菜单行高度边界不变');
  assert.match(tray, /min-height: 40px/, '主行动行高度边界不变');
  assert.match(tray, /\.item\.primary \{[^}]*background: var\(--ui-selected\)/, '主行动是薄荷选中底');
  assert.match(tray, /\.item \{[^}]*border-radius: var\(--ui-r-3\)/, '菜单行 8px');
});

test('通用提示与确认：气泡自持亮/暗一对，确认框面板 14 / 按钮 10 且安全项是主按钮', () => {
  const tip = strip(read('tooltip.css'));
  assert.match(tip, /border-radius:10px/);
  assert.match(tip, /--tip-bg:#fffdf8/);
  assert.match(tip, /@media \(prefers-color-scheme: dark\)[\s\S]*--tip-bg:#202f29/, '气泡挂在无 theme.css 的页面，自带深色');
  const confirm = strip(read('exit-confirmation.css'));
  assert.match(confirm, /\.exit-confirm-panel \{[^}]*border-radius: 14px/);
  assert.match(confirm, /\.exit-confirm-actions button \{[^}]*border-radius: 10px/);
  assert.match(confirm, /\.exit-confirm-actions \.exit-confirm-keep \{[^}]*linear-gradient\(180deg, #5b9f87 0%, #4b8d74 100%\)/, '安全项是薄荷主按钮');
  assert.match(confirm, /background: rgba\(21, 46, 37, \.38\)/, '遮罩色不改');
  assert.match(DARK, /\.exit-confirm-actions \.exit-confirm-keep\{background:#b6dbc6;border-color:#b6dbc6;color:#17231f\}/);
});

test('第二批：一摞三窗几何不越界、主按钮走共享配方、内容图不改色', () => {
  const bar = strip(read('stash-bar.css'));
  // Go 侧 stashPanelHeight 按这组数算窗高：12 内边距 / 22 标题行 / 96 卡片 / 3 列 / 8 距 / 34 底栏。
  assert.match(bar, /#stash-panel\{[^}]*padding:12px[^}]*gap:8px[^}]*background:var\(--ui-paper\)[^}]*border-radius:var\(--ui-r-1\)/, '面板几何与令牌');
  assert.match(bar, /#bar-top\{[^}]*height:22px/, '标题行 22px 不变');
  assert.match(bar, /#cards\{[^}]*grid-template-columns:repeat\(3,minmax\(0,1fr\)\);grid-auto-rows:96px;gap:8px/, '卡片 96 / 3 列 / 8 距不变');
  assert.match(bar, /\.card\{[^}]*height:96px/, '卡片高度不变');
  assert.match(bar, /#bar-actions\{[^}]*height:34px/, '底栏 34 不变');
  assert.match(bar, /\.card\[aria-pressed="true"\]\{background:var\(--ui-selected\);border-color:var\(--ui-mint\)/, '选中卡是薄荷选中底 + 实边');
  assert.equal(/\.card\[aria-pressed="false"\]\{[^}]*border-style:dashed/.test(bar), false, '未选中不再画虚线框');
  assert.match(read('stash-bar.html'), /<button id="paste" type="button" class="primary"/, '粘贴是共享主按钮');
  assert.match(read('stash-text-edit.html'), /<button id="save" type="button" class="primary"/, '存回一摞是共享主按钮');
  const edit = strip(read('stash-text-edit.css'));
  assert.match(edit, /#text-editor\{[^}]*padding:12px[^}]*gap:8px[^}]*background:var\(--ui-paper\)/, '编辑窗几何与令牌');
  assert.match(edit, /\.editor-head\{[^}]*height:32px/, '编辑窗标题行 32 不变');
  const preview = strip(read('stash-preview.css'));
  assert.match(preview, /\.viewer-head\{[^}]*height:44px/, '看图窗头 44 不变');
  assert.match(preview, /\.viewer-bar\{[^}]*height:40px/, '看图窗底栏 40 不变');
  // 内容图不加滤镜/不叠色：三个文件里都没有对 img 的 filter/opacity 规则，图像原色照旧。
  for (const file of ['clipboard-history.css', 'stash-bar.css', 'stash-preview.css', 'stash-text-edit.css']) {
    const css = strip(read(file));
    assert.equal(/(^|[;{\s])filter\s*:/.test(css), false, file + ' 不用滤镜');
    assert.equal(/img[^{}]*\{[^}]*(filter|opacity)\s*:/.test(css), false, file + ' 不给内容图叠色');
  }
  assert.match(strip(read('clipboard-history.css')), /\.clip-lightbox-image \{[^}]*background: #fff/, '看图底仍是白纸，图片保持原色');
});

test('第二批：图标统一线性；共享 svg 基线只碰图标不碰内容', () => {
  const clipHtml = read('clipboard-history.html');
  assert.match(clipHtml, /<svg data-icon="star" viewBox="0 0 20 20" aria-hidden="true">/, '收藏星也走图标模板');
  assert.match(read('clipboard-history.js'), /make\('favorite', '收藏', 'star', ' star'\)/, '行内收藏用 star 图标而不是文字 ★');
  assert.equal(read('clipboard-history.js').includes("'★'"), false, '不再写文字星');
  for (const id of ['settingsClose', 'panelClose', 'textClose', 'stashClose', 'favGroupClose', 'confirmClose']) {
    assert.match(clipHtml, new RegExp('class="clip-modal-close" id="' + id + '"[^>]*><svg'), id + ' 关闭按钮是线性叉图标');
  }
  assert.match(clipHtml, /id="prev" aria-label="上一页"><svg[^>]*><path d="M12 4\.5 6\.5 10 12 15\.5"\/><\/svg>/, '翻页用线性箭头');
  const ui = strip(read('ui.css'));
  assert.match(ui, /:where\(\[data-ui\]\) svg \{ fill: none; stroke: currentColor; stroke-width: var\(--ui-stroke\)/, 'svg 基线只在接入作用域里');
  for (const file of ['clipboard-history.css', 'stash-bar.css', 'stash-preview.css', 'stash-text-edit.css']) {
    const css = strip(read(file));
    const bareSvg = (css.match(/^svg\s*\{[^}]*\}/gm) || []).join(' ');
    assert.equal(/stroke|fill/.test(bareSvg), false, file + ' 不再自己重写 svg 基线（仅图标状态可填色）');
  }
  // 内容区只出现 img/文本：剪贴板与一摞都不往缩略图容器里塞 svg。
  const clipJs = read('clipboard-history.js');
  assert.match(clipJs, /createElement\('img'\)/, '缩略图是 img');
  assert.equal(/createElementNS/.test(clipJs), false, '不手工造内容 svg');
});
