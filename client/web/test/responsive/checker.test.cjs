'use strict';

// Tests of the 390 px checker itself: the rules on plain data, and the in-page measurement on small
// fixture pages in headless Chrome, including a page made deliberately wider than the phone.
// Run: node --test test/responsive/   (needs Chrome; see run.cjs for CHROME_PATH)

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('fs');
const os = require('os');
const path = require('path');
const puppeteer = require('puppeteer-core');
const { VIEWPORT, measurePage, findViolations } = require('./checker.cjs');
const { loadPages, chromePath } = require('./run.cjs');

const fits = { scrollWidth: 390, innerWidth: 390, scrollers: [], targets: [] };

test('findViolations', async (t) => {
  const cases = [
    { name: 'a page that fits passes', m: fits, want: [] },
    {
      name: 'a document wider than the viewport fails',
      m: { ...fits, scrollWidth: 391 },
      want: [/page scrolls sideways: scrollWidth 391px > innerWidth 390px/],
    },
    {
      name: 'a page scroller wider than its box fails',
      m: { ...fits, scrollers: [{ element: 'main', scrollWidth: 600, clientWidth: 390, causes: ['table (right edge 600px)'] }] },
      want: [/page scroller main scrolls sideways: scrollWidth 600px > clientWidth 390px; widest: table/],
    },
    {
      name: 'a box that cuts off its content sideways fails',
      m: { ...fits, clipped: [{ element: 'div.rounded-2xl', scrollWidth: 493, clientWidth: 364, causes: ['button "Edit" (right edge 470px)'] }] },
      want: [/div.rounded-2xl cuts off its content sideways: scrollWidth 493px > clientWidth 364px; widest: button "Edit"/],
    },
    {
      name: 'a 40 px high target fails',
      m: { ...fits, targets: [{ element: 'button "Open"', width: 120, height: 40 }] },
      want: [/tap target 120x40px is under 44x44px: button "Open"/],
    },
    {
      name: 'a 30 px wide target fails',
      m: { ...fits, targets: [{ element: 'a "x"', width: 30, height: 44 }] },
      want: [/tap target 30x44px/],
    },
    {
      name: 'a 44 x 44 px target passes',
      m: { ...fits, targets: [{ element: 'button', width: 44, height: 44 }] },
      want: [],
    },
    {
      name: 'sub-pixel rounding under 44 px passes',
      m: { ...fits, targets: [{ element: 'button', width: 43.6, height: 43.6 }] },
      want: [],
    },
    {
      name: 'every problem is reported',
      m: { ...fits, scrollWidth: 500, targets: [{ element: 'a', width: 10, height: 10 }, { element: 'b', width: 50, height: 20 }] },
      want: [/page scrolls sideways/, /tap target 10x10px/, /tap target 50x20px/],
    },
  ];
  for (const c of cases) {
    await t.test(c.name, () => {
      const got = findViolations(c.m);
      assert.equal(got.length, c.want.length, `violations: ${JSON.stringify(got)}`);
      c.want.forEach((re, i) => assert.match(got[i], re));
    });
  }
});

test('the page list', async (t) => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'pages-'));
  const write = (data) => {
    const file = path.join(tmp, 'pages.json');
    fs.writeFileSync(file, JSON.stringify(data));
    return file;
  };
  const users = { parent: { username: 'p', fullName: 'P' } };

  await t.test('the committed list loads and covers parent, student, teacher and school admin pages', () => {
    const data = loadPages(path.join(__dirname, 'pages.json'));
    const roles = new Set(data.pages.map((p) => p.role));
    assert.deepEqual([...roles].sort(), ['parent', 'school_admin', 'student', 'teacher']);
    const names = data.pages.map((p) => p.name);
    assert.equal(new Set(names).size, names.length, 'page names are unique');
    assert.ok(names.includes('parent attendance') && names.includes('parent progress exam results'));
  });
  await t.test('a skip without a follow-up id is rejected', () => {
    const file = write({ users, pages: [{ name: 'x', role: 'parent', path: '/parent/', skip: 'too wide' }] });
    assert.throws(() => loadPages(file), /follow-up id/);
  });
  await t.test('a skip with a follow-up id is accepted', () => {
    const file = write({ users, pages: [{ name: 'x', role: 'parent', path: '/parent/', skip: 'FU-1: table' }] });
    assert.equal(loadPages(file).pages[0].skip, 'FU-1: table');
  });
  await t.test('a page whose role has no demo user is rejected', () => {
    const file = write({ users, pages: [{ name: 'x', role: 'teacher', path: '/teacher/' }] });
    assert.throws(() => loadPages(file), /no demo user/);
  });
});

// A copy of the app shell's scrolling: the document is fixed and <main> scrolls (shell.templ).
const shell = (body) => `<!doctype html><html><head><meta name="viewport" content="width=device-width, initial-scale=1">
<style>
  * { box-sizing: border-box; } body { margin: 0; font: 16px sans-serif; }
  .shell { height: 100vh; width: 100%; overflow: hidden; display: flex; }
  .col { flex: 1; min-width: 0; overflow: hidden; display: flex; flex-direction: column; }
  main { flex: 1; overflow-y: auto; padding: 12px; }
  .sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0,0,0,0); }
  .t { display: inline-flex; min-height: 44px; min-width: 44px; align-items: center; }
</style></head><body><div class="shell"><div class="col"><main>${body}</main></div></div></body></html>`;

test('measurePage in headless Chrome', async (t) => {
  const executablePath = chromePath();
  if (!executablePath) {
    if (process.env.CI) assert.fail('no Chrome on the CI runner: set CHROME_PATH');
    t.skip('no Chrome found; set CHROME_PATH');
    return;
  }
  const browser = await puppeteer.launch({ executablePath, headless: true, args: ['--no-sandbox', '--disable-gpu'] });
  t.after(() => browser.close());
  const page = await browser.newPage();
  await page.setViewport({ ...VIEWPORT, isMobile: true, hasTouch: true, deviceScaleFactor: 1 });
  const check = async (body) => {
    await page.setContent(shell(body), { waitUntil: 'load' });
    return findViolations(await page.evaluate(measurePage, VIEWPORT.width));
  };

  const cases = [
    { name: 'a page that fits passes', body: '<p>Hello</p><a class="t" href="/a">Go</a>', want: [] },
    {
      name: 'a page made wider than 390 px fails on its page scroller',
      body: '<div id="too-wide" style="width:600px">wide</div>',
      want: [/page scroller main scrolls sideways.*div#too-wide/],
    },
    {
      name: 'a page that widens the document itself fails',
      body: '<div id="escape" style="position:absolute;left:0;top:0;width:700px;height:10px"></div>',
      want: [/page scrolls sideways: scrollWidth 700px > innerWidth 390px/],
    },
    {
      name: 'a wide table inside its own scroll box passes',
      body: '<div style="overflow-x:auto"><table style="width:900px"><tr><td>a</td></tr></table></div>',
      want: [],
    },
    {
      name: 'a small button fails',
      body: '<button id="small" style="padding:2px">OK</button>',
      want: [/tap target \d+x\d+px is under 44x44px: button#small "OK"/],
    },
    { name: 'a text link inside a sentence is exempt', body: '<p>Read the <a href="/p">privacy notice</a> first.</p>', want: [] },
    { name: 'a screen-reader-only link is not a target', body: '<a class="sr-only" href="#main">Skip</a>', want: [] },
    { name: 'a hidden button is not a target', body: '<button style="display:none">x</button><div hidden><a href="/x">x</a></div>', want: [] },
    {
      name: 'a checkbox is measured by its 44 px label',
      body: '<label class="t"><input type="checkbox" style="width:16px;height:16px"> Present</label>',
      want: [],
    },
    { name: 'an icon inside a 44 px button is counted once', body: '<button class="t"><span role="button">i</span></button>', want: [] },
    {
      // Khmer has no spaces between words: a label kept on one line overflows although its box does not.
      name: 'a Khmer label that cannot wrap makes the page scroller fail',
      body: '<p lang="km" style="white-space:nowrap">ការចូលរៀនរបស់កូនប្រុសស្រីរបស់អ្នកសម្រាប់ឆមាសទីមួយឆ្នាំសិក្សាពីរពាន់ម្ភៃប្រាំមួយ</p>',
      want: [/page scroller main scrolls sideways/],
    },
    {
      name: 'a long Khmer label that wraps passes',
      body: '<p lang="km" style="overflow-wrap:anywhere">ការចូលរៀនរបស់កូនប្រុសស្រីរបស់អ្នកសម្រាប់ឆមាសទីមួយឆ្នាំសិក្សាពីរពាន់ម្ភៃប្រាំមួយ</p>',
      want: [],
    },
    {
      name: 'a marked page scroller other than <main> that scrolls sideways fails',
      body: '<div data-page-scroller style="overflow:auto"><div id="inner-wide" style="width:500px">wide</div></div>',
      want: [/page scroller div scrolls sideways.*div#inner-wide/],
    },
    {
      name: 'a wide table in a rounded overflow-hidden card fails although the page does not scroll',
      body: '<div id="card" style="overflow:hidden;border-radius:16px"><table style="width:500px"><tr><td>a</td><td><button id="edit" class="t">Edit</button></td></tr></table></div>',
      want: [/div#card cuts off its content sideways: scrollWidth \d+px > clientWidth \d+px; widest: .*table/],
    },
    {
      name: 'a wide table in a scroll box inside a rounded overflow-hidden card passes',
      body: '<div style="overflow:hidden;border-radius:16px"><div style="overflow-x:auto"><table style="width:500px"><tr><td>a</td></tr></table></div></div>',
      want: [],
    },
    {
      name: 'a Khmer label running past an overflow-hidden box fails',
      body: '<div id="box" style="overflow:hidden"><p lang="km" style="white-space:nowrap">ការចូលរៀនរបស់កូនប្រុសស្រីរបស់អ្នកសម្រាប់ឆមាសទីមួយឆ្នាំសិក្សាពីរពាន់ម្ភៃប្រាំមួយ</p></div>',
      want: [/div#box cuts off its content sideways/],
    },
    {
      name: 'a truncated label with an ellipsis passes',
      body: '<p style="overflow:hidden;white-space:nowrap;text-overflow:ellipsis">ការចូលរៀនរបស់កូនប្រុសស្រីរបស់អ្នកសម្រាប់ឆមាសទីមួយឆ្នាំសិក្សាពីរពាន់ម្ភៃប្រាំមួយ</p>',
      want: [],
    },
    {
      name: 'a hidden slide past the edge of an overflow-hidden box passes',
      body: '<div style="overflow:hidden;white-space:nowrap"><div style="display:inline-block;width:100%">one</div><div style="display:inline-block;width:100%;visibility:hidden">two</div></div>',
      want: [],
    },
    {
      name: 'an empty glow hanging past the edge of an overflow-hidden card passes',
      body: '<div style="position:relative;overflow:hidden"><div style="position:absolute;top:0;right:-40px;width:96px;height:96px"></div><p>Paid</p></div>',
      want: [],
    },
    {
      name: 'a 44 px tall but 30 px narrow button fails',
      body: '<button id="narrow" style="height:44px;width:30px;padding:0">x</button>',
      want: [/tap target 30x44px is under 44x44px: button#narrow/],
    },
  ];
  for (const c of cases) {
    await t.test(c.name, async () => {
      const got = await check(c.body);
      assert.equal(got.length, c.want.length, `violations: ${JSON.stringify(got)}`);
      c.want.forEach((re, i) => assert.match(got[i], re));
    });
  }
});
