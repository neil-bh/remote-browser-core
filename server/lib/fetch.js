#!/usr/bin/env node
/* Headless fetch: open ANY url in a real Chromium on this box (the server) and return what a person
 * would read there, for when a plain HTTP fetch (curl and the like) is blocked, gets a bot wall, or only
 * sees an empty JavaScript shell. No laptop needed, no permission prompt: it never touches the user's browser.
 * Usage:
 *   node fetch.js --url <url> [--out file] [--html] [--links] [--wait 2500] [--max 200000]
 *   --html   the rendered DOM instead of readable text
 *   --links  append the page's links (text -> href) after the text (ignored with --html)
 *   --max    cap on characters printed (0 = no cap); the full text still goes to --out if given
 * Prints a header line (final url, HTTP status, title) then the text. Exit 1 on navigation failure, 2 on bad
 * arguments, 3 when no Chromium is cached, 5 when the page is a bot wall / login wall (the header line ends
 * "WALL: ..."), so callers can tell. Deliberately honest: a stock headless Chromium, no stealth or evasion; a wall
 * is reported, never worked around (the next rung is the user's real browser over the live link, which asks them first).
 */
const fs = require('fs');
const { chromium } = require('playwright-core');
const { findChromium } = require('./_chromium');
const { arg } = require('./_args');

const WALL = /verify you are human|are you a robot|captcha|access denied|unusual traffic|enable javascript and cookies|just a moment\.\.\.|blocked by network security|you've been blocked|log in to continue|sign in to continue/i;

(async () => {
  const url = arg('url');
  if (!url) { console.error('need --url'); process.exit(2); }
  const out = arg('out', null);
  const wait = parseInt(arg('wait', '2500'), 10);
  const max = parseInt(arg('max', '200000'), 10);
  if (!/^https?:\/\//i.test(url)) { console.error('need an http(s) url, got: ' + url); process.exit(2); }
  if (!(wait >= 0) || !(max >= 0)) { console.error('--wait and --max take a number (ms / chars, 0 = none)'); process.exit(2); }
  const exec = findChromium();
  if (!exec) { console.error('no cached chromium; run in server/: npx playwright-core install chromium'); process.exit(3); }

  const browser = await chromium.launch({ executablePath: exec, args: ['--no-sandbox', '--disable-gpu'] });
  const ctx = await browser.newContext({ locale: 'en-GB', timezoneId: Intl.DateTimeFormat().resolvedOptions().timeZone, viewport: { width: 1366, height: 900 } });
  const page = await ctx.newPage();
  let status = 0;
  try {
    const resp = await page.goto(url, { waitUntil: 'domcontentloaded', timeout: 45000 });
    status = resp ? resp.status() : 0;
    await page.waitForLoadState('networkidle', { timeout: 15000 }).catch(() => {});
  } catch (e) {
    console.error('FAIL navigating:', e.message.split('\n')[0]);
    await browser.close(); process.exit(1);
  }
  await page.waitForTimeout(wait);
  // expand "read more"-style lazy content a little: scroll to the bottom twice
  for (let i = 0; i < 2; i++) { await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight)).catch(() => {}); await page.waitForTimeout(600); }

  const title = await page.title().catch(() => '');
  // the wall check always reads the page's own visible text (not the DOM, whose scripts often mention "captcha",
  // and not the appended links), so --html and --links never change the exit code
  const html = arg('html', false) ? await page.content() : null;
  const text = await page.evaluate(() => {
    for (const s of document.querySelectorAll('script,style,noscript,svg')) s.remove();
    return (document.body ? document.body.innerText : '').replace(/\n{3,}/g, '\n\n').trim();
  });
  const walled = text.length < 3000 && WALL.test(title + '\n' + text);
  let body = html ?? text;
  if (!html && arg('links', false)) {
    const links = await page.evaluate(() => [...document.querySelectorAll('a[href]')]
      .map(a => `${(a.innerText || '').trim().replace(/\s+/g, ' ').slice(0, 120)} -> ${a.href}`)
      .filter(l => !l.startsWith(' ->')));
    body += '\n\n--- links ---\n' + [...new Set(links)].join('\n');
  }
  const head = `# ${page.url()} | HTTP ${status} | ${title}${walled ? ' | WALL: page looks like a bot/login wall' : ''}`;
  if (out) fs.writeFileSync(out, head + '\n\n' + body + '\n');
  const shown = max > 0 && body.length > max ? body.slice(0, max) + `\n\n[... truncated at ${max} of ${body.length} chars${out ? '; full text in ' + out : '; use --out or --max 0'}]` : body;
  await browser.close();
  // exit only once stdout has drained: process.exit straight after a big write to a pipe cuts the text short
  process.stdout.write(head + '\n\n' + shown + '\n', () => process.exit(walled ? 5 : 0));
})().catch(e => { console.error('FAIL', e.message || e); process.exit(1); });
