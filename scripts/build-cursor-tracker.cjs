'use strict';
// 视频录制的指针追踪小工具：只用到本机 Framework 编译器，不涉及 Windows SDK / WGC。
// 打包白名单里有它（native/cursor-tracker.exe），没构建时发布预检会直接报缺文件。
const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

function build() {
  if (process.platform !== 'win32') throw new Error('原生组件只能在 Windows 构建');
  const windows = process.env.WINDIR || process.env.SystemRoot;
  const csc = path.join(windows, 'Microsoft.NET', 'Framework64', 'v4.0.30319', 'csc.exe');
  if (!fs.existsSync(csc)) throw new Error('缺少本机 Framework 编译器；没有尝试安装');
  const root = path.resolve(__dirname, '..');
  const output = path.join(root, 'native/cursor-tracker.exe');
  const result = spawnSync(csc, ['/nologo', '/utf8output', '/optimize+', '/platform:x64', '/target:exe',
    `/out:${output}`, path.join(root, 'native/cursor-tracker.cs')], { windowsHide: true, encoding: 'utf8', timeout: 30000 });
  if (result.error || result.status !== 0 || !fs.existsSync(output)) {
    throw new Error(result.error?.message || result.stdout || result.stderr || '追踪组件构建没有生成有效产物');
  }
  return output;
}

if (require.main === module) {
  try { console.log(build()); } catch (error) { console.error(error.message); process.exitCode = 1; }
}
module.exports = { build };
