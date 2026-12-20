// static/js/notifications.js in a stub page: nothing asks for permission on
// load; a tap subscribes and sends the subscription to this site; sign-out puts this device's
// endpoint in the form and ends the subscription in the browser.
// Run: node --test test/pwa/*.test.cjs (also run by TestServiceWorker_PushAndScriptTestsInNode).
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const source = fs.readFileSync(path.join(__dirname, '../../static/js/notifications.js'), 'utf8');
const ENDPOINT = 'https://fcm.googleapis.com/fcm/send/device-1';

// el is a minimal element: classes, attributes and closest() over a fixed ancestor chain.
function el(attrs = {}, parent = null) {
  const classes = new Set(attrs.class ? attrs.class.split(' ') : []);
  const node = {
    parent,
    attrs: { ...attrs },
    children: [],
    disabled: false,
    classList: {
      add: (c) => classes.add(c),
      remove: (c) => classes.delete(c),
      contains: (c) => classes.has(c),
      toggle: (c, force) => {
        const on = force === undefined ? !classes.has(c) : force;
        if (on) classes.add(c); else classes.delete(c);
        return on;
      },
    },
    getAttribute: (n) => (n in node.attrs ? node.attrs[n] : null),
    setAttribute: (n, v) => { node.attrs[n] = String(v); },
    closest(sel) {
      const name = sel.replace(/^\[|\]$/g, '').split('=')[0];
      for (let n = node; n; n = n.parent) if (name in n.attrs) return n;
      return null;
    },
    querySelectorAll(sel) {
      const name = sel.replace(/^\[|\]$/g, '').split('=')[0];
      const out = [];
      const walk = (n) => n.children.forEach((c) => { if (name in c.attrs) out.push(c); walk(c); });
      walk(node);
      return out;
    },
    querySelector(sel) { return node.querySelectorAll(sel)[0] || null; },
    appendChild(child) { child.parent = node; node.children.push(child); return child; },
    hidden: () => classes.has('hidden'),
  };
  if (parent) parent.children.push(node);
  return node;
}

function page({ permission = 'default', subscription = null, keyStatus = 200 } = {}) {
  const root = el({});
  const scope = el({ 'data-notif-scope': '', 'data-notif-base': '/parent/notifications' }, root);
  const turnOn = el({ 'data-notif-when': 'turn-on', 'data-notif-subscribe': '', class: 'hidden' }, scope);
  const on = el({ 'data-notif-when': 'on', class: 'hidden' }, scope);
  const unavailable = el({ 'data-notif-when': 'unavailable', class: 'hidden' }, scope);
  const error = el({ 'data-notif-error': '', class: 'hidden' }, scope);
  const toastEl = el({ 'data-notif-toast': '', 'data-msg-on': 'Notifications are on for this device.', class: 'hidden' }, root);

  const calls = { requestPermission: 0, subscribe: [], fetch: [] };
  let current = subscription;
  const pushManager = {
    getSubscription: () => Promise.resolve(current),
    subscribe: (opts) => {
      calls.subscribe.push(opts);
      current = {
        endpoint: ENDPOINT,
        toJSON: () => ({ endpoint: ENDPOINT, keys: { p256dh: 'BKey', auth: 'secret' } }),
        unsubscribe: () => { current = null; return Promise.resolve(true); },
      };
      notification.permission = 'granted';
      return Promise.resolve(current);
    },
  };
  const registration = { pushManager };
  const notification = { permission, requestPermission: () => { calls.requestPermission++; return Promise.resolve('granted'); } };
  const listeners = {};
  const document = {
    readyState: 'complete',
    addEventListener: (type, fn) => { listeners[type] = fn; },
    querySelectorAll: (sel) => root.querySelectorAll(sel),
    querySelector: (sel) => root.querySelector(sel),
    createElement: () => el({}),
  };
  const fetch = (url, opts = {}) => {
    calls.fetch.push({ url, method: opts.method || 'GET', body: opts.body ? opts.body.toString() : '' });
    if (url === '/api/v1/notification/push/public-key') {
      return Promise.resolve({ ok: keyStatus === 200, status: keyStatus, json: () => Promise.resolve({ success: true, data: { public_key: 'BPub_key-1' } }) });
    }
    return Promise.resolve({ ok: true, status: 204 });
  };
  const window = {
    matchMedia: () => ({ matches: false }),
    navigator: { userAgent: 'Mozilla/5.0 (Linux; Android 14) Chrome/131.0', standalone: false },
    atob: (s) => Buffer.from(s, 'base64').toString('binary'),
    PushManager: function PushManager() {},
    Notification: notification,
  };
  const navigator = {
    userAgent: window.navigator.userAgent,
    platform: 'Linux',
    maxTouchPoints: 0,
    serviceWorker: { ready: Promise.resolve(registration), getRegistration: () => Promise.resolve(registration) },
  };
  window.navigator = navigator;
  const ctx = { window, document, navigator, fetch, Notification: notification, URLSearchParams, Uint8Array, setTimeout, clearTimeout, Promise, Buffer };
  vm.runInNewContext(source, ctx);
  const settle = () => new Promise((r) => setTimeout(r, 10));
  return { ctx, window, listeners, calls, settle, turnOn, on, unavailable, error, toastEl, current: () => current };
}

test('nothing asks for permission or subscribes on page load', async () => {
  const p = page();
  await p.settle();
  assert.strictEqual(p.calls.requestPermission, 0);
  assert.strictEqual(p.calls.subscribe.length, 0);
  assert.strictEqual(p.turnOn.hidden(), false, '"Turn on notifications" is shown');
  assert.strictEqual(p.on.hidden(), true);
});

test('a tap subscribes and sends the subscription to this site', async () => {
  const p = page();
  await p.settle();
  p.listeners.click({ target: p.turnOn });
  await p.settle();
  assert.strictEqual(p.calls.subscribe.length, 1);
  assert.strictEqual(p.calls.subscribe[0].userVisibleOnly, true);
  const post = p.calls.fetch.find((c) => c.method === 'POST');
  assert.strictEqual(post.url, '/parent/notifications/subscription');
  const sent = new URLSearchParams(post.body);
  assert.strictEqual(sent.get('endpoint'), ENDPOINT);
  assert.strictEqual(sent.get('p256dh'), 'BKey');
  assert.strictEqual(sent.get('auth'), 'secret');
  assert.strictEqual(p.on.hidden(), false, 'the item now reads "Notifications are on"');
  assert.strictEqual(p.turnOn.hidden(), true);
  assert.strictEqual(p.toastEl.hidden(), false);
  for (const c of p.calls.fetch) assert.ok(c.url.startsWith('/'), 'every call stays on this site: ' + c.url);
});

test('push turned off on the server shows the unavailable note, not the button', async () => {
  const p = page({ keyStatus: 503 });
  await p.settle();
  assert.strictEqual(p.unavailable.hidden(), false);
  assert.strictEqual(p.turnOn.hidden(), true);
});

test('a subscribed device shows "Notifications are on" without asking anything', async () => {
  const p = page({ permission: 'granted', subscription: { endpoint: ENDPOINT, unsubscribe: () => Promise.resolve(true) } });
  await p.settle();
  assert.strictEqual(p.on.hidden(), false);
  assert.ok(!p.calls.fetch.some((c) => c.url.includes('public-key')), 'no key needed when already on');
});

test('sign-out puts this device endpoint in the form and ends the subscription', async () => {
  let unsubscribed = false;
  const p = page({ permission: 'granted', subscription: { endpoint: ENDPOINT, unsubscribe: () => { unsubscribed = true; return Promise.resolve(true); } } });
  await p.settle();
  const form = el({});
  await p.window.skoolPush.prepareLogout(form);
  const input = form.children.find((c) => c.name === 'push_endpoint');
  assert.ok(input, 'hidden push_endpoint field added');
  assert.strictEqual(input.type, 'hidden');
  assert.strictEqual(input.value, ENDPOINT);
  assert.ok(unsubscribed);
});

test('sign-out on a device without a subscription leaves the form alone', async () => {
  const p = page();
  await p.settle();
  const form = el({});
  await p.window.skoolPush.prepareLogout(form);
  assert.strictEqual(form.children.length, 0);
});
