// Opens one web UI route as the authenticating proxy's user, waits for text, saves a screenshot and the page text.
// usage: node ui.mjs <base-url> <route> <out-prefix> <expected-text-regexp>
import { chromium } from 'playwright';
import { writeFileSync } from 'node:fs';

const [base, route, out, expected] = process.argv.slice(2);
const TIMEOUT_MS = 20000;
const browser = await chromium.launch();
try {
  const context = await browser.newContext({ extraHTTPHeaders: { 'Remote-User': 'verify' }, viewport: { width: 1280, height: 900 } });
  const page = await context.newPage();
  await page.goto(`${base}/ui/#${route}`);
  try {
    await page.getByText(new RegExp(expected)).first().waitFor({ timeout: TIMEOUT_MS });
  } catch (err) {
    // Keep what the page showed so a failed run is diagnosable.
    await page.screenshot({ path: `${out}-failed.png`, fullPage: true });
    writeFileSync(`${out}-failed.txt`, await page.locator('body').innerText());
    throw err;
  }
  await page.screenshot({ path: `${out}.png`, fullPage: true });
  writeFileSync(`${out}.txt`, await page.locator('body').innerText());
} finally {
  await browser.close();
}
