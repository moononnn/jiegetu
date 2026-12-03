'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const { checkEditSize, decodeEditedImage } = require('../main/edited-image.cjs');
function header(width=20,height=30) {
  const bytes=Buffer.alloc(33);Buffer.from([137,80,78,71,13,10,26,10]).copy(bytes);
  bytes.writeUInt32BE(13,8);bytes.write('IHDR',12);bytes.writeUInt32BE(width,16);bytes.writeUInt32BE(height,20);return bytes;
}
test('编辑容量独立守界，不扩大截图原有额度',()=>{
  checkEditSize({width:4000,height:4000});checkEditSize({width:1,height:30000});
  for(const size of [undefined,{width:0,height:1},{width:NaN,height:2},{width:1.5,height:2},{width:1,height:30001},{width:4001,height:4000}])assert.throws(()=>checkEditSize(size),/容量/);
});
test('编辑PNG可接受有偏移的字节视图，校验前不复制大缓冲',()=>{
  const padded=Buffer.concat([Buffer.alloc(9),header(),Buffer.alloc(7)]);let decoded;
  const result=decodeEditedImage(padded.subarray(9,-7),{width:20,height:30},{createFromBuffer:bytes=>{decoded=bytes;return{isEmpty:()=>false,getSize:()=>({width:20,height:30})};}});
  assert.equal(decoded.length,33);assert.equal(decoded.readUInt32BE(16),20);assert.equal(result.isEmpty(),false);
});
test('编辑PNG的头、类型、尺寸和真实解码均失败关闭，不返回原图',()=>{
  const expected={width:20,height:30}, image={createFromBuffer:()=>{throw new Error('not reached');}};
  const signature=header();signature[0]=0;const ihdr=header();ihdr.write('IDAT',12);
  for(const value of [undefined,{},new Array(33).fill(0),new Uint16Array(33),new DataView(new ArrayBuffer(33)),signature,ihdr,header(21,30)])assert.throws(()=>decodeEditedImage(value,expected,image),/未输出原图/);
  assert.throws(()=>decodeEditedImage(header(),expected,{createFromBuffer:()=>({isEmpty:()=>true})}),/未输出原图/);
  assert.throws(()=>decodeEditedImage(header(),expected,{createFromBuffer:()=>({isEmpty:()=>false,getSize:()=>({width:20,height:31})})}),/未输出原图/);
});
