'use strict';

// 390 px phone check: opens every page in pages.json in English and Khmer at 390 x 844 and fails
// when a page scrolls sideways or shows a tap target under 44 x 44 px.
//
//   BASE_URL     web client to test (default http://localhost:3000, started with MOCK_API=true
//                and APP_ENV=development or test)
//   CHROME_PATH  Chrome or Chromium binary (default: the usual install path for this OS)
//   SHOT_DIR     if set, a screenshot of every page is written there
//   WEB_BIN      if set, this web client binary is started with MOCK_API=true and APP_ENV=test
//                (demo data) for the
//                run and stopped after it; otherwise BASE_URL must already be serving
//
// Exit code 0 when every page passes, 1 when any page fails, 2 when the check could not run.

const fs = require('fs');
const path = require('path');
const { spawn } = require('child_process');
const puppeteer = require('puppeteer-core');
const { VIEWPORT, measurePage, findViolations } = require('./checker.cjs');

const LANGS = ['en', 'km'];

function chromePath() {
  if (process.env.CHROME_PATH) return process.env.CHROME_PATH;
  const candidates = {
    darwin: ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'],
    linux: ['/usr/bin/google-chrome', '/usr/bin/google-chrome-stable', '/usr/bin/chromium', '/usr/bin/chromium-browser'],
    win32: ['C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe'],
  }[process.platform] || [];
  return candidates.find((p) => fs.existsSync(p));
}

// The web client reads the session from the access_token cookie; with MOCK_API=true no gateway
// checks the signature, so an unsigned demo token is enough for layout testing.
function demoToken(role, user) {
  const enc = (obj) => Buffer.from(JSON.stringify(obj)).toString('base64url');
  const now = Math.floor(Date.now() / 1000);
  return [
    enc({ alg: 'none', typ: 'JWT' }),
    enc({
      sub: 'usr-' + user.username,
      preferred_username: user.username,
      name: user.fullName,
      role,
      roles: [role.toUpperCase()],
      tenant_subdomain: 'greenwood',
      school_name: 'Greenwood High',
      iat: now,
      exp: now + 3600,
    }),
    'demo',
  ].join('.');
}

function loadPages(file) {
  const data = JSON.parse(fs.readFileSync(file, 'utf8'));
  for (const p of data.pages) {
    if (!p.name || !p.role || !p.path) throw new Error(`page entry needs name, role and path: ${JSON.stringify(p)}`);
    if (!data.users[p.role]) throw new Error(`no demo user for role ${p.role} (page ${p.name})`);
    if (p.skip !== undefined && !/^FU-\S+:/.test(p.skip)) {
      throw new Error(`page ${p.name}: skip must start with a follow-up id, e.g. "FU-INC2-10-1: reason"`);
    }
  }
  return data;
}

async function checkPage(page, baseURL, entry, user, lang, shotDir) {
  const host = new URL(baseURL).hostname;
  await page.deleteCookie(...(await page.cookies()));
  await page.setCookie(
    { name: 'access_token', value: demoToken(entry.role, user), domain: host, path: '/' },
    { name: 'skool_lang', value: lang, domain: host, path: '/' },
  );
  const res = await page.goto(baseURL + entry.path, { waitUntil: 'networkidle0', timeout: 30000 });
  const problems = [];
  if (!res || res.status() >= 400) problems.push(`HTTP ${res ? res.status() : 'no response'}`);
  const finalPath = new URL(page.url()).pathname;
  if (finalPath === '/login') problems.push('redirected to /login (demo session not accepted)');
  // Fonts change the width of Khmer text; measure after they have loaded.
  await page.evaluate(() => document.fonts && document.fonts.ready);
  const measurement = await page.evaluate(measurePage, VIEWPORT.width);
  problems.push(...findViolations(measurement));
  if (shotDir) {
    const file = entry.name.replace(/\W+/g, '_') + '_' + lang + '.png';
    await page.screenshot({ path: path.join(shotDir, file) });
  }
  return problems;
}

// startDemoServer runs the web client on demo data and waits until it answers.
async function startDemoServer(bin, baseURL) {
  const server = spawn(bin, [], {
    cwd: path.join(__dirname, '..', '..'),
    // Demo data starts only in a development or test environment (config.Validate).
    env: { ...process.env, MOCK_API: 'true', APP_ENV: 'test' },
    stdio: ['ignore', 'ignore', 'pipe'],
  });
  // The server logs every gateway call; keep only the tail, shown if it fails to start.
  let log = '';
  server.stderr.on('data', (chunk) => { log = (log + chunk).slice(-4000); });
  let exited = null;
  server.on('exit', (code) => { exited = code; });
  const deadline = Date.now() + 30000;
  while (Date.now() < deadline) {
    if (exited !== null) throw new Error(`${bin} exited with code ${exited} before serving:\n${log}`);
    try {
      const res = await fetch(baseURL + '/login');
      if (res.ok) return server;
    } catch {
      // not listening yet
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  server.kill();
  throw new Error(`${bin} did not answer on ${baseURL} within 30s:\n${log}`);
}

async function main() {
  const baseURL = (process.env.BASE_URL || 'http://localhost:3000').replace(/\/$/, '');
  const pagesFile = process.env.PAGES_FILE || path.join(__dirname, 'pages.json');
  const shotDir = process.env.SHOT_DIR;
  if (shotDir) fs.mkdirSync(shotDir, { recursive: true });
  const data = loadPages(pagesFile);

  const executablePath = chromePath();
  if (!executablePath) {
    console.error('No Chrome found: set CHROME_PATH to a Chrome or Chromium binary.');
    return 2;
  }

  const server = process.env.WEB_BIN ? await startDemoServer(process.env.WEB_BIN, baseURL) : null;
  try {
    return await checkAll(executablePath, baseURL, data, shotDir);
  } finally {
    if (server) server.kill();
  }
}

async function checkAll(executablePath, baseURL, data, shotDir) {
  const browser = await puppeteer.launch({
    executablePath,
    headless: true,
    args: ['--no-sandbox', '--disable-gpu', '--hide-scrollbars'],
  });
  let failed = 0;
  let checked = 0;
  try {
    const page = await browser.newPage();
    await page.setViewport({ ...VIEWPORT, isMobile: true, hasTouch: true, deviceScaleFactor: 1 });
    for (const entry of data.pages) {
      if (entry.skip) {
        console.log(`SKIP ${entry.name} (${entry.path}): ${entry.skip}`);
        continue;
      }
      for (const lang of LANGS) {
        const problems = await checkPage(page, baseURL, entry, data.users[entry.role], lang, shotDir);
        checked++;
        if (problems.length === 0) {
          console.log(`PASS ${entry.name} [${lang}] ${entry.path}`);
        } else {
          failed++;
          console.log(`FAIL ${entry.name} [${lang}] ${entry.path}`);
          for (const p of problems) console.log(`     - ${p}`);
        }
      }
    }
  } finally {
    await browser.close();
  }
  console.log(`\n${checked - failed}/${checked} page checks passed at ${VIEWPORT.width} px.`);
  return failed === 0 ? 0 : 1;
}

if (require.main === module) {
  main().then(
    (code) => process.exit(code),
    (err) => {
      console.error(err);
      process.exit(2);
    },
  );
}

module.exports = { demoToken, loadPages, chromePath, checkPage };
