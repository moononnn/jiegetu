'use strict';
// 快捷面板：九格清单、顺序、发给话盘的那份 json，以及图片必须落地成真文件。
const { test } = require('node:test');
const assert = require('node:assert/strict');
const os = require('node:os');
const fs = require('node:fs');
const path = require('node:path');
const zlib = require('node:zlib');
const { createStoreCore, PANEL_FILE, PANEL_DIR } = require('../main/clipboard-store-worker.cjs');
const model = require('../core/clipboard-model.cjs');

const textBytes = value => Buffer.concat([Buffer.from(value, 'utf16le'), Buffer.from([0, 0])]);
const roots = [];
function tempRoot() {
  const root = path.join(os.tmpdir(), `cg-panel-${process.pid}-${Date.now()}-${Math.random().toString(16).slice(2)}`);
  roots.push(root);
  return root;
}
process.on('exit', () => { for (const root of roots) { try { fs.rmSync(root, { recursive: true, force: true }); } catch {} } });

function crc32(buffer) {
  let crc = 0xffffffff;
  for (const byte of buffer) {
    crc ^= byte;
    for (let i = 0; i < 8; i++) crc = (crc >>> 1) ^ (0xedb88320 & -(crc & 1));
  }
  return (crc ^ 0xffffffff) >>> 0;
}
function pngBytes(width, height, rgb = [12, 34, 56]) {
  const chunk = (type, data) => {
    const body = Buffer.concat([Buffer.from(type, 'ascii'), data]);
    const length = Buffer.alloc(4); length.writeUInt32BE(data.length, 0);
    const tail = Buffer.alloc(4); tail.writeUInt32BE(crc32(body), 0);
    return Buffer.concat([length, body, tail]);
  };
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0); ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; ihdr[9] = 2;
  const rows = [];
  for (let y = 0; y < height; y++) {
    const row = Buffer.alloc(1 + width * 3);
    for (let x = 0; x < width; x++) { row[1 + x * 3] = rgb[0]; row[2 + x * 3] = rgb[1]; row[3 + x * 3] = rgb[2]; }
    rows.push(row);
  }
  return Buffer.concat([Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]),
    chunk('IHDR', ihdr), chunk('IDAT', zlib.deflateSync(Buffer.concat(rows))), chunk('IEND', Buffer.alloc(0))]);
}

function readPanel(root) {
  return JSON.parse(fs.readFileSync(path.join(root, PANEL_FILE), 'utf8'));
}

function withCore(fn) {
  const root = tempRoot();
  const core = createStoreCore({ root });
  try { return fn(core, root); } finally { core.close(); }
}

test('直接导入图片：指定空格、原图入库、清单保留洞位', () => {
  withCore((core, root) => {
    const png = pngBytes(4, 3);
    const result = core.createPanelImage(png, 8);
    assert.equal(result.row.kind, 'image');
    assert.equal(result.row.panelOrder, 8);
    assert.equal(result.row.source, '便签墙');
    assert.equal(core.createPanelImage(png, 8).row.id, result.row.id);
    core.exportPanel();
    const { slots } = readPanel(root);
    assert.equal(slots[0].kind, 'empty');
    assert.equal(slots[7].kind, 'image');
    assert.deepEqual(fs.readFileSync(slots[7].file), png);
  });
});

test('直接导入图片：已有内容不覆盖、重复图不搬家、坏图不入库', () => {
  withCore(core => {
    const png = pngBytes(4, 3);
    const existing = core.createPanelImage(png, 2).row;
    const invalid = Buffer.from(png);
    invalid[0] = 0;
    assert.throws(() => core.createPanelImage(pngBytes(5, 4), 2), /已经有内容/);
    assert.throws(() => core.createPanelImage(png, 3), /已经贴在第 2 格/);
    assert.throws(() => core.createPanelImage(invalid, 3), /图片格式无效/);
    assert.throws(() => core.createPanelImage(png, 10), /格位无效/);
    assert.deepEqual(core.panelRows().map(row => [row.id, row.panelOrder]), [[existing.id, 2]]);
    assert.equal(core.list().total, 1);
  });
});

test('放进面板：写一份完整的清单文件，文字给全文而不是预览', () => {
  withCore((core, root) => {
    const long = '把这段发出去'.repeat(20);
    const { id } = core.addEntry({ entries: [{ key: 'text', bytes: textBytes(long) }], source: 'notepad' });
    const result = core.setPanel(id, true);
    assert.equal(result.changed, true);
    assert.equal(result.row.panelOrder, 1);

    const exported = core.exportPanel();
    assert.equal(exported.count, 1);
    const panel = readPanel(root);
    assert.equal(panel.version, model.PANEL_VERSION);
    assert.equal(panel.slots.length, 1);
    assert.deepEqual(panel.slots[0], { id, kind: 'text', text: long });
  });
});

test('九格满了就不让再放，取消一条后才能补进来', () => {
  withCore(core => {
    const ids = [];
    for (let i = 0; i < model.PANEL_MAX; i++) {
      ids.push(core.addEntry({ entries: [{ key: 'text', bytes: textBytes(`第 ${i} 句`) }] }).id);
    }
    for (const id of ids) core.setPanel(id, true);
    assert.equal(core.panelCount(), model.PANEL_MAX);

    const extra = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('第十句') }] }).id;
    assert.throws(() => core.setPanel(extra, true), /便签墙只有 9 格/);

    core.setPanel(ids[3], false);
    assert.equal(core.panelCount(), model.PANEL_MAX - 1);
    assert.doesNotThrow(() => core.setPanel(extra, true));
    // 序号必须还是 1..9 连续的，不因为中间空了一条就越拖越大。
    const orders = core.panelRows().map(row => row.panelOrder);
    assert.deepEqual(orders, [1, 2, 3, 4, 5, 6, 7, 8, 9]);
  });
});

test('太长的文字放不上面板：宁可拒绝，不留半句', () => {
  withCore(core => {
    const { id } = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('长'.repeat(model.PANEL_TEXT_MAX + 1)) }] });
    assert.throws(() => core.setPanel(id, true), /500 字以内/);
    assert.equal(core.panelCount(), 0);
  });
});

test('多文件条目进不了面板；单张 gif 也要存副本，原文件挪走也能用', () => {
  withCore((core, root) => {
    const gif = path.join(root, 'anim.gif');
    fs.writeFileSync(gif, Buffer.from('GIF89a\x01\x00\x01\x00\x00\x00\x00;', 'binary'));
    const multi = core.addEntry({ entries: [{ key: 'files', paths: [gif, path.join(root, 'b.txt')] }] });
    assert.throws(() => core.setPanel(multi.id, true), /文件列表贴不上便签墙/);

    const single = core.addEntry({ entries: [{ key: 'files', paths: [gif] }] });
    core.setPanel(single.id, true);
    core.exportPanel();
    const slot = readPanel(root).slots.find(item => item.id === single.id);
    assert.equal(slot.kind, 'image');
    assert.match(slot.file, /panel-\d+-[0-9a-f]{12}\.gif$/);
    assert.notEqual(slot.file, gif, '不能直接指原文件，那样原文件一挪就点不开');
    const copied = fs.readFileSync(slot.file);
    assert.ok(copied.equals(fs.readFileSync(gif)), '副本内容要和原文件一样');

    // 原文件被搬走后，面板那一格仍然能打开。
    fs.unlinkSync(gif);
    assert.ok(fs.existsSync(slot.file));
    core.exportPanel();
    assert.ok(fs.existsSync(readPanel(root).slots.find(item => item.id === single.id).file));
  });
});

test('剪贴板图片：面板目录里必须有真能打开的 png，内容与原件一致', () => {
  withCore((core, root) => {
    const png = pngBytes(6, 4);
    const { id } = core.addEntry({ entries: [{ key: 'png', bytes: png }] });
    core.setPanel(id, true);
    core.exportPanel();

    const panel = readPanel(root);
    const slot = panel.slots[0];
    assert.equal(slot.kind, 'image');
    assert.match(slot.file, /panel-\d+-[0-9a-f]{12}\.png$/);
    assert.ok(fs.existsSync(slot.file), '清单里给的路径必须真的存在');
    assert.ok(fs.readFileSync(slot.file).equals(png));
    assert.equal(path.basename(path.dirname(slot.file)), PANEL_DIR);
  });
});

test('拖拽排序：清单顺序跟着变，位置从 1 排到底', () => {
  withCore((core, root) => {
    const ids = ['甲', '乙', '丙'].map(text => core.addEntry({ entries: [{ key: 'text', bytes: textBytes(text) }] }).id);
    for (const id of ids) core.setPanel(id, true);
    core.applyLayout([{ id: ids[2], order: 1 }, { id: ids[0], order: 2 }, { id: ids[1], order: 3 }]);
    core.exportPanel();

    const panel = readPanel(root);
    assert.deepEqual(panel.slots.map(slot => slot.id), [ids[2], ids[0], ids[1]]);
    assert.deepEqual(panel.slots.map(slot => slot.text), ['丙', '甲', '乙']);
    assert.deepEqual(core.panelRows().map(row => row.panelOrder), [1, 2, 3]);
  });
});

// 自由排布：可以拖到任意一格，中间空着就空着，不许帮她挤紧。
test('拖到空位：位置保留，空位在清单里占一格', () => {
  withCore((core, root) => {
    const a = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('甲') }] }).id;
    const b = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('乙') }] }).id;
    core.setPanel(a, true);
    core.setPanel(b, true);
    core.applyLayout([{ id: a, order: 1 }, { id: b, order: 5 }]);
    const exported = core.exportPanel();
    assert.equal(exported.count, 2, '实占两格');

    const panel = readPanel(root);
    assert.equal(panel.slots.length, 5, '清单长度到最后一个占位');
    assert.deepEqual(panel.slots.map(slot => slot.kind), ['text', 'empty', 'empty', 'empty', 'text']);
    assert.equal(panel.slots[4].text, '乙');
    assert.deepEqual(core.panelRows().map(row => row.panelOrder), [1, 5]);
  });
});

test('布局里有重复格位或越界就整批拒绝', () => {
  withCore(core => {
    const a = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('一条') }] }).id;
    const b = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('两条') }] }).id;
    core.setPanel(a, true);
    core.setPanel(b, true);
    assert.throws(() => core.applyLayout([{ id: a, order: 1 }, { id: b, order: 1 }]), /布局无效/);
    assert.throws(() => core.applyLayout([{ id: a, order: 10 }]), /布局无效/);
    assert.deepEqual(core.panelRows().map(row => row.id), [a, b]);
  });
});

// 拿下来只清自己那一格，后面不递补：墙上的位置是她自己摆的，不能被无端挪动。
test('拿下来不凑紧，其他格位保持原样', () => {
  withCore(core => {
    const a = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('甲') }] }).id;
    const b = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('乙') }] }).id;
    const c = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('丙') }] }).id;
    for (const id of [a, b, c]) core.setPanel(id, true);
    core.setPanel(b, false);
    assert.deepEqual(core.panelRows().map(row => row.panelOrder), [1, 3]);
  });
});

test('删掉面板里的那条：清单少一格，图也一并清走', () => {
  withCore((core, root) => {
    const text = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('留下') }] }).id;
    const image = core.addEntry({ entries: [{ key: 'png', bytes: pngBytes(4, 4) }] }).id;
    core.setPanel(text, true);
    core.setPanel(image, true);
    core.exportPanel();
    const panelDir = path.join(root, PANEL_DIR);
    const before = fs.readdirSync(panelDir);
    assert.equal(before.length, 1);

    core.removeHistory(image);
    core.exportPanel();
    assert.deepEqual(readPanel(root).slots.map(slot => slot.id), [text]);
    assert.deepEqual(fs.readdirSync(panelDir), [], '不再被引用的面板图要清掉');
  });
});

test('面板空着就把清单撜了，让话盘退回自己的常用语', () => {
  withCore((core, root) => {
    const file = path.join(root, PANEL_FILE);
    const { id } = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('先放进来') }] });
    core.setPanel(id, true);
    core.exportPanel();
    assert.ok(fs.existsSync(file), '有内容时清单必须在');

    core.setPanel(id, false);
    const exported = core.exportPanel();
    assert.equal(exported.count, 0);
    assert.equal(exported.file, null);
    assert.equal(fs.existsSync(file), false, '空面板不写空清单');
  });
});

test('改文字后重新导出：面板里那格跟着变', () => {
  withCore((core, root) => {
    const { id } = core.addEntry({ entries: [{ key: 'text', bytes: textBytes('旧句子') }] });
    core.setPanel(id, true);
    core.setText(id, '新句子');
    core.exportPanel();
    assert.equal(readPanel(root).slots[0].text, '新句子');
  });
});

test('便签墙上直接写一句：存进历史、贴上墙，来源记便签墙', () => {
  withCore((core, root) => {
    const result = core.createPanelText('继续');
    assert.equal(result.changed, true);
    assert.equal(result.row.text, '继续');
    assert.equal(result.row.source, '便签墙');
    assert.equal(result.row.panelOrder, 1);
    core.exportPanel();
    assert.equal(readPanel(root).slots[0].text, '继续');
  });
});

// 写的话以前复制过、就在历史里，直接把那一条贴上去，不再堆一行重复内容。
test('写同一句两次不会变成两条记录', () => {
  withCore(core => {
    const first = core.createPanelText('继续');
    core.setPanel(first.row.id, false);
    const second = core.createPanelText('继续');
    assert.equal(second.duplicate, true);
    assert.equal(second.row.id, first.row.id);
    assert.equal(core.list({}).total, 1);
  });
});

test('空格子写空的或超过 500 字都拒绝，墙上不多出东西', () => {
  withCore(core => {
    assert.throws(() => core.createPanelText('   '), /写一句/);
    assert.throws(() => core.createPanelText('字'.repeat(model.PANEL_TEXT_MAX + 1)), /最多 500 字/);
    assert.equal(core.panelCount(), 0);
    assert.equal(core.list({}).total, 0);
  });
});

test('模型层的判定：面板只收正常文字和图片', () => {
  assert.equal(model.panelKindOf({ kind: 'text', text: '你好' }), 'text');
  assert.equal(model.panelKindOf({ kind: 'link', text: 'https://example.com' }), 'text');
  assert.equal(model.panelKindOf({ kind: 'image', text: '' }), 'image');
  assert.equal(model.panelKindOf({ kind: 'files', files: ['C:\\a.png'] }), 'image');
  assert.equal(model.panelKindOf({ kind: 'files', files: ['C:\\a.docx'] }), undefined);
  assert.equal(model.panelKindOf({ kind: 'text', text: '   ' }), undefined);
  assert.equal(model.panelKindOf({ kind: 'text', text: '字'.repeat(model.PANEL_TEXT_MAX + 1) }), undefined);
});