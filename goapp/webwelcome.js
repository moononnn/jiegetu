// 首启引导页的预载：只开放三个动作，与原 preload-welcome.cjs 一致。
(() => {
  const bridge = window.mygo;
  if (!bridge) return;
  const call = (method, ...args) => bridge.call(method, ...args);
  window.welcome = {
    state: () => call('welcome.State'),
    apply: (payload) => call('welcome.Apply', payload ?? {}),
    skip: () => call('welcome.Skip'),
  };
})();
