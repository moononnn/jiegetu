import {test} from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import {createAutoScrollSession} from '../core/auto-scroll-session.mjs';
import {createScene} from './fixtures/auto-scenes.mjs';

test('模板预算不足属于已知未核实区域，立即作废检查点且本场不再恢复为可信快照',()=>{
 const width=1000,base=createScene({top:32,bottom:48,bodyHeight:1720,offsets:[0,350,700]});
 const paint=im=>{
  const data=new Uint8ClampedArray(width*im.height*4);
  for(let y=0;y<im.height;y++){
   const row=im.data.subarray(y*im.width*4,(y+1)*im.width*4);
   for(let x=0;x<width;x+=im.width)data.set(row.subarray(0,Math.min(im.width,width-x)*4),(y*width+x)*4);
  }
  for(let y=400;y<1100;y++)for(let x=250;x<650;x++)data.set([200,20,20,255],(y*width+x)*4);
  return {width,height:im.height,data};
 };
 const evidence=[],session=createAutoScrollSession(paint(base.seedFrame),{onEvidence:(revision,reason)=>evidence.push({revision,reason})});
 let update;
 for(let i=1;i<base.frames.length;i++)update=session.accept(paint(base.frames[i].image),i*50);
 assert.equal(update.autoEvidence.fixedStopReason,'mask-budget','必须真正碰到模板点数预算，不用模拟字段');
 assert.equal(session.checkpoint(),null,'旧实现会导出2500像素并带已知未核实的固定物');
 assert.ok(evidence.some(e=>e.reason==='mask-budget'&&e.revision>0));
 session.accept(paint(base.frames.at(-1).image),200);
 assert.equal(session.checkpoint(),null,'静止或后续帧不能把未修复的旧区域重新认证');
 // 预算耗尽只是“不宣称完整”，不是“停止输出”：静止帧与收尾都必须给出完整原像素 + complete:false + 提示。
 const still=session.accept(paint(base.frames.at(-1).image),250);
 assert.equal(still.complete,false,'预算耗尽后静止帧不能宣称完整');
 assert.equal(still.height,base.height+base.offsets.at(-1),'静止帧仍按已接满高度给图，不截短');
 const done=session.finish();
 assert.equal(done.complete,false,'预算耗尽后收尾不能宣称完整');
 assert.ok(done.warning,'必须带出可见提示，不能静默宣称完整');
 assert.equal(done.height,base.height+base.offsets.at(-1),'原像素完整输出，不用截短冒充');
 assert.equal(done.data.length,done.height*width*4);
 assert.deepEqual(done.missingRanges,[],'没有证据就不伪造缺口矩形');
 session.clear();
});

// 分段检查点协议的 VM 桩：只实现 worker 现在真正调用的 checkpointParts()（正文/页尾各自独立精确数组），
// 不再提供已停用的整张 checkpoint()；每份快照都是新分配的独立数组，与真实会话的持有语义一致。
const kindOf=value=>Object.prototype.toString.call(value);
function runWorker({frames,create}){
 const source=fs.readFileSync(new URL('../renderer/scroll-match-worker.mjs',import.meta.url),'utf8').replace(/^import[^\n]*\n/,'');
 const packets=[],self={postMessage:(packet,transfer)=>packets.push({packet,transfer:transfer??[]})};
 vm.runInNewContext(source,{self,performance:{now:()=>0},ANALYSIS_BUDGET_MS:4000,
  createAutoScrollSession:create});
 self.onmessage({data:{type:'init',image:{}}});
 for(let id=1;id<=frames;id++)self.onmessage({data:{type:'frame',id,image:{},atMs:id*50}});
 return packets;
}
function assertPartsCheckpoint(sample,{seq,width,height,bodyRows,footerRows}){
 const {checkpoint}=sample.packet;
 assert.equal(checkpoint.kind,'full','主端尚未 ack 基底前只能发完整快照，不能发增量');
 assert.equal(checkpoint.seq,seq,'检查点序号必须逐份递增');
 assert.equal(checkpoint.width,width);assert.equal(checkpoint.height,height);
 assert.equal(checkpoint.bodyRows,bodyRows);assert.equal(checkpoint.footerRows,footerRows);
 assert.equal(kindOf(checkpoint.body),'[object Uint8ClampedArray]','正文以 Uint8ClampedArray 交出');
 assert.equal(checkpoint.body.byteOffset,0);assert.equal(checkpoint.body.byteLength,bodyRows*width*4);
 assert.equal(checkpoint.body.buffer.byteLength,checkpoint.body.byteLength,'正文底层必须是精确大小的独立数组');
 if(footerRows===0){
  assert.equal(checkpoint.footer,null,'无页尾时 footer 必须是 null');
  assert.equal(sample.transfer.length,1,'无页尾时只 transfer 一块');
  assert.equal(sample.transfer[0],checkpoint.body.buffer,'无页尾时 transfer 的就是正文底层');
 }else{
  assert.equal(kindOf(checkpoint.footer),'[object Uint8ClampedArray]','页尾以 Uint8ClampedArray 交出');
  assert.equal(checkpoint.footer.byteOffset,0);assert.equal(checkpoint.footer.byteLength,footerRows*width*4);
  assert.equal(checkpoint.footer.buffer.byteLength,checkpoint.footer.byteLength,'页尾底层必须是精确大小的独立数组');
  assert.notEqual(checkpoint.body.buffer,checkpoint.footer.buffer,'正文与页尾不能共用底层 buffer');
  assert.equal(sample.transfer.length,2,'正文与页尾两块分别 transfer');
  assert.equal(sample.transfer[0],checkpoint.body.buffer);assert.equal(sample.transfer[1],checkpoint.footer.buffer);
 }
}

test('Worker在零新增高度的新证据修复帧补发检查点，同版本静止帧不重复拷贝',()=>{
 const source=fs.readFileSync(new URL('../renderer/scroll-match-worker.mjs',import.meta.url),'utf8').replace(/^import[^\n]*\n/,'');
 // 协议断言：worker 只讲分段检查点 checkpointParts()，不再回调已停用的整张 checkpoint()。
 assert.match(source,/session\.checkpointParts\(\)/,'worker 必须走分段检查点协议');
 assert.doesNotMatch(source,/session\.checkpoint\(\)/,'worker 不应回退旧的整张检查点接口');
 const width=16,height=80,footerRows=16,bodyRows=height-footerRows;
 let frame=0,revision=0,checkpointCalls=0,options;
 const session={stats:()=>({}),clear(){},
  accept(){frame++;if(frame===2){revision=1;options.onEvidence(revision);}
   return {added:frame===1?16:0,complete:true,height,capturedHeight:height,autoEvidence:{evidenceRevision:revision}};},
  checkpointParts(){checkpointCalls++;
   return {width,height,bodyRows,footerRows,footerHeight:footerRows,
    body:new Uint8ClampedArray(bodyRows*width*4),
    footer:footerRows>0?new Uint8ClampedArray(footerRows*width*4):null,
    evidenceRevision:revision,trusted:height,trustedCeiling:0,mutation:0};}};
 const packets=runWorker({frames:3,create:(_seed,opts)=>{options=opts;return session;}});
 const samples=packets.filter(p=>p.packet.type==='sample');
 assert.equal(packets.filter(p=>p.packet.type==='error').length,0,'分段协议桩不应把样本打回错误出口');
 assert.equal(samples.length,3);
 assert.ok(samples[0].packet.checkpoint);
 assert.equal(samples[0].packet.checkpoint?.evidenceRevision,0);
 assert.equal(samples[1].packet.added,0);assert.equal(samples[1].packet.checkpoint?.evidenceRevision,1);
 assert.equal(samples[2].packet.checkpoint,undefined);assert.equal(checkpointCalls,2);
 assert.ok(packets.findIndex(p=>p.packet.type==='evidence-invalidated')<packets.indexOf(samples[1]),'证据作废通知必须先于修复帧样本送达');
 assertPartsCheckpoint(samples[0],{seq:1,width,height,bodyRows,footerRows});
 assertPartsCheckpoint(samples[1],{seq:2,width,height,bodyRows,footerRows});
});

test('Worker无页尾分段检查点只 transfer 正文，footer 保持 null',()=>{
 const width=24,height=80,footerRows=0,bodyRows=height;
 let checkpointCalls=0;
 const session={stats:()=>({}),clear(){},
  accept(){return {added:16,complete:true,height,capturedHeight:height,autoEvidence:{evidenceRevision:0}};},
  checkpointParts(){checkpointCalls++;
   return {width,height,bodyRows,footerRows,footerHeight:0,
    body:new Uint8ClampedArray(bodyRows*width*4),footer:null,
    evidenceRevision:0,trusted:height,trustedCeiling:0,mutation:0};}};
 const packets=runWorker({frames:1,create:()=>session});
 assert.equal(packets.filter(p=>p.packet.type==='error').length,0,'分段协议桩不应把样本打回错误出口');
 const samples=packets.filter(p=>p.packet.type==='sample');
 assert.equal(samples.length,1);
 assert.equal(checkpointCalls,1);
 assertPartsCheckpoint(samples[0],{seq:1,width,height,bodyRows,footerRows});
});
