// static/js/teacher_attendance.js in a stub page: taps of a refused save go back only on a grid of the
// same register (class, section, mode, period and subject, every part equal) and are dropped on any
// other grid; a saved page clears them.
// Run: node --test test/pwa/*.test.cjs (also run by TestServiceWorker_PushAndScriptTestsInNode).
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const source = fs.readFileSync(path.join(__dirname, '../../static/js/teacher_attendance.js'), 'utf8');

function camel(attr) {
  return attr.replace(/^data-/, '').replace(/-([a-z])/g, (_, c) => c.toUpperCase());
}

// el is a minimal element: data attributes, closest() and querySelector over attribute selectors.
function el(tag, attrs = {}, parent = null) {
  const node = {
    tagName: tag, parent, children: [], attrs: { ...attrs }, dataset: {}, name: attrs.name, value: attrs.value,
    classList: { add() {}, remove() {} },
    textContent: '',
    setAttribute(n, v) { node.attrs[n] = String(v); },
    hasAttribute: (n) => n in node.attrs,
    matches(sel) {
      if (sel === tag.toLowerCase()) return true;
      const m = sel.match(/^\[([^\]=]+)\]$/);
      return !!m && m[1] in node.attrs;
    },
    closest(sel) {
      for (let n = node; n; n = n.parent) if (n.matches(sel)) return n;
      return null;
    },
    querySelectorAll(sel) {
      const out = [];
      const walk = (n) => n.children.forEach((c) => { if (c.matches(sel)) out.push(c); walk(c); });
      walk(node);
      return out;
    },
    querySelector(sel) { return node.querySelectorAll(sel)[0] || null; },
  };
  for (const [k, v] of Object.entries(attrs)) if (k.startsWith('data-')) node.dataset[camel(k)] = v;
  if (parent) parent.children.push(node);
  return node;
}

// grid is a register's grid of two pupils, every one present.
function grid(register, parent) {
  const form = el('FORM', { 'data-attendance-grid': '', 'data-attendance-register': register }, parent);
  for (const id of ['st-1', 'st-2']) {
    const li = el('LI', {}, form);
    el('INPUT', { 'data-attendance-status': '', name: 'status_' + id, value: 'PRESENT' }, li);
    const button = el('BUTTON', { 'data-attendance-toggle': '', 'data-status': 'PRESENT', 'data-name': id }, li);
    el('SPAN', { 'data-attendance-badge': '' }, button);
  }
  return form;
}

function page() {
  const listeners = {};
  const doc = {
    root: null,
    addEventListener(type, fn) { (listeners[type] = listeners[type] || []).push(fn); },
    getElementById: (id) => (id === 'attendance-root' ? doc.root : null),
    querySelector: (sel) => (doc.root ? doc.root.querySelector(sel) : null),
  };
  const fire = (type, target) => (listeners[type] || []).forEach((fn) => fn({ type, target }));
  vm.runInNewContext(source, { document: doc, window: { confirm: () => true } });
  return {
    // swap puts a new #attendance-root on the page, as htmx does, and fires after:swap.
    swap(attrs, register) {
      doc.root = el('DIV', { id: 'attendance-root', ...attrs });
      const g = register ? grid(register, doc.root) : null;
      fire('htmx:after:swap', doc.root);
      return g;
    },
    tap(g, id) {
      const button = g.querySelectorAll('[data-attendance-toggle]').find((b) => b.dataset.name === id);
      fire('click', button);
    },
    save(g) { fire('htmx:before:request', g); },
  };
}

const status = (g, id) => g.querySelectorAll('[data-attendance-status]').find((i) => i.name === 'status_' + id).value;
const P2 = 'c7|s7a|PERIOD|p2|sci';
const refused = (register) => ({ 'data-attendance-pending': '{"st-1":"ABSENT","st-2":"LATE"}', 'data-attendance-register': register });

test('refused taps go back on a grid of the same register', () => {
  const p = page();
  p.swap(refused(P2));
  const g = p.swap({}, P2);
  assert.strictEqual(status(g, 'st-1'), 'ABSENT');
  assert.strictEqual(status(g, 'st-2'), 'LATE');
  assert.strictEqual(g.dataset.dirty, 'true');
});

test('refused taps are dropped on a grid that differs in any part of the register', () => {
  for (const other of ['c7|s7a|PERIOD|p1|sci', 'c7|s7a|PERIOD|p2|math', 'c7|s7b|PERIOD|p2|sci', 'c7|s7a|DAILY||']) {
    const p = page();
    p.swap(refused(P2));
    const g = p.swap({}, other);
    assert.strictEqual(status(g, 'st-1'), 'PRESENT', other);
    assert.notStrictEqual(g.dataset.dirty, 'true', other);
    // Dropped for good: the right register afterwards gets nothing either.
    const back = p.swap({}, P2);
    assert.strictEqual(status(back, 'st-1'), 'PRESENT', other + ' then ' + P2);
  }
});

test('taps of a grid whose save comes back without a grid follow that grid register only', () => {
  const p = page();
  const g = p.swap({}, P2);
  p.tap(g, 'st-1');
  p.save(g);
  p.swap({}); // the refused date: no grid
  const other = p.swap({}, 'c7|s7a|PERIOD|p1|sci');
  assert.strictEqual(status(other, 'st-1'), 'PRESENT');
});

test('a saved page clears the kept taps', () => {
  const p = page();
  p.swap(refused(P2));
  p.swap({ 'data-attendance-saved': '' }, P2);
  const g = p.swap({}, P2);
  assert.strictEqual(status(g, 'st-1'), 'PRESENT');
});
