'use strict';
// 引导页专用桥：只开放三个动作，别的一概不给。
const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('welcome', {
  state: () => ipcRenderer.invoke('welcome:state'),
  apply: payload => ipcRenderer.invoke('welcome:apply', payload),
  skip: () => ipcRenderer.invoke('welcome:skip'),
});
