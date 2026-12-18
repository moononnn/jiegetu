const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');

const preload = fs.readFileSync(path.join(__dirname, 'nested_escape_preload.js'), 'utf8');
function setup() {
  const calls = [];
  let signal, key;
  const window = {
    mygo: {
      on(name, fn) { assert.equal(name, 'nested-escape:signal'); signal = fn; },
      call(name, token) { calls.push([name, token]); return Promise.resolve(true); }
    },
    addEventListener(name, fn, capture) {
      assert.equal(name, 'keydown'); assert.equal(capture, true); assert.equal(key, undefined); key = fn;
    },
    removeEventListener(name, fn) { assert.equal(fn, key); key = undefined; }
  };
  vm.runInNewContext(preload, { window });
  return {
    calls, signal,
    press(extra = {}) {
      let blocked = 0;
      key?.({ key: 'Escape', preventDefault() { blocked++; }, stopImmediatePropagation() { blocked++; }, ...extra });
      return blocked === 2;
    }
  };
}

test('只有准备期间的单独 Esc 取消叠层，长按、输入法、组合键不重复触发', () => {
  const { signal, press, calls } = setup();
  assert.equal(press(), false);
  signal({ stage: 'arm', token: 'a', seq: 1 });
  for (const extra of [{ctrlKey:true}, {altKey:true}, {shiftKey:true}, {metaKey:true}, {isComposing:true}, {key:'Enter'}]) {
    assert.equal(press(extra), false);
  }
  assert.equal(press(), true);
  assert.equal(press({repeat:true}), true);
  assert.deepEqual(calls, [['nestedEscape.Cancel', 'a']]);
  signal({ stage: 'disarm', token: 'a', seq: 1 });
  assert.equal(press(), false);
});

test('旧挂起信号、迟到的解除信号都不改变新一层的 Esc', () => {
  const { signal, press, calls } = setup();
  signal({ stage: 'disarm', token: 'a', seq: 1 });
  signal({ stage: 'arm', token: 'a', seq: 1 });
  assert.equal(press(), false);
  signal({ stage: 'arm', token: 'b', seq: 2 });
  signal({ stage: 'disarm', token: 'a', seq: 1 });
  assert.equal(press(), true);
  assert.deepEqual(calls, [['nestedEscape.Cancel', 'b']]);
});
