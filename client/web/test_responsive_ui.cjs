const puppeteer = require('puppeteer-core');
const fs = require('fs');
const path = require('path');

const CHROME_PATH = '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome';
const SCREENSHOT_DIR = path.join(__dirname, 'ui_screenshots');

if (!fs.existsSync(SCREENSHOT_DIR)) {
  fs.mkdirSync(SCREENSHOT_DIR, { recursive: true });
}

const roles = [
  { role: 'admin', user: 'Robert Greenwood', name: 'greenwood.admin', path: '/admin/students', title: 'Admin Students' },
  { role: 'teacher', user: 'Sarah Jenkins', name: 'sarah.teacher', path: '/teacher/classes', title: 'Teacher Classes' },
  { role: 'student', user: 'Alex Morgan', name: 'alex.student', path: '/student/assignments', title: 'Student Assignments' },
  { role: 'parent', user: 'Mary Morgan', name: 'parent.mary', path: '/parent/children', title: 'Parent Children' },
  { role: 'superadmin', user: 'Global Admin', name: 'superadmin', path: '/superadmin/tenants', title: 'SuperAdmin Tenants' }
];

function makeJWT(role, username, fullName) {
  const header = Buffer.from(JSON.stringify({ alg: 'HS256', typ: 'JWT' })).toString('base64url');
  const payload = Buffer.from(JSON.stringify({
    sub: 'usr-' + username,
    preferred_username: username,
    name: fullName,
    role: role,
    roles: [role.toUpperCase()],
    tenant_subdomain: 'greenwood',
    school_name: 'Greenwood High'
  })).toString('base64url');
  return `${header}.${payload}.mock-sig`;
}

async function run() {
  console.log('Launching Chrome via puppeteer-core...');
  const browser = await puppeteer.launch({
    executablePath: CHROME_PATH,
    headless: 'new',
    args: ['--no-sandbox', '--disable-setuid-sandbox', '--disable-gpu']
  });

  const page = await browser.newPage();

  for (const r of roles) {
    console.log(`\nTesting role: ${r.role} (${r.title})...`);

    // 1. Desktop Test (1280x800) - English
    await page.setViewport({ width: 1280, height: 800 });
    await page.setCookie(
      { name: 'access_token', value: makeJWT(r.role, r.name, r.user), domain: 'localhost', path: '/' },
      { name: 'skool_lang', value: 'en', domain: 'localhost', path: '/' }
    );

    await page.goto(`http://localhost:3000${r.path}`, { waitUntil: 'networkidle0' });
    const desktopEnPath = path.join(SCREENSHOT_DIR, `${r.role}_desktop_en.png`);
    await page.screenshot({ path: desktopEnPath });
    console.log(`  ✓ Desktop EN screenshot: ${desktopEnPath}`);

    // 2. Desktop Test (1280x800) - Khmer
    await page.setCookie({ name: 'skool_lang', value: 'km', domain: 'localhost', path: '/' });
    await page.goto(`http://localhost:3000${r.path}`, { waitUntil: 'networkidle0' });
    const desktopKmPath = path.join(SCREENSHOT_DIR, `${r.role}_desktop_km.png`);
    await page.screenshot({ path: desktopKmPath });
    console.log(`  ✓ Desktop KM screenshot: ${desktopKmPath}`);

    // 3. Mobile Test (390x844 - iPhone 14 / modern smartphone)
    await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true });
    await page.goto(`http://localhost:3000${r.path}`, { waitUntil: 'networkidle0' });
    const mobilePath = path.join(SCREENSHOT_DIR, `${r.role}_mobile_km.png`);
    await page.screenshot({ path: mobilePath });
    console.log(`  ✓ Mobile KM screenshot: ${mobilePath}`);

    if (r.role === 'superadmin') {
      await page.$eval('main', el => el.scrollTop = 420);
      await new Promise(res => setTimeout(res, 200));
      const mobileScrolledPath = path.join(SCREENSHOT_DIR, 'superadmin_mobile_scrolled_km.png');
      await page.screenshot({ path: mobileScrolledPath });
      console.log(`  ✓ Mobile Scrolled KM screenshot: ${mobileScrolledPath}`);
    }
  }

  // 4. Test Mobile Sidebar Slide-out Navigation Interaction
  console.log('\nTesting mobile sidebar navigation drawer interaction...');
  await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true });
  await page.setCookie(
    { name: 'access_token', value: makeJWT('admin', 'greenwood.admin', 'Robert Greenwood'), url: 'http://localhost:3000' },
    { name: 'skool_lang', value: 'km', url: 'http://localhost:3000' }
  );
  await page.goto('http://localhost:3000/admin', { waitUntil: 'networkidle0' });
  
  // Click mobile hamburger menu
  const menuBtn = await page.$('button[aria-label="Open sidebar"]');
  if (menuBtn) {
    await menuBtn.click();
    await new Promise(res => setTimeout(res, 500)); // wait for Alpine x-transition
    const drawerPath = path.join(SCREENSHOT_DIR, 'admin_mobile_drawer_open.png');
    await page.screenshot({ path: drawerPath });
    console.log(`  ✓ Mobile Drawer Open screenshot: ${drawerPath}`);
  } else {
    console.log('  ⚠️ Menu button not found (URL is ' + page.url() + ')');
  }

  await browser.close();
  console.log('\nAll responsive and localized UI verification screenshots captured successfully!');
}

run().catch(err => {
  console.error('Test run failed:', err);
  process.exit(1);
});
