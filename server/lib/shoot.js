#!/usr/bin/env node
/* Headless render: screenshot ANY url on this box (the server). Same page a remote
 * browser would show, since web apps are server-rendered. Optional localStorage seeding.
 * Usage:
 *   node shoot.js --url <url> [--out p.png] [--w 1600] [--h 1000] [--dsf 1.5]
 *                 [--full] [--wait 4000] [--local-storage <file.json>] [--insecure]
 *   --local-storage: a JSON object of string values put into localStorage for the url's origin only, before the
 *   page's scripts run (e.g. a sign-in token, so a dashboard loads without logging in). Keep the file private.
 *   --insecure: ignore TLS certificate errors (self-signed hosts). Off by default; refused with --local-storage,
 *   so a seeded token is never handed to a server whose certificate was not checked.
 */
const fs = require('fs');
const path = require('path');
const { chromium } = require('playwright-core');
const { findChromium } = require('./_chromium');
const { arg } = require('./_args');

const DEFAULT_OUT = path.join(__dirname, '..', 'out', 'shot.png');

(async () => {
  const url = arg('url');
  if (!url) { console.error('need --url'); process.exit(2); }
  const out = arg('out', DEFAULT_OUT);
  const w = parseInt(arg('w', '1600'), 10);
  const h = parseInt(arg('h', '1000'), 10);
  const dsf = parseFloat(arg('dsf', '1.25'));
  const full = !!arg('full', false);
  const wait = parseInt(arg('wait', '4500'), 10);
  const storeFile = arg('local-storage', null);
  const insecure = !!arg('insecure', false);
  if (insecure && storeFile) { console.error('--insecure cannot be used with --local-storage'); process.exit(2); }
  let store = null;
  if (storeFile) {
    try { store = JSON.parse(fs.readFileSync(storeFile, 'utf8')); } catch (e) {}
    // never echo the file or a parse error: it may hold a token
    if (!store || typeof store !== 'object' || Array.isArray(store) || !Object.values(store).every((v) => typeof v === 'string')) {
      console.error('--local-storage needs a JSON file holding an object of string values'); process.exit(2);
    }
  }

  const exec = findChromium();
  if (!exec) { console.error('no cached chromium; run in server/: npx playwright-core install chromium'); process.exit(3); }
  const browser = await chromium.launch({ executablePath: exec, args: ['--no-sandbox', '--disable-gpu', '--font-render-hinting=none', ...(insecure ? ['--ignore-certificate-errors'] : [])] });
  const ctx = await browser.newContext({ viewport: { width: w, height: h }, deviceScaleFactor: dsf });

  if (store) {
    await ctx.addInitScript(({ items, origin }) => {
      if (location.origin !== origin) return;
      try { for (const [k, v] of Object.entries(items)) localStorage.setItem(k, v); } catch (x) {}
    }, { items: store, origin: new URL(url).origin });
  }

  const page = await ctx.newPage();
  await page.goto(url, { waitUntil: 'networkidle', timeout: 60000 }).catch(e => console.error('goto warn:', e.message + (!insecure && !storeFile && e.message.includes('ERR_CERT') ? '\n(certificate not trusted; --insecure ignores it)' : '')));
  try { await page.evaluate(() => document.fonts.ready); } catch (e) {}
  await page.waitForTimeout(wait);
  await page.screenshot({ path: out, fullPage: full });
  console.log('shot ->', out, (fs.statSync(out).size / 1024).toFixed(0) + 'KB', '| url', page.url());
  await browser.close();
})().catch(e => { console.error('FAIL', e); process.exit(1); });
