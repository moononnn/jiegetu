'use strict';
// 设置页 DOM 契约：逻辑作者（shot-control.js）与主进程依赖的 id/文本/结构必须唯一且齐全。
// 只读 HTML/CSS 文本，不启动 Electron；对应的深色规则见 theme-style.test.cjs。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const renderer = path.join(__dirname, '..', 'renderer');
const read = name => fs.readFileSync(path.join(renderer, name), 'utf8');
const html = read('index.html');
const css = read('style.css');
const theme = read('theme.css');

const ids = [...html.matchAll(/\sid="([^"]+)"/g)].map(m => m[1]);
const idCount = id => ids.filter(id => id === idCount.id).length;
void idCount;

test('所有被脚本/主进程引用的 id 都在且只出现一次', () => {
  const required = ['titlebar', 'window-minimize', 'window-maximize', 'window-close',
    'home', 'settings', 'help', 'settings-label', 'help-label', 'page-content',
    'take', 'retry', 'hotkey-badge', 'desktop-help',
    'hotkey-display', 'hotkey-button', 'hotkey-help', 'hotkey-editor', 'hotkey-capture', 'hotkey-save', 'hotkey-cancel',
    'auto-launch', 'theme-group', 'save-folder', 'choose-folder', 'open-directory',
    'clipboard-folder', 'choose-clipboard-folder', 'open-clipboard-folder', 'reset-clipboard-folder',
    'shot-status', 'open-last'];
  for (const id of required) {
    assert.equal(ids.filter(value => value === id).length, 1, `#${id} 必须恰好出现一次`);
  }
  const dup = ids.filter((id, index) => ids.indexOf(id) !== index);
  assert.deepEqual(dup, [], '不能有重复 id：' + dup.join(','));
});

test('快捷键区：键帽显示当前值，按钮只负责“更改”，编辑器默认收起', () => {
  const display = html.match(/<kbd id="hotkey-display"[^>]*>([^<]*)<\/kbd>/);
  assert.ok(display, '缺少 #hotkey-display 键帽');
  assert.equal(display[1].trim(), 'F1', '键帽初始文本应为当前值 F1');
  const button = html.match(/<button id="hotkey-button"[^>]*>([^<]*)<\/button>/);
  assert.ok(button, '缺少 #hotkey-button');
  assert.equal(button[1].trim(), '更改', '#hotkey-button 只当“更改”按钮，不再显示快捷键');
  assert.match(html, /<button id="hotkey-button"[^>]*aria-describedby="hotkey-help"/);
  const editor = html.match(/<div id="hotkey-editor"[^>]*>/);
  assert.ok(editor, '缺少 #hotkey-editor');
  assert.match(editor[0], /\shidden(\s|>)/, '#hotkey-editor 默认必须 hidden');
  const capture = html.match(/<button id="hotkey-capture"[^>]*>([^<]*)<\/button>/);
  assert.ok(capture, '缺少 #hotkey-capture');
  assert.match(html, /<button id="hotkey-capture"[^>]*type="button"/);
  assert.match(html, /<button id="hotkey-capture"[^>]*aria-label="[^"]+"/);
  assert.match(html, /<button id="hotkey-capture"[^>]*aria-describedby="hotkey-help"/);
  assert.equal(capture[1].trim(), '按下新的组合键');
  const save = html.match(/<button id="hotkey-save"[^>]*>([^<]*)<\/button>/);
  assert.ok(save, '缺少 #hotkey-save');
  assert.match(html, /<button id="hotkey-save"[^>]*\sdisabled(\s|>)/, '保存快捷键初始应 disabled');
  assert.match(html, /<button id="hotkey-save"[^>]*type="button"/);
  assert.equal(save[1].trim(), '保存快捷键');
  const cancel = html.match(/<button id="hotkey-cancel"[^>]*>([^<]*)<\/button>/);
  assert.ok(cancel, '缺少 #hotkey-cancel');
  assert.equal(cancel[1].trim(), '取消');
  assert.match(html, /id="hotkey-help"[^>]*role="status"/);
  assert.match(html, /id="hotkey-help"[^>]*aria-live="polite"/);
  assert.match(html, /<span id="hotkey-badge"[^>]*>/, '缺少 #hotkey-badge 注册状态');
});

test('左窄导航 + 右内容：nav [data-section] 互斥、aria-controls 指向真实分区', () => {
  const navs = [...html.matchAll(/<button[^>]*class="nav-item"[^>]*data-section="(\w+)"[^>]*>/g)];
  assert.deepEqual(navs.map(m => m[1]), ['settings', 'help']);
  assert.match(navs[0][0], /aria-current="page"/);
  assert.doesNotMatch(navs[1][0], /aria-current=/);
  assert.match(navs[0][0], /aria-controls="home settings"/);
  assert.match(navs[1][0], /aria-controls="help"/);
  assert.match(css, /\.app-main\s*\{[^}]*grid-template-columns:\s*148px/, '左栏基准 148px');
  assert.match(css, /@media \(max-width: 680px\)[\s\S]*?grid-template-columns:\s*132px/);
  assert.match(css, /@media \(max-width: 600px\)[\s\S]*?grid-template-columns:\s*128px/, '窄窗 128px');
  assert.match(css, /\.page-scroll\s*\{[^}]*overflow:\s*auto/);
});

test('设置分组：快捷键 / 使用偏好 / 保存位置 / 剪贴板历史位置 / 版本与反馈', () => {
  const settings = html.slice(html.indexOf('id="settings"'), html.indexOf('id="help"'));
  for (const title of ['快捷键', '使用偏好', '保存位置', '剪贴板历史位置', '版本与反馈']) {
    assert.ok(settings.includes(`class="group-title">${title}<`), '缺少分组标题：' + title);
  }
  assert.equal((settings.match(/class="group"/g) || []).length, 5, '恰好五组，线性分隔');
  const themes = [...settings.matchAll(/data-theme-source="(\w+)"[^>]*aria-pressed="(\w+)"/g)];
  assert.deepEqual(themes.map(m => m[1]), ['system', 'light', 'dark']);
  assert.equal(themes.filter(m => m[2] === 'true').length, 1, '主题三段必须恰好一个选中');
  assert.match(settings, /id="auto-launch"[^>]*class="switch"[^>]*role="switch"/);
  assert.match(settings, /id="save-folder"[^>]*class="folder-path"/, '保存目录独占一行且可省略');
  assert.match(settings, /id="clipboard-folder"[^>]*class="folder-path"/, '剪贴板历史目录独占一行且可省略');
  assert.match(settings, /<strong>喜欢截个图<\/strong><span>去 GitHub 点颗星，或看看源码和更新<\/span>/, '点星入口文案');
  assert.match(settings, /<button id="open-repo" type="button" class="ghost">点颗星<\/button>/, '点星按钮');
  assert.match(css, /\.folder-path\s*\{[^}]*text-overflow:\s*ellipsis/);
});

test('点颗星入口：按钮接到 shot.openRepo，preload 桥暴露 openRepo', () => {
  const control = read('shot-control.js');
  assert.match(control, /querySelector\('#open-repo'\)/, 'shot-control 要拿到按钮');
  assert.match(control, /openRepo\.onclick = \(\) => trackOp\(\(\) => window\.shot\.openRepo\(\)\)/, '点击要去开仓库页');
  const preload = fs.readFileSync(path.join(__dirname, '..', 'goapp', 'webpreload.js'), 'utf8');
  assert.match(preload, /openRepo: \(\) => call\('shot\.OpenRepo'\)/, 'preload 桥要暴露 shot.OpenRepo');
});

test('截图区去重标题与说明：只留主按钮和一句结果说明，帮助按场景涵盖右键/星标/跨屏与编辑稿', () => {
  const home = html.slice(html.indexOf('id="home"'), html.indexOf('id="settings"'));
  assert.equal(home.includes('<h2'), false, '不再重复开始截图标题');
  assert.equal(home.includes('按快捷键，或点击按钮框选。'), false, '不再重复点击按钮说明');
  assert.equal((home.match(/开始截图/g) || []).length, 1, '开始截图只在主按钮出现一次');
  assert.match(home, /id="desktop-help"[^>]*>框选后可编辑、复制，或继续接长图、录制 GIF。<\/p>/);
  assert.doesNotMatch(home, /跨屏|套娃|36M/, '顶部不再放长段说明');
  assert.match(home, /id="take"[^>]*class="primary"/, '开始截图仍是主按钮');
  assert.match(home, /id="hotkey-badge"[^>]*class="badge"/, '快捷键 badge 是状态');
  assert.equal(/capture-head|capture-copy/.test(html), false, '不留空的旧标题容器');
  const help = html.slice(html.indexOf('id="help"'));
  assert.match(help, /普通截图/, '普通截图场景');
  assert.match(help, /长截图/, '长截图场景');
  assert.match(help, /编辑稿/, '编辑稿场景');
  assert.match(help, /跨屏选区只做普通截图/, '跨屏限制');
  assert.match(help, /右键清框、再右键退出.*Esc 直接退出/, '普通选区右键与 Esc 差异');
  assert.match(help, /右键星标先收藏再退出，不复制（长图需确认）/, '星标右键（编辑稿不能点收藏，不写成会再确认）');
  assert.doesNotMatch(help, /长图与编辑稿会再确认/);
  assert.match(help, /结果页右键缩略图或空白会重新框选：已收藏的直接重框，没收藏的先问保留还是放弃/, '长图右键重框差异');
  assert.match(help, /重框沿用本轮开始的画面，要重截当前屏用 Esc 退出后再截/, '重框沿用本轮冻结画面并说明重截方式');
  assert.match(help, /编辑稿仍保留「重新框选」按钮，右键或 Esc 会先确认是否丢弃/, '编辑稿右键与重框差异');
  assert.match(help, /截取或编辑特别大的区域时，可能无法处理；遇到提示请缩小选区后重试。/, '大图限制提醒保留');
  assert.doesNotMatch(help, /36M|16M|3600\s*万|1600\s*万|像素上限|按整屏采集/, '帮助页不再展示像素限额参数');
  assert.match(help, /左键托盘打开设置窗口，右键打开快捷菜单（设置、帮助都在）/, '托盘入口');
  assert.match(help, /「更改」后按新组合键再点「保存快捷键」/, '改键说明');
  assert.match(help, /关闭设置窗口只会回到托盘/);
  assert.ok((help.match(/<section class="help-section"/g) || []).length === 4, '按四个场景分节，不堆长段');
});

test('底部状态常驻单行，普通设置页不再有开发探针与原始日志入口', () => {
  assert.doesNotMatch(html, /<p id="shot-status"[^>]*\shidden/, '#shot-status 不能被隐藏');
  assert.match(css, /#shot-status\s*\{[^}]*text-overflow:\s*ellipsis/);
  assert.match(css, /#shot-status\s*\{[^}]*white-space:\s*nowrap/);
  // 故障排查只留可操作指引：快捷键重试 + 重新截图/查看结果。
  assert.match(html, /<details id="troubleshooting">/);
  assert.match(html, /重试注册/);
  assert.match(html, /重新截一次/);
  assert.match(html, /<button id="open-last"[^>]*>打开最近截图<\/button>/);
  // 开发探针与原始日志入口不再出现。
  for (const id of ['diagnostic-open', 'diagnostic-status', 'displays', 'start', 'status', 'result', 'screen', 'sample']) {
    assert.equal(html.includes(`id="${id}"`), false, '普通设置页不应再有：' + id);
  }
  assert.doesNotMatch(html, /捕获链路验证|开发检查|绿色底图|粉色色块|在哪块屏幕验证/);
  assert.doesNotMatch(html, /打开最近后台记录|后台排查记录/);
  assert.doesNotMatch(html, /probe\.js/);
});

test('通用按钮的排除条件不抬高优先级，主按钮与录入框可覆盖基础配色', () => {
  assert.match(css, /button:where\(:not\(\.switch\):not\(\.window-button\):not\(\.nav-item\):not\(#theme-group button\)\)/);
  assert.doesNotMatch(css, /button:not\(\.switch\):not\(\.window-button\):not\(\.nav-item\):not\(#theme-group button\)/);
});

test('样式只落在控制页：深色页内造型走 body:has(> #titlebar)，共享令牌走 body[data-ui]', () => {
  assert.match(html, /<body class="settings-page" data-ui="settings">/);
  assert.equal((html.match(/class="app-icon"/g) || []).length, 1, '应用图标仍复用现有资源');
  assert.match(theme, /body:has\(> #titlebar\) \.titlebar\{background:#21382d\}/);
  // 键帽/选中/主按钮不再逐条硬写深色颜色，而是跟着共享 --ui-* 镜像换值。
  assert.doesNotMatch(theme, /body:has\(> #titlebar\) \.keycap\{/, '键帽深色由 --ui-* 令牌接管');
  assert.match(css, /--font-code: var\(--ui-font-mono\)/);
  assert.match(css, /\.keycap\s*\{[^}]*border-radius: var\(--ui-r-3\)/, '键帽用 8px 层级圆角');
  assert.doesNotMatch(css, /img\s*\{[^}]*filter|canvas\s*\{[^}]*filter/, '控制页不给图片/画布加滤镜');
  const scripts = [...html.matchAll(/<script[^>]*src="([^"]+)"/g)].map(m => m[1]);
  assert.deepEqual(scripts, ['tooltip.js', 'shot-control.js'], '普通设置页只留气泡脚本与自己的控制脚本，不加载开发探针');
});

test('一摞开关：使用偏好里有独立开关，默认开', () => {
  assert.match(html, /id="stash-enabled"[^>]*class="switch"[^>]*role="switch"[^>]*aria-checked="true"[^>]*aria-label="一摞"/);
});

test('改键行：左动作名、右键帽+更改对齐；纯录入规则默认收起，拖动说明常驻', () => {
  // 结构：动作名在左，键帽与更改包在 .hotkey-control 里靠右，三行同构才能对齐。
  assert.match(html, /<div class="hotkey-row">\s*<span class="hotkey-name">截图快捷键<\/span>\s*<span class="hotkey-control"><kbd id="hotkey-display" class="keycap">F1<\/kbd><button id="hotkey-button"/);
  assert.match(html, /<div class="hotkey-row">\s*<span class="hotkey-name">打开剪贴板历史的快捷键<\/span>\s*<span class="hotkey-control"><kbd id="clip-hotkey-display" class="keycap">Ctrl \+ Alt \+ V<\/kbd><button id="clip-hotkey-button"/);
  assert.match(html, /<div class="hotkey-row">\s*<span class="hotkey-name">便签墙呼出键 <small>按住它再拖鼠标<\/small><\/span>\s*<span class="hotkey-control"><kbd id="wall-hotkey-display" class="keycap">Ctrl<\/kbd><button id="wall-hotkey-button"/, '便签墙保留按住拖动说明');
  // 提示：截图/剪贴板的纯录入规则默认带 rule-only；便签墙的拖动说明不能收起。
  assert.match(html, /<p id="hotkey-help" class="caption hotkey-help rule-only" role="status" aria-live="polite">功能键可单用/);
  assert.match(html, /<p id="clip-hotkey-help" class="caption hotkey-help rule-only" role="status" aria-live="polite">剪贴板快捷键必须带/);
  assert.match(html, /<p id="wall-hotkey-help" class="caption hotkey-help" role="status" aria-live="polite">按住这个键再拖鼠标/);
  assert.doesNotMatch(html, /id="wall-hotkey-help"[^>]*rule-only/, '便签墙拖动说明常驻');
  // 样式：靠右对齐、键帽同宽可折行、规则态默认不占位。
  assert.match(css, /\.hotkey-name \{[^}]*flex: 1 1 auto/);
  assert.match(css, /\.hotkey-control \{[^}]*justify-content: flex-end[^}]*margin-left: auto/);
  assert.match(css, /\.hotkey-control \.keycap \{[^}]*min-width: 136px[^}]*max-width: 100%[^}]*white-space: normal/, '键帽同宽且长组合键不被裁切');
  assert.match(css, /\.hotkey-help\.rule-only \{ display: none; \}/);
  // 脚本：三态写入时切换 rule-only，恢复默认文案时传 true（纯规则）。
  const script = read('shot-control.js');
  assert.match(script, /hotkeyHelp\.classList\.toggle\('rule-only', ruleOnly === true\)/);
  assert.match(script, /clipHotkeyHelp\.classList\.toggle\('rule-only', ruleOnly === true\)/);
  for (const call of ['setHelp(DEFAULT_HELP, false, true)', 'clipSetHelp(CLIP_DEFAULT_HELP, false, true)']) {
    assert.ok(script.includes(call), `恢复默认规则时要标成 rule-only：${call}`);
  }
  assert.doesNotMatch(script, /setWallHelp\([^)]*rule-only/, '便签墙说明不用 rule-only');
});
