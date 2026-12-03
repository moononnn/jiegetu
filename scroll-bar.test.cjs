'use strict';
const {test}=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const tick=()=>new Promise(resolve=>setImmediate(resolve));
function harness(){
 const nodes=Object.fromEntries(['height','message','finish','cancel','reference','reference-title','reference-image'].map(id=>[id,{textContent:'',disabled:id==='finish',hidden:false,attrs:{},setAttribute(k,v){this.attrs[k]=v;},getAttribute(k){return this.attrs[k];},removeAttribute(k){delete this.attrs[k];},click(){if(!this.disabled)return this.onclick?.();}}]));
 let status,finishes=0,cancels=0,toggles=0;const listeners={};
 const api={onStatus:fn=>{status=fn;},state:async()=>({message:'正常采集',canFinish:true}),toggleCapture:async()=>{toggles++;throw new Error('日常浮条不得调用诊断开关');},finish:async()=>{finishes++;},cancel:async()=>{cancels++;}};
 vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../renderer/scroll-bar.js'),'utf8'),{document:{querySelector:selector=>nodes[selector.slice(1)],addEventListener:(name,fn)=>{listeners[name]=fn;}},window:{scrollBar:api}});
 return {nodes,api,status:s=>status(s),finishes:()=>finishes,cancels:()=>cancels,toggles:()=>toggles,listeners};
}
test('日常浮条仅完成和取消，无暂停节点或遗留绑定，也不调用诊断开关',async()=>{
 const h=harness();await tick();const html=fs.readFileSync(path.join(__dirname,'../renderer/scroll-bar.html'),'utf8');
 assert.deepEqual([...html.matchAll(/<button\b[^>]*id="([^"]+)"/g)].map(m=>m[1]),['finish','cancel']);
 assert.doesNotMatch(html,/capture-toggle|暂停取屏|恢复取屏|\btitle=/);
 assert.doesNotMatch(fs.readFileSync(path.join(__dirname,'../renderer/scroll-bar.js'),'utf8'),/captureToggle|captureBusy|pausedMessage|toggleCapture/);
 assert.equal(h.nodes.finish.disabled,false);assert.equal(h.toggles(),0);
});
test('完成保留生成中提示、失败后可重试，收尾状态仍禁用完成',async()=>{
 const h=harness();await tick();await h.nodes.finish.onclick();
 assert.equal(h.finishes(),1);assert.equal(h.nodes.finish.disabled,true);assert.match(h.nodes.message.textContent,/正在生成长图/);
 h.api.finish=async()=>{throw new Error('生成失败');};await h.nodes.finish.onclick();assert.equal(h.nodes.finish.disabled,false);assert.match(h.nodes.message.textContent,/生成失败/);
 h.status({message:'合成中',canFinish:false});assert.equal(h.nodes.finish.disabled,true);
});
test('增长像素与阶段文案照常显示，旧诊断状态不会重新引入暂停界面',async()=>{
 const h=harness();await tick();assert.equal(h.nodes.height.textContent,'已新增 0 像素');
 for(const state of [{added:12345,message:'继续滚动',canFinish:true},{added:12345,message:'诊断中',canFinish:true,capturePaused:true},{added:12345,message:'合成中',canFinish:false}]){
  h.status(state);assert.equal(h.nodes.height.textContent,'已新增 12345 像素');assert.equal(h.nodes.message.textContent,state.message);
 }
 assert.equal(h.toggles(),0);assert.equal(h.nodes.message.title,undefined);
});
test('大幅参照保留起始和最后接上的含义，越界或解码失败仍隐藏',async()=>{
 const h=harness();await tick();const reference={width:960,height:320,dataUrl:'data:image/png;base64,Yg=='};
 h.status({added:0,message:'准备',canFinish:true,reference});assert.equal(h.nodes.reference.hidden,false);assert.match(h.nodes['reference-title'].textContent,/起始位置/);
 h.status({added:60,message:'继续滚动',canFinish:true,reference});assert.equal(h.nodes['reference-title'].textContent,'最后接上的位置');
 h.status({added:60,message:'未接上',canFinish:true,reference});assert.match(h.nodes['reference-title'].textContent,/回到这段附近/);
 h.status({added:60,message:'继续',reference:{...reference,width:961}});assert.equal(h.nodes.reference.hidden,true);
 h.status({reference});h.nodes['reference-image'].onerror();assert.equal(h.nodes.reference.hidden,true);
});
test('右键与取消按钮仍请求取消，不调用完成或诊断，且不启用鼠标透传',async()=>{
 const h=harness();await tick();assert.equal(h.listeners.mousemove,undefined);assert.equal(h.listeners.mouseleave,undefined);
 let prevented=false;h.listeners.contextmenu({preventDefault(){prevented=true;}});await tick();await h.nodes.cancel.onclick();
 assert.equal(prevented,true);assert.equal(h.cancels(),2);assert.equal(h.finishes(),0);assert.equal(h.toggles(),0);
});
test('内部诊断桥接保留固定通道，删除日常按钮不扩大IPC权限',()=>{
 let api;const calls=[];const electron={contextBridge:{exposeInMainWorld:(_name,value)=>{api=value;}},ipcRenderer:{invoke:channel=>{calls.push(channel);},on(){},removeListener(){}}};
 vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../main/scroll-bar-preload.cjs'),'utf8'),{require:()=>electron});
 api.toggleCapture();assert.deepEqual(calls,['scroll-bar:toggle-capture']);assert.equal(api.invoke,undefined);assert.equal(api.pointerInteractive,undefined);
});
