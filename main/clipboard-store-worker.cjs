/* 剪贴板私有存储：SQLite 与 blobs 的串行执行体，跑在独立 worker 线程里。
   renderer 永远不接触数据库；main 只通过异步客户端发窄请求。
   临时 pin 的权威 Map 必须留在这个 worker 里：清理、引用、配额都在同一条串行路径上检查。 */
'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { DatabaseSync } = require('node:sqlite');
const { randomUUID } = require('node:crypto');
const model = require('../core/clipboard-model.cjs');

const INLINE_LIMIT = 64 * 1024;
const DB_FILE = 'clipboard.sqlite';
const BLOB_DIR = 'blobs';
const PENDING_DIR = 'pending';
// 快捷面板：给话盘读的清单文件和它用到的图片。都放在本库目录下，不碰用户目录里的原件。
const PANEL_FILE = 'quick-panel.json';
const PANEL_DIR = 'panel-images';
// 文件条目也要存副本，所以单张得有个上限；九格里不会都是巨图，32MB 够用。
const PANEL_IMAGE_MAX_BYTES = 32 * 1024 * 1024;
const PANEL_COPY_EXTS = Object.freeze(['.png', '.jpg', '.jpeg', '.gif', '.bmp', '.webp', '.ico']);
// 面板目录里本模块自己的命名：只认这种格式才动手清。
const PANEL_FILE_NAME = /^panel-\d+-[0-9a-f]{12}\.(?:png|jpe?g|gif|bmp|webp|ico)$/;
// 从便签墙上直接写下来的句子，历史里显示这个来源。
const PANEL_SOURCE = '便签墙';

const SCHEMA = `
CREATE TABLE IF NOT EXISTS content (
  key TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  asset_hash TEXT,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS content_part (
  content_key TEXT NOT NULL,
  format TEXT NOT NULL,
  size INTEGER NOT NULL,
  inline_bytes BLOB,
  blob_key TEXT,
  paths TEXT,
  PRIMARY KEY (content_key, format)
);
CREATE TABLE IF NOT EXISTS blob (
  key TEXT PRIMARY KEY,
  size INTEGER NOT NULL,
  path TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  content_key TEXT NOT NULL,
  kind TEXT NOT NULL,
  asset_hash TEXT,
  source TEXT NOT NULL DEFAULT '',
  source_path TEXT NOT NULL DEFAULT '',
  text TEXT NOT NULL DEFAULT '',
  preview TEXT NOT NULL DEFAULT '',
  files TEXT NOT NULL DEFAULT '',
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  thumb_hash TEXT NOT NULL DEFAULT '',
  backup_hash TEXT NOT NULL DEFAULT '',
  panel_order INTEGER NOT NULL DEFAULT 0,
  note TEXT NOT NULL DEFAULT '',
  favorite INTEGER NOT NULL DEFAULT 0,
  pinned INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  last_used_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS history_recent ON history (pinned DESC, last_used_at DESC);
CREATE INDEX IF NOT EXISTS history_content ON history (content_key);
CREATE INDEX IF NOT EXISTS history_asset ON history (asset_hash);
CREATE TABLE IF NOT EXISTS tags (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE
);
CREATE TABLE IF NOT EXISTS history_tags (
  history_id INTEGER NOT NULL,
  tag_id INTEGER NOT NULL,
  PRIMARY KEY (history_id, tag_id)
);
CREATE TABLE IF NOT EXISTS groups (
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  revision INTEGER NOT NULL,
  document TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS group_assets (
  group_id TEXT NOT NULL,
  asset_hash TEXT NOT NULL,
  PRIMARY KEY (group_id, asset_hash)
);
`;

const fail = (message, code) => {
  const error = new Error(message);
  if (code) error.code = code;
  throw error;
};

function createStoreCore({ root, now = () => Date.now(), fsImpl = fs } = {}) {
  if (typeof root !== 'string' || !path.isAbsolute(root)) fail('剪贴板库目录必须为主进程私有绝对路径');
  fsImpl.mkdirSync(root, { recursive: true });
  fsImpl.mkdirSync(path.join(root, BLOB_DIR), { recursive: true });
  fsImpl.mkdirSync(path.join(root, PENDING_DIR), { recursive: true });
  const db = new DatabaseSync(path.join(root, DB_FILE));
  db.exec(SCHEMA);
  // 旧库升级：列出文件条目按路径生成缩略图是后加的，老库没有这一列。
  // 只加列不回填，没缩略图的老条目继续按原样显示，不假装有图。
  try {
    const columns = db.prepare('PRAGMA table_info(history)').all().map(column => column.name);
    if (!columns.includes('thumb_hash')) db.exec("ALTER TABLE history ADD COLUMN thumb_hash TEXT NOT NULL DEFAULT ''");
    if (!columns.includes('backup_hash')) db.exec("ALTER TABLE history ADD COLUMN backup_hash TEXT NOT NULL DEFAULT ''");
    if (!columns.includes('panel_order')) db.exec('ALTER TABLE history ADD COLUMN panel_order INTEGER NOT NULL DEFAULT 0');
  } catch { /* 加列失败不拖死开库；派生图当没有。 */ }
  db.exec('PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL;');
  // 启动核对：只清理本模块自己的 pending（本次进程未接管），不碰 blobs 里的正式文件。
  for (const name of fsImpl.readdirSync(path.join(root, PENDING_DIR))) {
    try { fsImpl.unlinkSync(path.join(root, PENDING_DIR, name)); } catch { /* 已被别的清理拿走。 */ }
  }

  // 配额上限由调用方注入（测试/设置用），避免为触发配额造超大文件。
  let quotaLimit = 2 * 1024 * 1024 * 1024;

  const pins = new Map();
  const pinnedHash = hash => {
    for (const value of pins.values()) if (value.hash === hash) return true;
    return false;
  };

  const blobPathOf = hash => path.join(root, BLOB_DIR, `${hash}.bin`);

  // 早期版本的封面只落了文件、没登记 blob 表；开库时补一次，配额与统计口径才准。
  try {
    const rows = db.prepare("SELECT DISTINCT thumb_hash AS key FROM history WHERE thumb_hash != ''").all()
      .concat(db.prepare("SELECT DISTINCT backup_hash AS key FROM history WHERE backup_hash != ''").all());
    for (const row of rows) {
      if (db.prepare('SELECT 1 FROM blob WHERE key = ?').get(row.key)) continue;
      try {
        const size = fsImpl.statSync(blobPathOf(row.key)).size;
        db.prepare('INSERT INTO blob (key, size, path) VALUES (?, ?, ?)').run(row.key, size, blobPathOf(row.key));
      } catch { /* 文件已经不在了就不登记。 */ }
    }
  } catch { /* 对账失败不影响开库。 */ }

  function writeBlob(hash, bytes) {
    const target = blobPathOf(hash);
    try { if (fsImpl.statSync(target).size === bytes.length) return target; } catch { /* 不存在就写。 */ }
    const temp = path.join(root, PENDING_DIR, `${hash}-${randomUUID()}.part`);
    fsImpl.writeFileSync(temp, bytes, { flag: 'w' });
    try { fsImpl.renameSync(temp, target); }
    catch (error) {
      try { fsImpl.unlinkSync(temp); } catch { /* 临时文件清理失败不改变结果。 */ }
      if (!(error && error.code === 'EEXIST')) fail(`私有原件写入失败：${error?.message || error}`);
    }
    return target;
  }

  function readBlob(hash) {
    const file = blobPathOf(hash);
    try { return fsImpl.readFileSync(file); } catch { fail('私有原件已不可读', 'ASSET_BROKEN'); }
  }

  function dbBytes() {
    try { return fsImpl.statSync(path.join(root, DB_FILE)).size; } catch { return 0; }
  }
  function storedBytes() {
    const row = db.prepare('SELECT COALESCE(SUM(size),0) AS total FROM blob').get();
    return Number(row.total) || 0;
  }
  function historyCount() {
    return Number(db.prepare('SELECT COUNT(*) AS n FROM history').get().n) || 0;
  }
  function groupHashes() {
    return new Set(db.prepare('SELECT DISTINCT asset_hash AS hash FROM group_assets').all().map(row => row.hash).filter(Boolean));
  }

  // 显式删除一条历史：只动本模块管理的行，不删用户目录里的原文件。
  function removeHistory(id) {
    db.exec('BEGIN IMMEDIATE');
    try {
      const row = db.prepare('SELECT * FROM history WHERE id = ?').get(id);
      if (!row) { db.exec('ROLLBACK'); fail('要删除的记录不存在'); }
      if (row.asset_hash && pinnedHash(row.asset_hash)) { db.exec('ROLLBACK'); fail('这条内容正被编辑或导出占用，稍后再删'); }
      db.prepare('DELETE FROM history_tags WHERE history_id = ?').run(id);
      db.prepare('DELETE FROM history WHERE id = ?').run(id);
      db.exec('COMMIT');
      return { id, contentKey: row.content_key };
    } catch (error) {
      try { db.exec('ROLLBACK'); } catch { /* 已回滚。 */ }
      throw error;
    }
  }

  // 提交一条新复制。同内容只更新最近使用；格式不同就是另一条。
  // 每个格式的原始字节都要留住：复制时可以按原格式还原，不是只还原一个文本。
  function addEntry({ entries, source = '', sourcePath = '', assetHash, thumb, backup } = {}, panelOrder = 0) {
    const normalized = model.normalizeEntries(entries);
    const key = model.dedupeKey(normalized);
    const classification = model.classify(normalized);
    const text = previewTextOf(normalized);
    const files = filesOf(normalized);
    const png = normalized.find(item => item.key === 'png');
    const image = png ? pngSize(png.bytes) : { width: 0, height: 0 };
    const storedHash = classification.hasImage ? (assetHash || (png ? model.sha256(png.bytes) : null)) : null;
    if (storedHash && !/^[0-9a-f]{64}$/.test(storedHash)) fail('图片原件指纹无效');
    // 列表封面与备用副本都是派生展示：不进 content_part，不参与去重键，也不影响粘贴还原。
    const thumbBytes = normalizeDerived(thumb, THUMB_MAX_BYTES);
    const thumbHash = thumbBytes ? model.sha256(thumbBytes) : '';
    const backupBytes = normalizeDerived(backup, BACKUP_MAX_BYTES);
    const backupHash = backupBytes ? model.sha256(backupBytes) : '';
    const stamp = now();

    if (panelOrder) {
      const placed = db.prepare('SELECT id, panel_order FROM history WHERE content_key = ? AND panel_order > 0').get(key);
      if (placed?.panel_order === panelOrder) return { id: placed.id, duplicate: true, key };
      if (placed) fail(`这张图已经贴在第 ${placed.panel_order} 格了`, 'PANEL_DUPLICATE');
      if (db.prepare('SELECT 1 FROM history WHERE panel_order = ?').get(panelOrder)) fail('这格已经有内容了，换个空格再贴', 'PANEL_OCCUPIED');
    }
    const duplicate = db.prepare('SELECT key FROM content WHERE key = ?').get(key);
    // 净新增按真实落盘算：同一 hash 只记一次，已在库里的共享 blob 不重复计费。
    // 口径只含 blob 原件字节，不含 SQLite/WAL/pending，与 storedBytes()/配额预测一致。
    const counted = new Set();
    let newBytes = duplicate ? 0 : normalized.reduce((sum, item) => {
      if (item.paths || !(item.key === 'png' || item.size > INLINE_LIMIT)) return sum;
      const hash = model.sha256(item.bytes);
      if (counted.has(hash) || db.prepare('SELECT 1 FROM blob WHERE key = ?').get(hash)) return sum;
      counted.add(hash);
      return sum + item.size;
    }, 0);
    if (!duplicate && thumbHash && !db.prepare('SELECT 1 FROM blob WHERE key = ?').get(thumbHash)) newBytes += thumbBytes.length;
    if (!duplicate && backupHash && !db.prepare('SELECT 1 FROM blob WHERE key = ?').get(backupHash)) newBytes += backupBytes.length;
    // 配额上限由调用方注入（测试/设置用）；串行路径上没有并发窗口。
    if (!duplicate && storedBytes() + newBytes > quotaLimit) fail('剪贴板历史已满，先清理或调高上限', 'QUOTA_FULL');

    // 先把每个格式的字节落定（小文本内联，其余写 blob），再开事务。
    const parts = duplicate ? [] : normalized.map(item => {
      if (item.paths) return { format: item.key, size: item.size, paths: item.paths, inline: null, blobKey: null };
      if (item.key === 'png' || item.size > INLINE_LIMIT) {
        const hash = model.sha256(item.bytes);
        writeBlob(hash, item.bytes);
        return { format: item.key, size: item.size, paths: null, inline: null, blobKey: hash };
      }
      return { format: item.key, size: item.size, paths: null, inline: item.bytes, blobKey: null };
    });
    if (thumbHash) writeBlob(thumbHash, thumbBytes);
    if (backupHash) writeBlob(backupHash, backupBytes);

    db.exec('BEGIN IMMEDIATE');
    try {
      if (!duplicate) {
        db.prepare('INSERT INTO content (key, kind, asset_hash, created_at) VALUES (?, ?, ?, ?)')
          .run(key, classification.kind, storedHash, stamp);
        for (const part of parts) {
          db.prepare(`INSERT INTO content_part (content_key, format, size, inline_bytes, blob_key, paths)
            VALUES (?, ?, ?, ?, ?, ?)`)
            .run(key, part.format, part.size, part.inline || null, part.blobKey,
              part.paths ? JSON.stringify(part.paths) : null);
          if (part.blobKey) {
            // 唯一 blob 只记一次体积：同 hash 共用一份文件，不重复计入预算。
            const known = db.prepare('SELECT size FROM blob WHERE key = ?').get(part.blobKey);
            if (!known) db.prepare('INSERT INTO blob (key, size, path) VALUES (?, ?, ?)')
              .run(part.blobKey, part.size, blobPathOf(part.blobKey));
          }
        }
      }
      // 封面与副本也是本库管理的 blob：登记体积，配额/统计/回收才看得见它们。
      for (const [hash, bytes] of [[thumbHash, thumbBytes], [backupHash, backupBytes]]) {
        if (!hash || db.prepare('SELECT 1 FROM blob WHERE key = ?').get(hash)) continue;
        db.prepare('INSERT INTO blob (key, size, path) VALUES (?, ?, ?)')
          .run(hash, bytes.length, blobPathOf(hash));
      }
      const existing = db.prepare('SELECT id, thumb_hash, backup_hash FROM history WHERE content_key = ?').get(key);
      if (existing) {
        // 同一条再复制一次时不重建内容；只在原来缺的时候补上派生图。
        const nextThumb = thumbHash && !existing.thumb_hash ? thumbHash : (existing.thumb_hash || '');
        const nextBackup = backupHash && !existing.backup_hash ? backupHash : (existing.backup_hash || '');
        db.prepare('UPDATE history SET last_used_at = ?, source = ?, source_path = ?, thumb_hash = ?, backup_hash = ? WHERE id = ?')
          .run(stamp, source, sourcePath, nextThumb, nextBackup, existing.id);
        if (panelOrder) db.prepare('UPDATE history SET panel_order = ? WHERE id = ?').run(panelOrder, existing.id);
        db.exec('COMMIT');
        return { id: existing.id, duplicate: true, key };
      }
      const preview = model.previewOf({ text, files, width: image.width, height: image.height });
      const result = db.prepare(`INSERT INTO history (content_key, kind, asset_hash, source, source_path, text, preview, files,
        width, height, thumb_hash, backup_hash, note, favorite, pinned, created_at, last_used_at)
        VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0, 0, ?, ?)`)
        .run(key, classification.kind, storedHash, source, sourcePath, text,
          preview.text, JSON.stringify(files), image.width, image.height, thumbHash, backupHash, stamp, stamp);
      if (panelOrder) db.prepare('UPDATE history SET panel_order = ? WHERE id = ?').run(panelOrder, result.lastInsertRowid);
      db.exec('COMMIT');
      return { id: Number(result.lastInsertRowid), duplicate: false, key };
    } catch (error) {
      try { db.exec('ROLLBACK'); } catch { /* 已回滚。 */ }
      throw error;
    }
  }

  function previewTextOf(normalized) {
    const html = normalized.find(item => item.key === 'html');
    const rtf = normalized.find(item => item.key === 'rtf');
    const text = normalized.find(item => item.key === 'text');
    // text 是 CF_UNICODETEXT 原字节（UTF-16LE）；HTML/RTF 才是 UTF-8。
    if (text) return model.decodeTextBytes(text.bytes);
    if (html) return model.htmlToText(decodeUtf8(html.bytes));
    if (rtf) return model.rtfToText(decodeUtf8(rtf.bytes));
    return '';
  }
  const decodeUtf8 = bytes => new TextDecoder('utf-8', { fatal: false }).decode(bytes);
  function filesOf(normalized) {
    const item = normalized.find(entry => entry.paths);
    return item ? item.paths : [];
  }

  // 派生图（列表封面、备用副本）：主进程已经编好码，这里只收干净的小图。
  // 封面和副本可能是 PNG（带透明）或 JPEG（没透明），别的一律当没给。
  const THUMB_MAX_BYTES = 1024 * 1024;
  const BACKUP_MAX_BYTES = 8 * 1024 * 1024;
  function normalizeDerived(value, maxBytes) {
    if (!value) return null;
    const bytes = Buffer.isBuffer(value) ? value : (value instanceof Uint8Array ? Buffer.from(value) : null);
    if (!bytes || !bytes.length || bytes.length > maxBytes) return null;
    const png = bytes.length > 8 && bytes[0] === 0x89 && bytes.toString('ascii', 1, 4) === 'PNG';
    const jpeg = bytes.length > 3 && bytes[0] === 0xff && bytes[1] === 0xd8;
    if (!png && !jpeg) return null;
    if (png) { try { pngSize(bytes); } catch { return null; } }
    return bytes;
  }

  // 只读 PNG 头：签名/IHDR/宽高，不解码整图。坏头就是坏资产，明确拒绝。
  function pngSize(bytes) {
    const buf = Buffer.from(bytes);
    if (buf.length < 33 || buf.readUInt32BE(8) !== 13 || buf.toString('ascii', 12, 16) !== 'IHDR') fail('PNG 头无效', 'ASSET_BROKEN');
    const width = buf.readUInt32BE(16), height = buf.readUInt32BE(20);
    if (!Number.isSafeInteger(width) || !Number.isSafeInteger(height) || width < 1 || height < 1 ||
        width > 30000 || height > 30000 || width * height > 36000000) fail('PNG 尺寸超出编辑容量', 'ASSET_BROKEN');
    return { width, height };
  }

  function parseRow(row) {
    if (!row) return undefined;
    return {
      id: Number(row.id), kind: row.kind, source: row.source || '', sourcePath: row.source_path || '',
      text: row.text || '', preview: row.preview || '',
      files: parseFiles(row.files), width: Number(row.width) || 0, height: Number(row.height) || 0,
      thumbHash: row.thumb_hash || null,
      backupHash: row.backup_hash || null,
      note: row.note || '', favorite: row.favorite === 1, pinned: row.pinned === 1, panelOrder: Number(row.panel_order) || 0,
      createdAt: Number(row.created_at), lastUsedAt: Number(row.last_used_at),
      assetHash: row.asset_hash || null, tags: row.tags ? String(row.tags).split('\u001f').filter(Boolean) : []
    };
  }
  function parseFiles(value) {
    if (!value) return [];
    try { const list = JSON.parse(value); return Array.isArray(list) ? list.filter(item => typeof item === 'string') : []; }
    catch { return []; }
  }

  function list({ query, kind, source, favorite, page, pageSize, tag } = {}) {
    const where = [];
    const args = [];
    if (query !== undefined && query !== null && String(query).trim()) {
      const like = `%${model.normalizeQuery(String(query))}%`;
      where.push('(h.text LIKE ? ESCAPE \'\\\' OR h.note LIKE ? ESCAPE \'\\\' OR h.source LIKE ? ESCAPE \'\\\' OR h.preview LIKE ? ESCAPE \'\\\')');
      args.push(like, like, like, like);
    }
    if (kind !== undefined && kind !== null && kind !== '') {
      if (!model.KINDS.includes(kind)) fail('筛选类型无效');
      where.push('h.kind = ?'); args.push(kind);
    }
    if (typeof source === 'string' && source.trim()) { where.push('h.source LIKE ?'); args.push(`%${source.trim()}%`); }
    if (favorite === true) where.push('h.favorite = 1');
    if (typeof tag === 'string' && tag.trim()) {
      where.push('EXISTS (SELECT 1 FROM history_tags ht JOIN tags t ON t.id = ht.tag_id WHERE ht.history_id = h.id AND t.name = ?)');
      args.push(tag.trim());
    }
    const clause = where.length ? `WHERE ${where.join(' AND ')}` : '';
    const total = Number(db.prepare(`SELECT COUNT(*) AS n FROM history h ${clause}`).get(...args).n) || 0;
    const window = model.pageWindow(total, page);
    const size = Number.isInteger(pageSize) && pageSize > 0 && pageSize <= 100 ? pageSize : window.pageSize;
    const rows = db.prepare(`SELECT h.*,
      (SELECT GROUP_CONCAT(t.name, char(31)) FROM history_tags ht JOIN tags t ON t.id = ht.tag_id WHERE ht.history_id = h.id) AS tags
      FROM history h ${clause}
      ORDER BY h.pinned DESC, h.last_used_at DESC, h.id DESC
      LIMIT ? OFFSET ?`).all(...args, size, window.offset);
    return { rows: rows.map(parseRow), total, ...window, pageSize: size };
  }

  function get(id) {
    const row = db.prepare(`SELECT h.*,
      (SELECT GROUP_CONCAT(t.name, char(31)) FROM history_tags ht JOIN tags t ON t.id = ht.tag_id WHERE ht.history_id = h.id) AS tags
      FROM history h WHERE h.id = ?`).get(id);
    return parseRow(row);
  }

  // 复制负载：按格式还原原始字节；文件格式给路径列表。
  function contentOf(id) {
    const row = db.prepare('SELECT c.key, c.kind, c.asset_hash FROM content c JOIN history h ON h.content_key = c.key WHERE h.id = ?').get(id);
    if (!row) fail('记录内容不存在');
    const parts = db.prepare('SELECT * FROM content_part WHERE content_key = ?').all(row.key).map(part => ({
      format: part.format, size: Number(part.size),
      bytes: part.inline_bytes ? Buffer.from(part.inline_bytes) : undefined,
      blobKey: part.blob_key || null,
      paths: part.paths ? parseFiles(part.paths) : []
    }));
    return { key: row.key, kind: row.kind, assetHash: row.asset_hash || null, parts };
  }

  function setFavorite(id, value) {
    if (!db.prepare('SELECT id FROM history WHERE id = ?').get(id)) fail('记录不存在');
    db.prepare('UPDATE history SET favorite = ? WHERE id = ?').run(value === true ? 1 : 0, id);
    return get(id);
  }
  function setPinned(id, value) {
    if (!db.prepare('SELECT id FROM history WHERE id = ?').get(id)) fail('记录不存在');
    db.prepare('UPDATE history SET pinned = ? WHERE id = ?').run(value === true ? 1 : 0, id);
    return get(id);
  }
  // 从历史再次复制：只把最近使用推到当前，不新建条目、不改原内容。
  function touch(id) {
    if (!Number.isSafeInteger(id) || id <= 0) fail('记录标识无效');
    const row = db.prepare('SELECT id FROM history WHERE id = ?').get(id);
    if (!row) fail('记录不存在');
    db.prepare('UPDATE history SET last_used_at = ? WHERE id = ?').run(now(), id);
    return { id };
  }
  function setNote(id, text) {
    if (typeof text !== 'string' || text.length > 4000) fail('备注无效或过长');
    if (!db.prepare('SELECT id FROM history WHERE id = ?').get(id)) fail('记录不存在');
    db.prepare('UPDATE history SET note = ? WHERE id = ?').run(text, id);
    return get(id);
  }

  // 改内容：文字类的条目允许直接改，改完这条就是纯文本（原来的富文本格式不再保留）。
  // 内容键是内容的指纹，所以改字等于换一份内容：先落新内容，再把这条历史指过去，
  // 旧内容没人引用了就回收，不让孤儿行占体积。
  const EDIT_TEXT_MAX = 16 * 1024 * 1024;
  function setText(id, value) {
    if (!Number.isSafeInteger(id) || id <= 0) fail('记录标识无效');
    if (typeof value !== 'string') fail('文字无效');
    const row = db.prepare('SELECT * FROM history WHERE id = ?').get(id);
    if (!row) fail('记录不存在');
    if (row.kind !== 'text' && row.kind !== 'link') fail('只有文字类记录能改内容');
    if (!value.trim()) fail('不能改成空的');
    const bytes = model.encodeTextBytes(value);
    if (bytes.length > EDIT_TEXT_MAX) fail('文字太长，改短一点再保存');
    if (value === row.text && row.kind === 'text') return get(id);

    const normalized = [{ key: 'text', bytes, size: bytes.length }];
    const key = model.dedupeKey(normalized);
    const { kind } = model.classify(normalized);
    const preview = model.previewOf({ text: value, files: [] });
    const oldKey = row.content_key;
    // 大于内联阈值的文本走 blob，跟 addEntry 同一套规则。
    const blobHash = bytes.length > INLINE_LIMIT ? model.sha256(bytes) : null;
    if (blobHash) writeBlob(blobHash, bytes);

    db.exec('BEGIN IMMEDIATE');
    try {
      if (!db.prepare('SELECT 1 AS ok FROM content WHERE key = ?').get(key)) {
        db.prepare('INSERT INTO content (key, kind, asset_hash, created_at) VALUES (?, ?, NULL, ?)')
          .run(key, kind, now());
        db.prepare(`INSERT INTO content_part (content_key, format, size, inline_bytes, blob_key, paths)
          VALUES (?, 'text', ?, ?, ?, NULL)`)
          .run(key, bytes.length, blobHash ? null : bytes, blobHash);
        if (blobHash && !db.prepare('SELECT 1 FROM blob WHERE key = ?').get(blobHash)) {
          db.prepare('INSERT INTO blob (key, size, path) VALUES (?, ?, ?)')
            .run(blobHash, bytes.length, blobPathOf(blobHash));
        }
      }
      db.prepare('UPDATE history SET content_key = ?, kind = ?, text = ?, preview = ? WHERE id = ?')
        .run(key, kind, value, preview.text, id);
      if (oldKey !== key && !db.prepare('SELECT 1 FROM history WHERE content_key = ?').get(oldKey)) {
        db.prepare('DELETE FROM content_part WHERE content_key = ?').run(oldKey);
        db.prepare('DELETE FROM content WHERE key = ?').run(oldKey);
      }
      db.exec('COMMIT');
    } catch (error) {
      try { db.exec('ROLLBACK'); } catch { /* 已回滚。 */ }
      throw error;
    }
    return get(id);
  }
  function setTags(id, names) {
    if (!Array.isArray(names) || names.length > 20) fail('标签无效');
    const clean = [];
    for (const name of names) {
      if (typeof name !== 'string' || !name.trim() || name.trim().length > 40) fail('标签无效');
      clean.push(name.trim());
    }
    if (!db.prepare('SELECT id FROM history WHERE id = ?').get(id)) fail('记录不存在');
    db.exec('BEGIN IMMEDIATE');
    try {
      db.prepare('DELETE FROM history_tags WHERE history_id = ?').run(id);
      for (const name of clean) {
        let tag = db.prepare('SELECT id FROM tags WHERE name = ?').get(name);
        if (!tag) { const r = db.prepare('INSERT INTO tags (name) VALUES (?)').run(name); tag = { id: Number(r.lastInsertRowid) }; }
        db.prepare('INSERT OR IGNORE INTO history_tags (history_id, tag_id) VALUES (?, ?)').run(id, tag.id);
      }
      db.exec('COMMIT');
    } catch (error) { try { db.exec('ROLLBACK'); } catch { /* 已回滚。 */ } throw error; }
    return get(id);
  }

  // —— 便签墙 ——
  // 九格布局存在 history.panel_order 里：0 是不在墙上，1..9 是具体格位。
  // 允许空位（不连续）：她想把一张拖到第五格，那前面空着就空着，不自动挤紧。
  // 条目的生命周期跟历史行一致，删了行垛上自然少一格，不用另记一份。
  function panelRows() {
    return db.prepare('SELECT * FROM history WHERE panel_order > 0 ORDER BY panel_order, id').all().map(parseRow);
  }
  function panelCount() {
    return Number(db.prepare('SELECT COUNT(*) AS n FROM history WHERE panel_order > 0').get().n) || 0;
  }
  // 新贴进来的放第一个空格：她想自己挪就自己挪，系统不抢。
  function freePanelOrder() {
    const used = new Set(db.prepare('SELECT panel_order FROM history WHERE panel_order > 0').all()
      .map(row => Number(row.panel_order)));
    for (let order = 1; order <= model.PANEL_MAX; order++) if (!used.has(order)) return order;
    return 0;
  }
  function setPanel(id, value) {
    if (!Number.isSafeInteger(id) || id <= 0) fail('记录标识无效');
    const before = get(id);
    if (!before) fail('记录不存在');
    if (value === true) {
      if (before.panelOrder > 0) return { row: before, changed: false };
      if (!model.panelKindOf(before)) {
        fail(before.kind === 'files' ? '文件列表贴不上便签墙，先只留一张图' : `这条贴不上便签墙：只有 ${model.PANEL_TEXT_MAX} 字以内的文字和图片才行`,
          'PANEL_UNSUPPORTED');
      }
      const order = freePanelOrder();
      if (!order) fail(`便签墙只有 ${model.PANEL_MAX} 格，先拿下来一条再贴`, 'PANEL_FULL');
      db.prepare('UPDATE history SET panel_order = ? WHERE id = ?').run(order, id);
      return { row: get(id), changed: true };
    }
    if (!before.panelOrder) return { row: before, changed: false };
    // 拿下来只清自己那一格，后面不递补：墙上其他地方的位置不能被无端挪动。
    db.prepare('UPDATE history SET panel_order = 0 WHERE id = ?').run(id);
    return { row: get(id), changed: true };
  }

  // 拖拽后整份布局重写：只收“有内容的格子放在第几格”，空位不用传。
  // 整体替换而不是逐条挪：拖一次可能涉及两张格子在换位，分开提交会有一瞬两边都在同一个位置。
  function applyLayout(items) {
    if (!Array.isArray(items)) fail('便签墙布局无效');
    const clean = [];
    const used = new Set();
    for (const item of items) {
      if (!item) continue;
      const id = Number(item.id);
      const order = Number(item.order);
      if (!Number.isSafeInteger(id) || id <= 0) fail('便签墙布局无效');
      if (!Number.isSafeInteger(order) || order < 1 || order > model.PANEL_MAX) fail('便签墙布局无效');
      if (used.has(order)) fail('便签墙布局无效');
      used.add(order);
      const row = get(id);
      if (!row) fail('记录不存在');
      if (!model.panelKindOf(row)) fail('这条贴不上便签墙', 'PANEL_UNSUPPORTED');
      clean.push({ id, order });
    }
    db.exec('BEGIN IMMEDIATE');
    try {
      db.prepare('UPDATE history SET panel_order = 0 WHERE panel_order > 0').run();
      for (const item of clean) db.prepare('UPDATE history SET panel_order = ? WHERE id = ?').run(item.order, item.id);
      db.exec('COMMIT');
    } catch (error) {
      try { db.exec('ROLLBACK'); } catch { /* 已回滚。 */ }
      throw error;
    }
    return panelRows();
  }

  // 便签墙上直接写一句：还是往同一个库里存一条文字，来源记成便签墙。
  // 不另开一套便签数据：它跟复制来的条目一样有 id、能被搜索、能被清理可见，少一套账。
  // 以前复制过同样的话就复用那一条（addEntry 自带去重），不堆重复行。
  function createPanelText(text) {
    if (typeof text !== 'string') fail('写的内容无效');
    const value = text.replace(/\r\n?/g, '\n').trim();
    if (!value) fail('写一句再贴上去嘛');
    if (Array.from(value).length > model.PANEL_TEXT_MAX) fail(`一句最多 ${model.PANEL_TEXT_MAX} 字`);
    const { id, duplicate } = addEntry({ entries: [{ key: 'text', bytes: model.encodeTextBytes(value) }], source: PANEL_SOURCE });
    const result = setPanel(id, true);
    return { ...result, duplicate };
  }

  function createPanelImage(bytes, order) {
    if (!Number.isSafeInteger(order) || order < 1 || order > model.PANEL_MAX) fail('便签墙格位无效');
    if (!(bytes instanceof Uint8Array) || bytes.length < 33 || bytes.length > PANEL_IMAGE_MAX_BYTES) fail('图片无效或太大');
    const png = Buffer.from(bytes);
    if (png.readBigUInt64BE(0) !== 0x89504e470d0a1a0an) fail('图片格式无效');
    const { width, height } = pngSize(png);
    if (width * height > 16_000_000) fail('图片尺寸太大');
    const { id, duplicate } = addEntry({ entries: [{ key: 'png', bytes: png }], source: PANEL_SOURCE }, order);
    return { row: get(id), duplicate };
  }

  function panelDirPath() { return path.join(root, PANEL_DIR); }

  // 上一轮落下的副本：源文件被挑走/删掉之后，面板那一格还得能打开。
  function existingPanelCopy(id) {
    try {
      const prefix = `panel-${id}-`;
      for (const name of fsImpl.readdirSync(panelDirPath())) {
        if (!PANEL_FILE_NAME.test(name) || !name.startsWith(prefix)) continue;
        return path.join(panelDirPath(), name);
      }
    } catch { /* 目录还没建起来。 */ }
    return undefined;
  }

  // 面板图统一存副本：剪贴板图片和从资源管理器复制的图片文件走同一条路。
  // 面板是天天要用的，原文件被挑走/改名/删掉，都会让那一格点不开，所以不留“指过去”的写法。
  // 文件名带内容指纹，同样的图不重写。
  function panelImageFileOf(row) {
    let bytes;
    let ext = '.png';
    if (row.kind === 'files') {
      const paths = Array.isArray(row.files) ? row.files : [];
      const source = paths.find(file => {
        try { return fsImpl.statSync(file).isFile(); } catch { return false; }
      });
      if (source) {
        ext = path.extname(source).toLowerCase();
        if (!PANEL_COPY_EXTS.includes(ext)) return undefined;
        try {
          const stat = fsImpl.statSync(source);
          if (!stat.size || stat.size > PANEL_IMAGE_MAX_BYTES) return undefined;
          bytes = fsImpl.readFileSync(source);
        } catch { bytes = undefined; }
      }
    } else {
      try {
        const content = contentOf(row.id);
        const part = content.parts.find(item => item.format === 'png');
        bytes = part?.bytes || (part?.blobKey ? readBlob(part.blobKey) : undefined);
      } catch { bytes = undefined; }
    }
    // 源没了但上一轮副本还在：接着用旧的，不把这一格清掉。
    if (!bytes || !bytes.length) return existingPanelCopy(row.id);
    const dir = panelDirPath();
    try { fsImpl.mkdirSync(dir, { recursive: true }); } catch { return undefined; }
    const full = path.join(dir, `panel-${row.id}-${model.sha256(bytes).slice(0, 12)}${ext}`);
    try {
      if (fsImpl.statSync(full).size === bytes.length) return full;
    } catch { /* 还没写过。 */ }
    const temp = path.join(dir, `.panel-${row.id}-${randomUUID()}.part`);
    try {
      fsImpl.writeFileSync(temp, bytes, { flag: 'w' });
      fsImpl.renameSync(temp, full);
      return full;
    } catch {
      try { fsImpl.unlinkSync(temp); } catch { /* 临时文件清理失败不改变结果。 */ }
      return undefined;
    }
  }

  // 面板清单是给别人的文件：写成完整一份再改名，读的人不会读到半截。
  function writePanelFile(slots) {
    const target = path.join(root, PANEL_FILE);
    const document = { version: model.PANEL_VERSION, updatedAt: now(), slots };
    const temp = path.join(root, `.${PANEL_FILE}-${randomUUID()}.tmp`);
    try {
      fsImpl.mkdirSync(root, { recursive: true });
      fsImpl.writeFileSync(temp, `${JSON.stringify(document, null, 2)}\n`, 'utf8');
      fsImpl.renameSync(temp, target);
    } catch (error) {
      try { fsImpl.unlinkSync(temp); } catch { /* 已被 rename 走或没写成。 */ }
      throw error;
    }
    return target;
  }

  // 面板空着就等于“没配”：把清单和它用过的图一起撤掉，让话盘退回自己那份常用语。
  // 留一份空清单反而会更糟：那边会按照空清单画一块空面板。
  function clearPanelFiles() {
    try { fsImpl.unlinkSync(path.join(root, PANEL_FILE)); } catch { /* 本来就没有。 */ }
    try {
      for (const name of fsImpl.readdirSync(panelDirPath())) {
        if (!PANEL_FILE_NAME.test(name)) continue;
        try { fsImpl.unlinkSync(path.join(panelDirPath(), name)); } catch { /* 下次再清。 */ }
      }
    } catch { /* 目录还没建起来。 */ }
  }

  // 导出：便签墙变了就重写一份，读的人（话盘）不用重启、也不用问我们。
  // 空位用 `{ kind: "empty" }` 占位：她说“想放第几格就第几格”，空着就是空着，不帮她挤紧。
  // 写清单是必需项，图片落地失败只让那一格空缺并报出来，不整份作废。
  function exportPanel() {
    const rows = panelRows();
    const skipped = [];
    const slots = [];
    if (!rows.length) {
      clearPanelFiles();
      return { file: null, count: 0, skipped };
    }
    const byOrder = new Map(rows.map(row => [row.panelOrder, row]));
    const top = Math.min(rows.reduce((max, row) => Math.max(max, row.panelOrder), 0), model.PANEL_MAX);
    for (let order = 1; order <= top; order++) {
      const row = byOrder.get(order);
      if (!row) { slots.push({ kind: 'empty' }); continue; }
      const kind = model.panelKindOf(row);
      if (kind === 'image') {
        const file = panelImageFileOf(row);
        if (!file) { skipped.push(row.id); slots.push({ kind: 'empty' }); continue; }
        slots.push({ id: row.id, kind: 'image', file });
        continue;
      }
      if (kind !== 'text') { skipped.push(row.id); slots.push({ kind: 'empty' }); continue; }
      slots.push({ id: row.id, kind: 'text', text: model.panelTextOf(row) });
    }
    const filled = slots.filter(slot => slot.kind !== 'empty').length;
    if (!filled) {
      clearPanelFiles();
      return { file: null, count: 0, skipped };
    }
    const file = writePanelFile(slots);
    // 面板目录里不再被当前九格引用的图顺手清掉；只删本模块自己的命名。
    const keep = new Set(slots.filter(slot => slot.kind === 'image').map(slot => slot.file));
    try {
      for (const name of fsImpl.readdirSync(panelDirPath())) {
        if (!PANEL_FILE_NAME.test(name)) continue;
        const full = path.join(panelDirPath(), name);
        if (keep.has(full)) continue;
        try { fsImpl.unlinkSync(full); } catch { /* 下次再清。 */ }
      }
    } catch { /* 目录还没建起来就没有可清的。 */ }
    return { file, count: filled, skipped };
  }

  // 临时 pin 由这个 worker 持有。owner 是窗口代次或导出 requestId；释放按 owner 整组放。
  function pin(owner, hash, reason = '') {
    if (typeof owner !== 'string' || !owner) fail('pin 归属无效');
    if (!/^[0-9a-f]{64}$/.test(hash)) fail('pin 资产指纹无效');
    pins.set(`${owner}\u0000${hash}`, { owner, hash, reason, at: now() });
    return pins.size;
  }
  function release(owner) {
    let count = 0;
    for (const [key, value] of [...pins]) if (value.owner === owner) { pins.delete(key); count++; }
    return count;
  }

  function stats() {
    const contents = Number(db.prepare('SELECT COUNT(*) AS n FROM content').get().n) || 0;
    const groupsCount = Number(db.prepare('SELECT COUNT(*) AS n FROM groups').get().n) || 0;
    return { history: historyCount(), contents, blobs: storedBytes(), dbBytes: dbBytes(), groups: groupsCount, pins: pins.size };
  }

  // 按来源聚合，给筛选下拉用。不跟随当前类型筛选，免得切了类型菜单里的数字
  // 跟着变，看起来像条目丢了；空来源不入菜单，它们仍能在“全部来源”里看到。
  function sources() {
    return db.prepare(`SELECT source, COUNT(*) AS n FROM history WHERE source != ''
      GROUP BY source ORDER BY n DESC, source COLLATE NOCASE`).all()
      .map(row => ({ source: String(row.source), count: Number(row.n) || 0 }));
  }

  // 单条内容实际占用的 blob 字节：它的每个 content_part 若引用 blob，按真实 blob 记录计一次。
  // 覆盖图片（asset_hash 也是某个 part 的 blob_key）和超过内联阈值的文本/富文本。
  function contentBlobBytes(contentKey) {
    const parts = db.prepare('SELECT blob_key FROM content_part WHERE content_key = ? AND blob_key IS NOT NULL').all(contentKey);
    let bytes = 0;
    for (const part of parts) {
      const row = db.prepare('SELECT size FROM blob WHERE key = ?').get(part.blob_key);
      if (row) bytes += Number(row.size) || 0;
    }
    return bytes;
  }

  // 清理：只删本模块自己的、没有任何持久/临时引用的内容；受保护项永远不动。
  // 顺序：先删失去历史引用的 content/content_part，再按真实引用回收孤儿 blob，本轮一次到位。
  function cleanup({ retentionDays, maxHistoryItems, maxStorageBytes, dryRun = false } = {}) {
    const rows = db.prepare('SELECT id, content_key, asset_hash, created_at, last_used_at, favorite, pinned FROM history').all();
    const cutoff = Number.isFinite(retentionDays) && retentionDays > 0 ? now() - retentionDays * 24 * 3600 * 1000 : undefined;
    const protectedByGroup = groupHashes();
    const candidates = [];
    for (const row of rows) {
      if (row.favorite === 1 || row.pinned === 1) continue;
      if (row.asset_hash && protectedByGroup.has(row.asset_hash)) continue;
      if (row.asset_hash && pinnedHash(row.asset_hash)) continue;
      candidates.push({ id: Number(row.id), contentKey: row.content_key, lastUsedAt: Number(row.last_used_at), createdAt: Number(row.created_at),
        assetHash: row.asset_hash || null });
    }
    let selected = [];
    if (cutoff !== undefined) selected = candidates.filter(item => item.createdAt < cutoff).sort((a, b) => a.id - b.id);
    const selectedIds = () => new Set(selected.map(item => item.id));
    if (Number.isSafeInteger(maxHistoryItems) && maxHistoryItems > 0) {
      const picked = selectedIds();
      const rest = candidates.filter(item => !picked.has(item.id)).sort((a, b) => a.lastUsedAt - b.lastUsedAt || a.id - b.id);
      const remove = Math.max(0, historyCount() - selected.length - maxHistoryItems);
      selected = selected.concat(rest.slice(0, remove));
    }
    // 按容量清理必须看真实可回收字节：大文本/富文本走 blob 但 asset_hash 为空，
    // 且同一 blob 可能被多条内容共享，只有最后一个引用消失才真正释放。
    if (Number.isSafeInteger(maxStorageBytes) && maxStorageBytes > 0 && storedBytes() > maxStorageBytes) {
      const picked = selectedIds();
      const rest = candidates.filter(item => !picked.has(item.id)).sort((a, b) => a.lastUsedAt - b.lastUsedAt || a.id - b.id);
      let bytes = storedBytes() - reclaimableBytes(selectedIds());
      for (const item of rest) {
        if (bytes <= maxStorageBytes) break;
        // 共享 blob 的前几条引用边际回收为 0，但它们是释放的最后前提，
        // 不能跳过；逐条加入后重算总可回收，直到占用降到上限内。
        selected.push(item);
        bytes = storedBytes() - reclaimableBytes(selectedIds());
      }
    }
    const unique = [...new Map(selected.map(item => [item.id, item])).values()].sort((a, b) => a.id - b.id);
    const freed = reclaimableBytes(new Set(unique.map(item => item.id)));
    if (dryRun) return { ids: unique.map(item => item.id), count: unique.length, bytes: storedBytes(), orphans: 0, freedBytes: freed };
    for (const item of unique) removeHistory(item.id);
    // 先删失去历史引用的 content 及其 parts，孤儿判定才能看到本轮新断掉的引用。
    const deadContent = db.prepare('SELECT key FROM content c WHERE NOT EXISTS (SELECT 1 FROM history h WHERE h.content_key = c.key)').all();
    for (const row of deadContent) {
      db.prepare('DELETE FROM content_part WHERE content_key = ?').run(row.key);
      db.prepare('DELETE FROM content WHERE key = ?').run(row.key);
    }
    // 孤儿 blob：不再被任何 content_part、历史图片、组或临时 pin 引用。
    const referenced = new Set(db.prepare('SELECT DISTINCT blob_key AS key FROM content_part WHERE blob_key IS NOT NULL').all().map(row => row.key));
    for (const hash of groupHashes()) referenced.add(hash);
    for (const row of db.prepare('SELECT asset_hash FROM history WHERE asset_hash IS NOT NULL').all()) referenced.add(row.asset_hash);
    for (const row of db.prepare("SELECT thumb_hash FROM history WHERE thumb_hash IS NOT NULL AND thumb_hash != ''").all()) referenced.add(row.thumb_hash);
    for (const row of db.prepare("SELECT backup_hash FROM history WHERE backup_hash IS NOT NULL AND backup_hash != ''").all()) referenced.add(row.backup_hash);
    let orphans = 0;
    for (const row of db.prepare('SELECT key, size FROM blob').all()) {
      if (referenced.has(row.key) || pinnedHash(row.key)) continue;
      const file = blobPathOf(row.key);
      let unlinked = false;
      try { fsImpl.unlinkSync(file); unlinked = true; }
      catch (error) {
        if (error && error.code === 'ENOENT') unlinked = true; // 文件已不在，记录可安全删
      }
      // 删除失败（如 EACCES）保留 DB 记录，把它变成可重试孤儿，绝不丢追踪。
      if (!unlinked) continue;
      db.prepare('DELETE FROM blob WHERE key = ?').run(row.key);
      orphans++;
    }
    // 恢复对账：writeBlob 先落盘再开事务，事务失败会留下未登记的 .bin。
    // 只收本模块命名格式、库里无记录、且无人引用的散落文件，不碰用户目录和工作区原件。
    for (const name of fsImpl.readdirSync(path.join(root, BLOB_DIR))) {
      const match = /^([0-9a-f]{64})\.bin$/.exec(name);
      if (!match) continue;
      const hash = match[1];
      if (db.prepare('SELECT 1 FROM blob WHERE key = ?').get(hash)) continue;
      if (referenced.has(hash) || pinnedHash(hash)) continue;
      try { fsImpl.unlinkSync(blobPathOf(hash)); orphans++; } catch { /* 删不掉就留着下次对账。 */ }
    }
    return { removed: unique.length, ids: unique.map(item => item.id), count: unique.length,
      orphans, bytes: storedBytes(), freedBytes: freed };
  }

  // 给定要删的历史 id 集合，计算本轮真正可回收的 blob 字节。
  // 对每个被引用的 blob，统计仍存活（不在删除集合、未被组/pin 保护）的引用；
  // 引用归零才算可回收，因此共享 blob 只有最后一个引用消失才计入。
  function reclaimableBytes(removeIds) {
    const protectedByGroup = groupHashes();
    // 删除集合之外仍存活的内容 key：同一 content_key 可能在多条历史里，
    // 只要还有一条存活，它的 parts 引用的 blob 就不算可回收。
    const aliveContent = new Set();
    const aliveHashes = new Set();
    for (const row of db.prepare('SELECT id, content_key, asset_hash, thumb_hash, backup_hash FROM history').all()) {
      if (removeIds.has(Number(row.id))) continue;
      aliveContent.add(row.content_key);
      if (row.asset_hash) aliveHashes.add(row.asset_hash);
      if (row.thumb_hash) aliveHashes.add(row.thumb_hash);
      if (row.backup_hash) aliveHashes.add(row.backup_hash);
    }
    const referenced = new Set(aliveHashes);
    for (const part of db.prepare('SELECT content_key, blob_key FROM content_part WHERE blob_key IS NOT NULL').all()) {
      if (aliveContent.has(part.content_key)) referenced.add(part.blob_key);
    }
    for (const hash of protectedByGroup) referenced.add(hash);
    let freed = 0;
    for (const row of db.prepare('SELECT key, size FROM blob').all()) {
      if (referenced.has(row.key) || pinnedHash(row.key)) continue;
      freed += Number(row.size) || 0;
    }
    return freed;
  }

  // 组保存：CAS + 引用差集，全部在一个事务里；提交成功才回“已保存”。
  function saveGroup({ id, revision, document, assetHashes } = {}) {
    if (typeof id !== 'string' || !/^[A-Za-z0-9_-]{1,64}$/.test(id)) fail('组标识无效');
    if (!Number.isSafeInteger(revision) || revision < 0) fail('组修订号无效');
    if (typeof document !== 'string' || document.length > 1024 * 1024) fail('组文档无效或超过 1MiB');
    const hashes = Array.isArray(assetHashes) ? [...new Set(assetHashes)] : [];
    for (const hash of hashes) {
      if (!/^[0-9a-f]{64}$/.test(hash)) fail('组资产指纹无效');
      if (!db.prepare('SELECT 1 AS ok FROM blob WHERE key = ?').get(hash)) fail('组引用了不存在的私有原件', 'ASSET_BROKEN');
    }
    let parsed;
    try { parsed = JSON.parse(document); } catch { fail('组文档不是有效 JSON'); }
    if (parsed.id !== id) fail('组文档与组标识不一致');
    db.exec('BEGIN IMMEDIATE');
    try {
      const current = db.prepare('SELECT revision FROM groups WHERE id = ?').get(id);
      if (current) {
        if (Number(current.revision) !== revision) fail('这个批注组已经在别处更新过，请重新打开', 'REVISION_CONFLICT');
        const next = revision + 1;
        const result = db.prepare('UPDATE groups SET title = ?, revision = ?, document = ?, updated_at = ? WHERE id = ? AND revision = ?')
          .run(parsed.title || '', next, document, now(), id, revision);
        if (Number(result.changes) !== 1) fail('保存批次已被另一次写入抢先，请重试', 'REVISION_CONFLICT');
        db.prepare('DELETE FROM group_assets WHERE group_id = ?').run(id);
        for (const hash of hashes) db.prepare('INSERT OR IGNORE INTO group_assets (group_id, asset_hash) VALUES (?, ?)').run(id, hash);
        db.exec('COMMIT');
        return { id, revision: next };
      }
      db.prepare('INSERT INTO groups (id, title, revision, document, updated_at) VALUES (?, ?, ?, ?, ?)')
        .run(id, parsed.title || '', revision + 1, document, now());
      for (const hash of hashes) db.prepare('INSERT OR IGNORE INTO group_assets (group_id, asset_hash) VALUES (?, ?)').run(id, hash);
      db.exec('COMMIT');
      return { id, revision: revision + 1 };
    } catch (error) {
      try { db.exec('ROLLBACK'); } catch { /* 已回滚。 */ }
      throw error;
    }
  }

  function getGroup(id) {
    const row = db.prepare('SELECT * FROM groups WHERE id = ?').get(id);
    if (!row) return undefined;
    return { id: row.id, title: row.title, revision: Number(row.revision), document: row.document, updatedAt: Number(row.updated_at) };
  }
  function listGroups() {
    return db.prepare('SELECT id, title, revision, updated_at FROM groups ORDER BY updated_at DESC').all()
      .map(row => ({ id: row.id, title: row.title, revision: Number(row.revision), updatedAt: Number(row.updated_at) }));
  }
  function deleteGroup(id) {
    db.exec('BEGIN IMMEDIATE');
    try {
      db.prepare('DELETE FROM group_assets WHERE group_id = ?').run(id);
      db.prepare('DELETE FROM groups WHERE id = ?').run(id);
      db.exec('COMMIT');
      return true;
    } catch (error) { try { db.exec('ROLLBACK'); } catch { /* 已回滚。 */ } throw error; }
  }
  function groupAssetHashes(id) {
    return db.prepare('SELECT asset_hash FROM group_assets WHERE group_id = ?').all(id).map(row => row.asset_hash);
  }

  // 只读探尺寸：blob 表记体积，尺寸读 PNG 头，不解码整图。
  function assetSize(hash) {
    if (!/^[0-9a-f]{64}$/.test(hash)) return undefined;
    if (!db.prepare('SELECT 1 AS ok FROM blob WHERE key = ?').get(hash)) return undefined;
    try { return pngSize(readBlob(hash)); } catch { return undefined; }
  }
  function assetSizes(hashes) {
    const table = {};
    for (const hash of hashes) { const size = assetSize(hash); if (size) table[hash] = size; }
    return table;
  }

  function close() { try { db.close(); } catch { /* 已关闭。 */ } }

  return {
    root, addEntry, list, get, contentOf, setFavorite, setPinned, setNote, setText, setTags, touch,
    setPanel, applyLayout, createPanelText, createPanelImage, panelRows, panelCount, exportPanel,
    pin, release, cleanup, stats, sources, saveGroup, getGroup, listGroups, deleteGroup, groupAssetHashes,
    assetSize, assetSizes, removeHistory, readBlob, writeBlob, pngSize, close,
    // 配额上限可由调用方注入（测试用），避免为触发配额造 3GiB 文件。
    setQuota(maxStorageBytes) { if (!Number.isSafeInteger(maxStorageBytes) || maxStorageBytes < 1) fail('配额上限无效'); quotaLimit = maxStorageBytes; },
    getQuota() { return quotaLimit; }
  };
}

// worker 线程入口：窄 JSON 请求，串行执行；每条都回 requestId。
function startWorker() {
  const { parentPort, workerData } = require('node:worker_threads');
  const core = createStoreCore({ root: workerData.root });
  if (Number.isSafeInteger(workerData.maxStorageBytes) && workerData.maxStorageBytes > 0) core.setQuota(workerData.maxStorageBytes);
  parentPort.postMessage({ id: 0, ok: true, ready: true });
  let chain = Promise.resolve();
  parentPort.on('message', message => {
    const { id, method, params } = message || {};
    if (typeof id !== 'number' || typeof method !== 'string') return;
    chain = chain.then(() => {
      try {
        if (typeof core[method] !== 'function' || method === 'setQuota' || method === 'close') throw new Error('未知存储操作');
        const result = core[method](...(Array.isArray(params) ? params : [params]));
        parentPort.postMessage({ id, ok: true, result: serialize(result) });
      } catch (error) {
        parentPort.postMessage({ id, ok: false, error: { code: error?.code || 'STORE_ERROR', message: error?.message || '存储失败' } });
      }
    });
  });
}

// Buffer 不能直接过 postMessage 的 JSON 语义；二进制走 ArrayBuffer，其余原样。
function serialize(value) {
  if (Buffer.isBuffer(value)) return { __bytes: value.buffer.slice(value.byteOffset, value.byteOffset + value.byteLength) };
  if (value instanceof Uint8Array) return { __bytes: value.buffer.slice(value.byteOffset, value.byteOffset + value.byteLength) };
  if (Array.isArray(value)) return value.map(serialize);
  if (value && typeof value === 'object') {
    const out = {};
    for (const [key, item] of Object.entries(value)) out[key] = serialize(item);
    return out;
  }
  return value;
}

module.exports = { createStoreCore, INLINE_LIMIT, DB_FILE, BLOB_DIR, PENDING_DIR, PANEL_FILE, PANEL_DIR };

if (!require('node:worker_threads').isMainThread && require('node:worker_threads').workerData?.root) startWorker();
