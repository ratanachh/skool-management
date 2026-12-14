// Push and notificationclick paths of static/js/sw.js, run in a stub worker scope.
// Run: node --test test/pwa/ (also run by the Go test TestServiceWorker_PushAndScriptTestsInNode).
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const ORIGIN = 'https://school.example';
const source = fs.readFileSync(path.join(__dirname, '../../static/js/sw.js'), 'utf8');

function loadWorker({ windows = [] } = {}) {
  const listeners = {};
  const shown = [];
  const opened = [];
  const network = [];
  const self = {
    location: new URL(ORIGIN + '/sw.js'),
    navigator: { language: 'en' },
    addEventListener: (type, fn) => { listeners[type] = fn; },
    skipWaiting: () => Promise.resolve(),
    registration: { showNotification: (title, options) => { shown.push({ title, options }); return Promise.resolve(); } },
    clients: {
      claim: () => Promise.resolve(),
      matchAll: () => Promise.resolve(windows),
      openWindow: (url) => { opened.push(url); return Promise.resolve(null); },
    },
  };
  const caches = new Proxy({}, { get: (_, name) => () => { network.push('caches.' + String(name)); return Promise.resolve([]); } });
  const fetch = (...args) => { network.push('fetch ' + args[0]); return Promise.reject(new Error('no network')); };
  vm.runInNewContext(source, { self, caches, fetch, URL, Request: function Request() {}, Promise, console });
  return { listeners, shown, opened, network };
}

async function dispatch(listener, event) {
  const waits = [];
  event.waitUntil = (p) => waits.push(p);
  listener(event);
  await Promise.all(waits);
}

const pushEvent = (payload) => ({
  data: payload === undefined ? null : { json: () => (typeof payload === 'string' ? JSON.parse(payload) : payload) },
});

test('a push shows the localized title and body and keeps the relative URL', async () => {
  const w = loadWorker();
  await dispatch(w.listeners.push, pushEvent({
    type: 'attendance.absent', url: '/parent/children/st1/attendance',
    title: 'ព័ត៌មានថ្មីអំពីវត្តមាន', body: 'វត្តមានថ្ងៃនេះត្រូវបានកត់ត្រា។',
  }));
  assert.strictEqual(w.shown.length, 1);
  assert.strictEqual(w.shown[0].title, 'ព័ត៌មានថ្មីអំពីវត្តមាន');
  assert.strictEqual(w.shown[0].options.body, 'វត្តមានថ្ងៃនេះត្រូវបានកត់ត្រា។');
  assert.strictEqual(w.shown[0].options.tag, 'attendance.absent');
  assert.deepStrictEqual(JSON.parse(JSON.stringify(w.shown[0].options.data)), { url: '/parent/children/st1/attendance' });
  assert.deepStrictEqual(w.network, [], 'a push fetches and caches nothing');
});

test('a push without data or with a broken payload shows nothing', async () => {
  for (const event of [pushEvent(undefined), pushEvent('{not json'), pushEvent({ url: '/' }), pushEvent({ title: '' })]) {
    const w = loadWorker();
    await dispatch(w.listeners.push, event);
    assert.strictEqual(w.shown.length, 0);
  }
});

test('a push URL that leaves the site becomes /', async () => {
  for (const url of ['//evil.example/x', '/\\evil.example', 'https://evil.example/', 'javascript:alert(1)', '/\t/evil.example', 'parent/x', 42, null]) {
    const w = loadWorker();
    await dispatch(w.listeners.push, pushEvent({ type: 'notice.posted', title: 'New school notice', url }));
    assert.strictEqual(w.shown[0].options.data.url, '/', 'url ' + String(url));
  }
});

test('a tap with no window open opens the page in a new one', async () => {
  const w = loadWorker();
  let closed = false;
  await dispatch(w.listeners.notificationclick, {
    notification: { close: () => { closed = true; }, data: { url: '/student/grades?exam=e1' } },
  });
  assert.ok(closed);
  assert.deepStrictEqual(w.opened, [ORIGIN + '/student/grades?exam=e1']);
  assert.deepStrictEqual(w.network, []);
});

test('a tap focuses an open window of the app and takes it to the page', async () => {
  const navigated = [];
  let focused = 0;
  const win = { url: ORIGIN + '/parent/', focus() { focused++; return Promise.resolve(win); }, navigate(url) { navigated.push(url); return Promise.resolve(win); } };
  const other = { url: 'https://other.example/', focus() { throw new Error('must not touch another site'); }, navigate() { throw new Error('no'); } };
  const w = loadWorker({ windows: [other, win] });
  await dispatch(w.listeners.notificationclick, { notification: { close() {}, data: { url: '/parent/children/st1/tuition' } } });
  assert.deepStrictEqual(navigated, [ORIGIN + '/parent/children/st1/tuition']);
  assert.strictEqual(focused, 1);
  assert.deepStrictEqual(w.opened, []);
});

test('a window that may not take focus still goes to the page', async () => {
  const navigated = [];
  const win = { url: ORIGIN + '/parent/', focus() { return Promise.reject(new Error('not allowed')); }, navigate(url) { navigated.push(url); return Promise.resolve(win); } };
  const w = loadWorker({ windows: [win] });
  await dispatch(w.listeners.notificationclick, { notification: { close() {}, data: { url: '/parent/children' } } });
  assert.deepStrictEqual(navigated, [ORIGIN + '/parent/children']);
  assert.deepStrictEqual(w.opened, []);
});

test('a tap on a notification with an off-site URL opens /', async () => {
  for (const url of ['//evil.example', 'https://evil.example/login', undefined]) {
    const w = loadWorker();
    await dispatch(w.listeners.notificationclick, { notification: { close() {}, data: url === undefined ? undefined : { url } } });
    assert.deepStrictEqual(w.opened, [ORIGIN + '/'], 'url ' + String(url));
  }
});
