'use strict';
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

const dispatched = [];
const fetchCalls = [];
let fetchHandler = async () => ({ ok: true, text: async () => '{}' });
let receiveMessage;
const windowStub = {
  location: { search: '', origin: 'http://example.test' },
  localStorage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
  addEventListener: (type, handler) => { if (type === 'message') receiveMessage = handler; },
  dispatchEvent: (ev) => { dispatched.push(ev.data); },
  setInterval: () => 0,
  open: () => {},
};
const documentStub = {
  body: null,
  documentElement: null,
  addEventListener: () => {},
  getElementById: () => null,
  querySelector: () => null,
  visibilityState: 'visible',
  activeElement: null,
};
const context = vm.createContext({
  window: windowStub,
  document: documentStub,
  console,
  URLSearchParams,
  MessageEvent: class {
    constructor(type, init) {
      this.type = type;
      this.data = init && init.data;
    }
  },
  fetch: (...args) => {
    fetchCalls.push(args[0]);
    return fetchHandler(...args);
  },
});
vm.runInContext(fs.readFileSync(process.argv[2], 'utf8'), context);
const run = (expr) => vm.runInContext(expr, context);
const jsonRes = (status, payload) => ({
  ok: status >= 200 && status < 300,
  text: async () => JSON.stringify(payload),
});
// Each step verifies the HTTP traffic and then inspects the applied UI state.
async function step(expression, responses, expectedURLs, expectedVersion) {
  fetchCalls.length = 0;
  let index = 0;
  fetchHandler = async () => responses[index++];
  await run(expression);
  assert.deepStrictEqual(fetchCalls, expectedURLs);
  assert.strictEqual(run('hostLastVersion'), expectedVersion);
}

async function main() {
  const snap = './api/snapshot', version = './api/version', action = './api/action';
  const v1 = jsonRes(200, { ok: true, version: 'v1' });
  const v2 = jsonRes(200, { ok: true, version: 'v2' });
  const unavailable = jsonRes(503, { ok: false, error: 'unavailable' });
  await step('hostFetchSnapshot()', [v1], [snap], 'v1');
  await step('hostPollVersion()', [v2, unavailable], [version, snap], 'v1');
  await step('hostPollVersion()', [v2, v2], [version, snap], 'v2');

  const requests = [];
  fetchHandler = () => new Promise(resolve => requests.push(resolve));
  const older = run('hostFetchSnapshot()');
  const newer = run('hostFetchSnapshot()');
  requests[1](jsonRes(200, { version: 'v4' }));
  await newer;
  requests[0](jsonRes(200, { version: 'v3' }));
  await older;
  assert.strictEqual(run('hostLastVersion'), 'v4');
  assert.strictEqual(dispatched.filter(m => m.type === 'snapshot').pop().data.version, 'v4');

  const post = 'hostPostAction({ type: "node.create" })';
  await step(post, [jsonRes(200, { ok: true, snapshot: {version: 'v5'} })], [action], 'v5');
  const committed = jsonRes(200, { ok: true, toast: 'saved', snapshot_error: 'unavailable' });
  await step(post, [committed, unavailable], [action, snap], 'v5');
  assert(dispatched.some(m => m.type === 'toast' && m.message === 'saved'));

  run("state.snap = {root: '/workspace', ui_ssh_host: 'configured'}; hostCopyText = async () => false; showToast = () => {};");
  let target;
  windowStub.open = url => { target = url; };
  const open = () => run("hostOpenDiffInIDE({file: 'part#2?/notes %.go', line: 8})");
  const path = '/workspace/part%232%3F/notes%20%25.go:8';
  open();
  assert.strictEqual(target, 'vscode://vscode-remote/ssh-remote+configured' + path);
  windowStub.location.search = '?sshHost=remote-ssh-discovered:initial';
  open();
  assert.strictEqual(target, 'vscode://vscode-remote/ssh-remote+initial' + path);
  for (const sshHost of ['remote-ssh:updated', '']) {
    receiveMessage({ origin: windowStub.location.origin, data: { type: 'reqboard.sshHost', sshHost } });
    open();
    assert.strictEqual(target, (sshHost ? 'vscode://vscode-remote/ssh-remote+updated' : 'vscode://file') + path);
  }
}
main().catch(err => { console.error(err); process.exitCode = 1; });
