'use strict';
// 设计系统与文案精简回归：不改运行行为，守住重复教学/错误承诺不再回来、风险与关键操作仍在、欢迎页动态仍工作。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const RENDERER = path.join(__dirname, '..', 'renderer');
const read = name => fs.readFileSync(path.join(RENDERER, name), 'utf8');
const tick = () => new Promise(resolve => setImmediate(resolve));

function welcomeHarness(state) {
  const elements = new Map();
  const node = id => {
    if (!elements.has(id)) {
      const listeners = new Map();
      elements.set(id, {
        id, hidden: false, disabled: false, textContent: '', focused: false, attrs: {}, listeners,
        setAttribute(name, value) { this.attrs[name] = String(value); },
        getAttribute(name) { return this.attrs[name] ?? null; },
        addEventListener(type, fn) { listeners.set(type, fn); },
        click() { listeners.get('click')?.(); },
        focus() { this.focused = true; }
      });
    }
    return elements.get(id);
  };
  const applied = [];
  let skipped = 0;
  const window = {
    welcome: {
      state: async () => state,
      apply: async payload => { applied.push(payload); },
      skip: () => { skipped += 1; }
    }
  };
  const document = { getElementById: node };
  vm.runInNewContext(read('welcome.js'), { window, document, Promise, String, Boolean });
  return { elements, node, applied, skipped: () => skipped };
}

test('欢迎页去掉错误承诺与重复教学，两个开关与开始/关闭仍动态工作', async () => {
  const html = read('welcome.html');
  assert.doesNotMatch(html, /两个都能在设置页里随时改/, '不再承诺设置页能改所有选项');
  assert.doesNotMatch(html, /开始之前，还有两件小事/);
  assert.match(html, /按 <kbd>F1<\/kbd> 框选就能截图。/);
  assert.equal(html.includes('class="hint"'), false, '不留空的教学提示段落');
  assert.match(html, /id="desktop"[^>]*role="switch"/);
  assert.match(html, /id="autolaunch"[^>]*role="switch"/);
  assert.match(html, /id="done"[^>]*>就这样开始</);

  const h = welcomeHarness({ portable: false, autoLaunch: false, desktopShortcut: true });
  await tick(); await tick();
  assert.equal(h.node('desktop').getAttribute('aria-checked'), 'true', '读回桌面图标状态');
  assert.equal(h.node('autolaunch').getAttribute('aria-checked'), 'false', '读回开机自启状态');
  assert.equal(h.node('row-desktop').hidden, false);
  h.node('desktop').click();
  h.node('autolaunch').click();
  assert.equal(h.node('desktop').getAttribute('aria-checked'), 'false');
  assert.equal(h.node('autolaunch').getAttribute('aria-checked'), 'true');
  h.node('done').click();
  await tick();
  assert.deepEqual(JSON.parse(JSON.stringify(h.applied)), [{ desktopShortcut: false, autoLaunch: true }], '保存选择不变');
  assert.equal(h.node('done').disabled, true);
  h.node('close').click();
  assert.equal(h.skipped(), 1, '关闭仍跳过引导');

  const portable = welcomeHarness({ portable: true, autoLaunch: true, desktopShortcut: true });
  await tick(); await tick();
  assert.equal(portable.node('row-desktop').hidden, true, '便携版仍隐藏桌面图标行');
  portable.node('done').click();
  await tick();
  assert.deepEqual(JSON.parse(JSON.stringify(portable.applied)), [{ desktopShortcut: false, autoLaunch: true }], '便携版仍不建桌面图标');
});

test('录制/编辑状态不堆操作教学，风险、确认与拖动缩放保留', () => {
  const gifJs = read('gif-recorder.js');
  const gifHtml = read('gif-recorder.html');
  assert.doesNotMatch(gifJs, /点「开始」开录|点「停止」或 Esc 结束|正在准备录制，请稍候/);
  assert.match(gifHtml, /id="gif-close-confirm"/);
  assert.match(gifHtml, /关闭后，这段尚未保存的 GIF 会丢失。/);
  assert.match(gifHtml, /title="接收软件需支持文件粘贴"/, '文件粘贴风险不挪走');
  assert.equal(/ge-caption|拖时间轴定位|在播放头处落刀/.test(read('gif-editor.js')), false, '去掉常驻操作教学');
  assert.equal(/#gif-editor \.ge-caption/.test(read('gif-editor.css')), false);

  const indicatorHtml = read('video-indicator.html');
  const indicatorJs = read('video-indicator.js');
  assert.doesNotMatch(indicatorHtml, /点击开始录制/);
  assert.doesNotMatch(indicatorJs, /选好声音再开始/);
  assert.match(indicatorHtml, /id="audio-system"[\s\S]*id="audio-mic"/, '音源选择保留');
  const videoHtml = read('video-editor.html');
  const videoJs = read('video-editor.mjs');
  assert.doesNotMatch(videoJs, /拖动轨道定位；点「裁剪」/, '初始不再常驻教学');
  assert.match(videoHtml, /id="rail"[\s\S]*role="slider"/, '时间轴定位/拖动保留');
  assert.match(videoHtml, /id="handle-start"[^>]*role="slider"[\s\S]*id="handle-end"[^>]*role="slider"/, '两端书立拖动保留');
  assert.match(videoHtml, /关闭后，尚未保存的录像和剪辑会丢失。/, '关闭确认保留');
});

test('图片编辑与一摞精简重复教学，保留缩放/退出确认、编辑与清空提示、托盘设置帮助入口', () => {
  const win = read('image-editor-window.js');
  const editor = read('image-editor.js');
  const editorHtml = read('image-editor-window.html');
  assert.doesNotMatch(win, /保存各条批注后点「复制」|滚轮查看、Ctrl＋滚轮缩放；要标注/);
  assert.match(win, /「保存 \/ 另存」只写文件；「存回一摞」才更新这一摞。/, '一摞编辑的文件/一摞区别保留');
  assert.match(win, /批注会附在图片下方/, '复制成图附带批注的后果保留');
  assert.match(editorHtml, /exit-confirmation\.js/, '退出确认仍在');
  assert.match(editor, /data-action="zoom-in"[\s\S]*data-action="fit"[\s\S]*data-action="actual"/, '缩放/适应控件保留');
  assert.match(editor, /addEventListener\('wheel'/, '滚轮缩放保留');
  assert.match(editor, /pointerdown|addEventListener\('pointerdown'/, '拖动画面保留');

  const stashHtml = read('stash-bar.html');
  const stashCss = read('stash-bar.css');
  assert.equal(stashHtml.includes('id="hint"'), false, '去掉重复的 Ctrl+V 教学行');
  assert.doesNotMatch(stashHtml, /再按一次 Ctrl\+V/);
  assert.equal(/#hint/.test(stashCss), false, '不留空提示样式');
  assert.match(stashHtml, /id="paste"[\s\S]*id="latest"[\s\S]*id="cancel"/, '三个操作按钮保留');
  assert.match(stashHtml, /清空这一摞；已经记进剪贴板历史的还在/, '清空范围提示保留');
  assert.match(stashHtml, /清掉这一摞并把 Ctrl\+V 还回去/, '先别攒了的后果保留');

  const tray = read('tray-menu.html');
  assert.match(tray, /data-action="settings"[\s\S]*>[\s\S]*?<span class="label">设置<\/span>/);
  assert.match(tray, /data-action="help"[\s\S]*<span class="label">使用帮助<\/span>/);
});

test('设置页去重与帮助场景、纸面墨绿/深色规则仍合契约', () => {
  const index = read('index.html');
  assert.equal(index.includes('id="capture-label"'), false);
  assert.equal((index.slice(index.indexOf('id="home"'), index.indexOf('id="settings"')).match(/开始截图/g) || []).length, 1);
  assert.match(index, /<h3 id="single-help-label">普通截图<\/h3>/);
  assert.match(index, /<h3 id="long-help-label">长截图<\/h3>/);
  assert.match(index, /<h3 id="editor-help-label">编辑稿<\/h3>/);
  assert.match(index, /右键星标先收藏再退出，不复制（长图需确认）/);
  assert.doesNotMatch(index, /长图与编辑稿会再确认/);
  assert.match(index, /重框沿用本轮开始的画面，要重截当前屏用 Esc 退出后再截/);
  const ui = read('ui.css');
  assert.match(ui, /--ui-paper: #fbf8f2/, '共享令牌：奶白纸面');
  assert.match(ui, /--ui-ink: #2f3a34/, '共享令牌：墨绿字');
  assert.match(ui, /--ui-mint: #4f8f77/);
  assert.match(ui, /--ui-selected: linear-gradient\(180deg, #eaf5ef 0%, #ddeee5 100%\)/, '共享令牌：薄荷选中');
  const style = read('style.css');
  assert.match(style, /--paper: var\(--ui-paper\)/, '设置页变量指向共享令牌');
  assert.match(style, /--ink: var\(--ui-ink\)/);
  assert.match(style, /--mint: var\(--ui-mint\)/);
  const theme = read('theme.css');
  assert.match(theme, /@media \(prefers-color-scheme: dark\)/);
  assert.match(theme, /\.exit-confirm-panel\{[^}]*background:#202f29/);
  assert.match(theme, /body:has\(> #text-editor\)/);
});
