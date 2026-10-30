const puppeteer = require('puppeteer-core');
const fs = require('fs');

(async () => {
  const browser = await puppeteer.launch({
    executablePath: '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    headless: 'new',
    args: ['--no-sandbox', '--disable-setuid-sandbox', '--disable-gpu']
  });
  const page = await browser.newPage();
  await page.setViewport({ width: 1280, height: 800 });
  await page.goto('http://localhost:3000/login', { waitUntil: 'networkidle0' });
  await page.screenshot({ path: 'ui_screenshots/login_page.png' });
  
  // Find tenant edit button or click tenant button
  const buttons = await page.$$('button');
  for (const b of buttons) {
    const text = await page.evaluate(el => el.textContent, b);
    if (text.includes('Edit') || text.includes('Change') || text.includes('កែប្រែ')) {
      await b.click();
      await new Promise(r => setTimeout(r, 500));
      await page.screenshot({ path: 'ui_screenshots/login_modal_open.png' });
      break;
    }
  }

  // Also check step 1 vs step 2
  await browser.close();
  console.log('done capturing login');
})();
