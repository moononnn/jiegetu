/* 文件式图片的派生图：资源管理器复制图片时，剪贴板只给一串路径（CF_HDROP），
   一个像素都不带，条目只能记成“文件”。这里按路径另存两样东西：
   - thumb：列表封面，长边 512，只影响看得见的样子；
   - backup：原文件被挪走/删掉之后还能拿出来用的副本，长边 2048。
   原文件一直在的时候，看大图、进编辑、复制一律读原图，这两样都不参与。
   编码按透明分：有透明通道的留 PNG（透明不能丢），没有的走 JPEG。 */
'use strict';

const fs = require('node:fs/promises');
const model = require('../core/clipboard-model.cjs');

const THUMB_LONG_EDGE = 512;
const THUMB_QUALITY = 82;
const BACKUP_LONG_EDGE = 2048;
const BACKUP_QUALITY = 88;
const THUMB_SOURCE_MAX_BYTES = 40 * 1024 * 1024;
// 副本再大就不值当了：一张原图通常也就几兆，副本不该超过它太多。
const BACKUP_MAX_BYTES = 6 * 1024 * 1024;
// 系统缩略图偶尔会久等，等不到就当没有；一张封面不能把这次复制堵在入库前。
const THUMB_WAIT_MS = 3000;

const isPng = bytes => bytes.length > 8 && bytes[0] === 0x89 && bytes.toString('ascii', 1, 4) === 'PNG';
const isJpeg = bytes => bytes.length > 3 && bytes[0] === 0xff && bytes[1] === 0xd8;

function createFileDerive({ nativeImage, longEdge = THUMB_LONG_EDGE,
  backupEdge = BACKUP_LONG_EDGE, maxSourceBytes = THUMB_SOURCE_MAX_BYTES,
  maxBackupBytes = BACKUP_MAX_BYTES, waitMs = THUMB_WAIT_MS } = {}) {
  if (!nativeImage) throw new Error('缺少图像模块');

  function resizeTo(image, edge) {
    const size = image.getSize();
    const longest = Math.max(size.width, size.height);
    if (!longest || longest <= edge) return image;
    const scale = edge / longest;
    return image.resize({ width: Math.max(1, Math.round(size.width * scale)),
      height: Math.max(1, Math.round(size.height * scale)), quality: 'good' });
  }

  // 透明通道判断：BGRA 每个像素第 4 字节是 alpha，压在 512 的图上做，不遍历原图。
  function hasAlpha(image) {
    let bitmap;
    try { bitmap = image.toBitmap(); } catch { return true; }
    for (let i = 3; i < bitmap.length; i += 4) if (bitmap[i] !== 255) return true;
    return false;
  }

  function encode(image, transparent, quality) {
    if (transparent) return image.toPNG();
    const jpeg = image.toJPEG(quality);
    return jpeg && jpeg.length ? jpeg : image.toPNG();
  }

  function readImage(file) {
    try {
      const image = nativeImage.createFromPath(file);
      if (image && !image.isEmpty()) return image;
    } catch { /* 落到系统缩略图。 */ }
    return undefined;
  }

  async function resolveImage(file) {
    const direct = readImage(file);
    if (direct) return direct;
    try {
      const image = await Promise.race([
        nativeImage.createThumbnailFromPath(file, { width: longEdge, height: longEdge }),
        new Promise(resolve => setTimeout(() => resolve(undefined), waitMs))
      ]);
      if (image && !image.isEmpty()) return image;
    } catch { /* 拿不到就是没有。 */ }
    return undefined;
  }

  // 返回 { thumb, backup }，读不到就返回空对象，不假装成功。
  async function deriveFor(paths) {
    const images = model.imageFilesOf(paths);
    if (!images.length) return {};
    const first = images[0];
    let stat;
    try { stat = await fs.stat(first); } catch { return {}; }
    if (!stat.isFile() || !stat.size || stat.size > maxSourceBytes) return {};

    const source = await resolveImage(first);
    if (!source) return {};
    const size = source.getSize();
    if (!size.width || !size.height) return {};

    const small = resizeTo(source, longEdge);
    const transparent = hasAlpha(small);

    const thumb = encode(small, transparent, THUMB_QUALITY);
    const result = {};
    if (thumb && thumb.length) result.thumb = thumb;

    // 原图本来就比长边小：副本给原样的那一份，不再二次压缩。
    const backupImage = resizeTo(source, backupEdge);
    const backup = encode(backupImage, transparent, BACKUP_QUALITY);
    if (backup && backup.length && backup.length <= maxBackupBytes) result.backup = backup;
    return result;
  }

  // 剪贴板事件 → 入库。只有“整条就是一份文件列表”才考虑派生图，图文混排照旧。
  async function ingest(parts, { store, source = '外部复制' } = {}) {
    if (!store) throw new Error('缺少剪贴板存储');
    const entries = Array.isArray(parts?.entries) ? parts.entries : [];
    const onlyFiles = entries.length === 1 && entries[0] && entries[0].key === 'files';
    let derived = {};
    if (onlyFiles) {
      try { derived = await deriveFor(entries[0].paths || []); } catch { derived = {}; }
    }
    return store.addEntry({ entries, assetHash: parts?.assetHash,
      thumb: derived.thumb, backup: derived.backup, source: parts?.source || source });
  }

  return { deriveFor, ingest };
}

module.exports = { createFileDerive, isPng, isJpeg,
  THUMB_LONG_EDGE, BACKUP_LONG_EDGE, THUMB_SOURCE_MAX_BYTES, BACKUP_MAX_BYTES };