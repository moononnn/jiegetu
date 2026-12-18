// 叠截准备期的通用预载：父层在等子层加载时，临时替它截下 Escape。
//
// 平时什么都不做：只有主进程给这页发来 nested-escape:signal（stage=arm）时，
// 才在 window 捕获阶段装一个临时 keydown；disarm 一到就把键还给页面。
// 不注册全局键，也不改页面自己的 keydown。
(() => {
  if (window.__jiegeNestedEscape) return;

  let current = null; // { seq, token, onKeyDown }
  let latestSeq = 0;  // 装/摘信号按序排队：迟到的旧信号一律丢弃

  const call = (token) => {
    try {
      const bridge = window.mygo;
      if (!bridge || typeof bridge.call !== 'function') return Promise.resolve(false);
      return Promise.resolve(bridge.call('nestedEscape.Cancel', token)).catch(() => false);
    } catch (error) {
      return Promise.resolve(false);
    }
  };

  const detach = () => {
    if (!current) return false;
    window.removeEventListener('keydown', current.onKeyDown, true);
    current = null;
    return true;
  };

  const hook = {
    arm(seq, token) {
      if (typeof seq !== 'number' || typeof token !== 'string' || !token) return false;
      // 晚到的旧挂起不能把已经还回去的键重新截回来。
      if (seq <= latestSeq) return false;
      latestSeq = seq;
      detach();
      const onKeyDown = (event) => {
        if (event.key !== 'Escape' || event.isComposing) return;
        if (event.ctrlKey || event.altKey || event.metaKey || event.shiftKey) return;
        // 挂起期间这一下 Esc 只归「撤掉这次叠加」：压住页面自己的退出/关闭语义。
        event.preventDefault();
        event.stopImmediatePropagation();
        if (event.repeat) return;
        const armed = current;
        if (!armed || armed.token !== token) return;
        void call(token).then((accepted) => {
          // 主进程不认（子层已经 Ready、这次挂起也结束了）就把键还给页面。
          if (accepted !== true && current === armed) detach();
        });
      };
      window.addEventListener('keydown', onKeyDown, true);
      current = { seq, token, onKeyDown };
      return true;
    },

    disarm(seq, token) {
      if (typeof seq === 'number' && seq < latestSeq) return false;
      if (typeof seq === 'number') latestSeq = seq;
      if (!current) return false;
      if (typeof token === 'string' && token && current.token !== token) return false;
      return detach();
    },

    get token() { return current ? current.token : ''; },
  };

  window.__jiegeNestedEscape = hook;

  const bridge = window.mygo;
  if (!bridge || typeof bridge.on !== 'function') return;
  bridge.on('nested-escape:signal', (signal) => {
    if (!signal) return;
    if (signal.stage === 'arm') hook.arm(signal.seq, signal.token);
    else if (signal.stage === 'disarm') hook.disarm(signal.seq, signal.token);
  });
})();
