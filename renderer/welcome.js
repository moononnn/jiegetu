'use strict';
// 首次运行引导页的交互。开关状态全部从主进程读回来，页面自己不留第二份。
const desktop = document.getElementById('desktop');
const autolaunch = document.getElementById('autolaunch');
const done = document.getElementById('done');
const closeButton = document.getElementById('close');

const isOn = element => element.getAttribute('aria-checked') === 'true';
const setOn = (element, on) => element.setAttribute('aria-checked', on ? 'true' : 'false');

let portable = false;

(async () => {
  // 默认两件都开，跟安装器的直觉一致；读到的实际状态优先。
  setOn(desktop, true);
  setOn(autolaunch, true);
  try {
    const state = await window.welcome.state();
    portable = state.portable === true;
    // 读到的实际状态优先：没开自启就别默认显示成开的。
    if (typeof state.autoLaunch === 'boolean') setOn(autolaunch, state.autoLaunch);
    // 桌面图标同理：已经有就显示成开。取消勾选不会删已有的。
    if (typeof state.desktopShortcut === 'boolean') setOn(desktop, state.desktopShortcut);
    if (portable) document.getElementById('row-desktop').hidden = true;
  } catch {
    // 读不到就按默认来，不影响继续点。
  }
})();

desktop.addEventListener('click', () => setOn(desktop, !isOn(desktop)));
autolaunch.addEventListener('click', () => setOn(autolaunch, !isOn(autolaunch)));

done.addEventListener('click', async () => {
  if (done.disabled) return;
  done.disabled = true;
  done.textContent = '正在保存…';
  try {
    await window.welcome.apply({
      desktopShortcut: !portable && isOn(desktop),
      autoLaunch: isOn(autolaunch),
    });
  } catch {
    done.disabled = false;
    done.textContent = '就这样开始';
  }
});

closeButton.addEventListener('click', () => { window.welcome.skip(); });
