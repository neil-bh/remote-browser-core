#!/usr/bin/env node
/* Attach to a REMOTE browser (the user's laptop Edge/Chromium) over the Chrome DevTools
 * Protocol, reached via an SSH reverse tunnel (server:PORT -> laptop:PORT). No local
 * browser needed — we drive the real tab the user is looking at.
 *
 * Requires laptop-side: Edge launched with --remote-debugging-port=PORT --remote-allow-origins=*
 * and a reverse tunnel: (from laptop) ssh -N -R PORT:127.0.0.1:PORT <user@server>
 *
 * Usage:
 *   node cdp.js pages                       list open tabs
 *   node cdp.js shot [--out p.png] [--match <urlsubstr>|--index N] [--full]
 *   node cdp.js goto <url> [--match|--index]
 *   node cdp.js click "<css selector>" [--match|--index]
 *   node cdp.js eval "<js expression>" [--match|--index]
 *   node cdp.js reload [--match|--index]
 *   node cdp.js size <w> <h> [--match|--index]   set viewport of the tab
 *   node cdp.js save <url> [file] [--match|--index]   fetch via the tab's session -> server file (verified)
 * Common: --port 9222 (default), --endpoint http://localhost:9222
 *
 * Structure note: the verb bodies live in execCmd(browser, opts, io) and argv parsing
 * in parseArgv(argv) so BOTH the direct one-shot path (below, require.main) and the
 * optional warm daemon (lib/rbvd.js) run the SAME code over the SAME parse. playwright-core
 * is required lazily (connectCDP) so the daemon-served client fast path never loads it.
 */
const fs = require('fs');
const path = require('path');
const { arg, BOOL_FLAGS } = require('./_args');
const { agentName, userName } = require('./_names');

const DEFAULT_OUT = path.join(__dirname, '..', 'out', 'remote.png');

// --- parse a client argv (process.argv.slice(2)) into a normalized command object ---
// Single source of truth for both direct and daemon modes; carries the boolean-flag fix.
function parseArgv(argv) {
  const cmd = argv[0];
  const port = arg('port', '9222', argv);
  const endpoint = arg('endpoint', `http://localhost:${port}`, argv);
  const match = arg('match', null, argv);
  const index = arg('index', null, argv);
  const out = arg('out', DEFAULT_OUT, argv);
  const full = !!arg('full', false, argv);
  const noMark = !!arg('no-mark', false, argv); // escape hatch; default is to always show the indicator
  // positional (skip cmd at [0]; a boolean flag never consumes the following token, so
  // `eval --no-mark "1+1"` keeps "1+1" as its positional).
  const positional = [];
  for (let i = 1; i < argv.length; i++) {
    const a = argv[i];
    if (a.startsWith('--')) {
      const name = a.slice(2);
      if (!BOOL_FLAGS.has(name) && argv[i + 1] && !argv[i + 1].startsWith('--')) i++;
      continue;
    }
    positional.push(a);
  }
  // `save <url> [file]`: the file positional becomes `out`, so the daemon's caller-cwd
  // resolution of a relative --out (lib/rbvd.js) covers it too.
  let saveOut = out;
  if (cmd === 'save' && out === DEFAULT_OUT) {
    if (positional[1]) saveOut = positional[1];
    else {
      let base = 'download.bin';
      try { base = decodeURIComponent(new URL(positional[0]).pathname.split('/').pop()) || base; } catch (e) {}
      saveOut = path.join(__dirname, '..', 'out', base.replace(/[^\w.-]/g, '_'));
    }
  }
  return { cmd, port, endpoint, match, index, out: saveOut, full, noMark, positional, agent: agentName() };
}

function pickPage(pages, opts) {
  const { match, index } = opts;
  if (!pages.length) throw new Error('no pages open in the remote browser');
  if (match) { const p = pages.find(p => p.url().includes(match)); if (!p) throw new Error('no tab url matching: ' + match); return p; }
  if (index != null) { const p = pages[parseInt(index, 10)]; if (!p) throw new Error('no tab at index ' + index); return p; }
  return pages[pages.length - 1]; // default: most recently opened
}

// --- visible "<agent> is connected" indicator, injected into the user's real tab ---
// A red viewport border + a corner pill + a tab-title tag, so it's obvious at a glance when
// rbv (the agent) has connected to or driven this browser — the page-level equivalent of an
// extension's window border (we can't draw OS window chrome over CDP). Best-effort: it is an
// HONEST signal of legitimate rbv access for transparency, NOT tamper-proof — it won't appear
// if some other CDP client connects, and a page navigation clears it until re-applied.
async function markPage(page, label, agent = agentName()) {
  const ts = new Date().toLocaleTimeString();
  try {
    await page.evaluate(({ label, ts, agent }) => {
      const ID = '__rbv_overlay__';
      let el = document.getElementById(ID);
      if (!el) {
        el = document.createElement('div');
        el.id = ID;
        el.setAttribute('aria-hidden', 'true');
        el.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;border:5px solid #ff1744;box-shadow:inset 0 0 0 2px rgba(255,255,255,.75),inset 0 0 24px rgba(255,23,68,.45);';
        const p = document.createElement('div');
        p.id = ID + '_pill';
        p.style.cssText = 'position:absolute;top:10px;right:10px;background:#ff1744;color:#fff;font:600 12px/1.45 system-ui,"Segoe UI",sans-serif;padding:4px 11px;border-radius:999px;box-shadow:0 2px 8px rgba(0,0,0,.4);white-space:nowrap;';
        el.appendChild(p);
        (document.body || document.documentElement).appendChild(el);
      }
      const pill = document.getElementById(ID + '_pill');
      if (pill) pill.textContent = '● ' + agent + ' — ' + label + ' · ' + ts;
      const TAG = '🔴 ' + agent + ' · ';
      if (typeof document.title === 'string' && !document.title.startsWith(TAG)) {
        if (!el.dataset.origTitle) el.dataset.origTitle = document.title;
        document.title = TAG + el.dataset.origTitle;
      }
    }, { label, ts, agent });
  } catch (e) { /* best-effort; never fail a command over the indicator */ }
}

async function unmarkPage(page, agent = agentName()) {
  try {
    await page.evaluate((agent) => {
      const ID = '__rbv_overlay__';
      const TAG = '🔴 ' + agent + ' · ';
      const el = document.getElementById(ID);
      if (el) {
        if (el.dataset.origTitle) document.title = el.dataset.origTitle;
        else if (document.title.startsWith(TAG)) document.title = document.title.slice(TAG.length);
        el.remove();
      } else if (document.title.startsWith(TAG)) {
        document.title = document.title.slice(TAG.length);
      }
    }, agent);
  } catch (e) { /* best-effort */ }
}

async function markAll(pages, label, agent) { await Promise.all(pages.map(p => markPage(p, label, agent))); }

// Lazy playwright-core connect. Owns the connect timeout; callers own the exit-4 messaging.
async function connectCDP(endpoint) {
  const { chromium } = require('playwright-core');
  return chromium.connectOverCDP(endpoint, { timeout: 8000 });
}

// The exact "unreachable" stderr text, shared so direct and daemon modes are byte-identical.
function unreachableMsg(endpoint, err) {
  return 'CANNOT REACH remote browser at ' + endpoint + '\n  ' + err.message +
    '\n  -> is RBV Control running on the laptop (or Edge with --remote-debugging-port + the tunnel)? (rbv tunnel status)';
}

// The verb bodies — moved verbatim from the old inline main. io = { log, error } (console.* in
// direct mode; socket-event emitters in the daemon), so output shape is identical in both.
async function execCmd(browser, opts, io) {
  const { cmd, out, full, noMark, positional, agent } = opts;
  const pages = browser.contexts().flatMap(c => c.pages());

  if (cmd === 'pages') {
    pages.forEach((p, i) => io.log(`  [${i}] ${p.url()}`));
    if (!pages.length) io.log('  (no open tabs)');
    else if (!noMark) await markAll(pages, 'connected', agent); // visible "agent connected" signal on every tab
  } else if (cmd === 'shot') {
    const p = pickPage(pages, opts);
    try { await p.bringToFront(); } catch (e) {}
    await unmarkPage(p, agent);                    // keep the PNG clean (no border in the capture)...
    await p.waitForTimeout(400);
    await p.screenshot({ path: out, fullPage: full });
    if (!noMark) await markPage(p, 'viewing', agent);     // ...then re-show the indicator for the user
    io.log('shot ->', out, (fs.statSync(out).size / 1024).toFixed(0) + 'KB', '| tab', p.url());
  } else if (cmd === 'goto') {
    const p = pickPage(pages, opts); const url = positional[0];
    // waitUntil is overridable: some single-page apps never reach networkidle, so a goto would hang
    // its full timeout, so a caller (e.g. a plugin) can pass 'domcontentloaded'.
    await p.goto(url, { waitUntil: opts.waitUntil || 'networkidle', timeout: opts.gotoTimeout || 45000 }).catch(e => io.error('goto warn:', e.message));
    if (!noMark) await markPage(p, 'navigated', agent);
    io.log('navigated ->', p.url());
  } else if (cmd === 'click') {
    const p = pickPage(pages, opts); await p.click(positional[0], { timeout: 8000 });
    if (!noMark) await markPage(p, 'clicked', agent);
    io.log('clicked', positional[0]);
  } else if (cmd === 'eval') {
    const p = pickPage(pages, opts); const r = await p.evaluate(positional[0]);
    if (!noMark) await markPage(p, 'ran JS', agent);
    io.log(typeof r === 'object' ? JSON.stringify(r, null, 2) : r);
  } else if (cmd === 'reload') {
    const p = pickPage(pages, opts); await p.reload({ waitUntil: 'networkidle' });
    if (!noMark) await markPage(p, 'reloaded', agent);
    io.log('reloaded', p.url());
  } else if (cmd === 'save') {
    await saveResource(pickPage(pages, opts), positional[0], out, io);
    if (!noMark) await markPage(pickPage(pages, opts), 'saved a file', agent);
  } else if (cmd === 'size') {
    const p = pickPage(pages, opts); await p.setViewportSize({ width: parseInt(positional[0], 10), height: parseInt(positional[1], 10) });
    if (!noMark) await markPage(p, 'viewing', agent);
    io.log('viewport set', positional[0] + 'x' + positional[1]);
  } else if (cmd === 'clear' || cmd === 'unmark') {
    await Promise.all(pages.map(p => unmarkPage(p, agent)));
    io.log(`cleared the ${agent || agentName()} indicator from`, pages.length, 'tab(s)');
  } else {
    io.error('unknown cmd:', cmd);
  }
}

// --- save: fetch a resource THROUGH the tab (its cookies/session, its origin) to a server file ---
// Replaces hand-rolled base64 chunking over `rbv eval`. The body is fetched once in the page and
// parked on window; we then pull it in fixed-size base64 chunks (each well under any CDP message
// limit), reassemble, and only write the file if the byte count matches what the page fetched
// and -- when the page can compute it (crypto.subtle needs a secure context) -- the SHA-256 too.
// Written to <out>.part then renamed, so a failed save never leaves a plausible-looking file.
const SAVE_CHUNK = 768 * 1024; // raw bytes per pull (~1 MB of base64)
async function saveResource(page, url, out, io) {
  if (!url) throw new Error('usage: rbv save <url> [file]   (url may be relative to the tab, blob: or data:)');
  const key = '__rbvSave_' + Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
  const meta = await page.evaluate(async ({ url, key }) => {
    const r = await fetch(url, { credentials: 'include' });
    const buf = new Uint8Array(await r.arrayBuffer());
    window[key] = buf;
    let sha = null;
    try { if (crypto.subtle) sha = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', buf)), b => b.toString(16).padStart(2, '0')).join(''); } catch (e) {}
    return { ok: r.ok, status: r.status, type: r.headers.get('content-type'), size: buf.length, sha, finalUrl: r.url };
  }, { url, key });
  try {
    if (!meta.ok) throw new Error(`HTTP ${meta.status} fetching ${url} (nothing written)`);
    const parts = [];
    for (let off = 0; off < meta.size; off += SAVE_CHUNK) {
      const b64 = await page.evaluate(({ key, off, n }) => {
        const s = window[key].subarray(off, off + n); let bin = '';
        for (let i = 0; i < s.length; i += 0x8000) bin += String.fromCharCode.apply(null, s.subarray(i, i + 0x8000));
        return btoa(bin);
      }, { key, off, n: SAVE_CHUNK });
      parts.push(Buffer.from(b64, 'base64'));
    }
    const data = Buffer.concat(parts);
    if (data.length !== meta.size) throw new Error(`size mismatch: page fetched ${meta.size} bytes, received ${data.length} (nothing written)`);
    const sha = require('crypto').createHash('sha256').update(data).digest('hex');
    if (meta.sha && meta.sha !== sha) throw new Error('SHA-256 mismatch between page and received bytes (nothing written)');
    fs.mkdirSync(path.dirname(out), { recursive: true });
    fs.writeFileSync(out + '.part', data);
    fs.renameSync(out + '.part', out);
    io.log(`saved -> ${out}  ${data.length} bytes  ${meta.type || '?'}  sha256 ${sha.slice(0, 16)}… ` +
      (meta.sha ? '(matches the page)' : '(byte count verified; page had no crypto.subtle)'));
  } finally {
    await page.evaluate((key) => { delete window[key]; }, key).catch(() => {});
  }
}

// --- direct one-shot mode (the mandatory fallback; behaves exactly as before the daemon) ---
async function directRun(argv) {
  const opts = parseArgv(argv);
  let browser;
  try { browser = await connectCDP(opts.endpoint); }
  catch (e) { console.error(unreachableMsg(opts.endpoint, e)); process.exit(4); }
  try {
    await execCmd(browser, opts, { log: console.log, error: console.error });
  } finally {
    // connectOverCDP: do NOT close() the browser (that would close their browser); just disconnect.
    await browser.close().catch(() => {}); // close() on a CDP connection only detaches, leaving the browser running
  }
}

// --- permission: RBV Control (the laptop app) may stand between the tunnel and the browser ---
// Before any live command, say what we are about to do on /rbv-control/hello. RBV Control answers
// "granted", "ask" (it is showing the user a prompt: wait and poll), "denied" or "off". Anything else (no
// app, an older app, the plain .bat tunnel straight to Edge) means there is no gate: carry on.
// Exit 6 = permission refused, so callers can tell it from 4 (unreachable).
const http = require('http');
function controlGet(endpoint, pathAndQuery, timeoutMs = 3000) {
  return new Promise((resolve) => {
    let u; try { u = new URL(pathAndQuery, endpoint); } catch (e) { return resolve(null); }
    const req = http.get(u, { agent: false, timeout: timeoutMs }, (res) => {
      let b = ''; res.setEncoding('utf8');
      res.on('data', (d) => { if (b.length < 65536) b += d; });
      res.on('end', () => { try { const j = JSON.parse(b); resolve(j && j.app === 'RBV Control' ? j : null); } catch (e) { resolve(null); } });
    });
    req.on('error', () => resolve(null));
    req.on('timeout', () => { req.destroy(); resolve(null); });
  });
}
function describeArg(opts) {
  const p = opts.positional || [];
  switch (opts.cmd) {
    case 'goto': case 'save': case 'click': return p[0] || '';
    case 'eval': return (p[0] || '').slice(0, 200);
    case 'size': return p.length >= 2 ? `${p[0]}x${p[1]}` : '';
    case 'shot': case 'reload': return opts.match ? 'tab matching ' + opts.match : '';
    default: return '';
  }
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
async function permission(opts, io = console) {
  const req = Date.now().toString(36) + Math.random().toString(36).slice(2, 8);
  const q = new URLSearchParams({ cmd: opts.cmd || '', arg: describeArg(opts), req }).toString();
  const ask = () => controlGet(opts.endpoint, '/rbv-control/hello?' + q);
  let a = await ask();
  if (!a) return; // no RBV Control in the path
  const waitSecs = parseInt(process.env.RBV_ASK_WAIT || '120', 10);
  const deadline = Date.now() + waitSecs * 1000;
  let told = false, toldBrowser = false;
  for (;;) {
    if (a && a.access === 'granted') {
      if (a.browser !== 'starting') return;
      if (!toldBrowser) { io.error('… RBV Control is starting the RBV Browser on the laptop'); toldBrowser = true; }
    } else if (a && a.access === 'ask') {
      if (!told) { io.error(`⏳ Waiting for ${userName()} to allow this in RBV Control on the laptop (it is showing a prompt; up to ${waitSecs}s)…`); told = true; }
    } else if (a && (a.access === 'denied' || a.access === 'off')) {
      io.error((a.access === 'off'
        ? 'NOT ALLOWED: browser access is switched OFF in RBV Control on the laptop.'
        : `NOT ALLOWED: ${userName()} declined browser access in RBV Control ("Not now").`) +
        `\n  -> do not retry on your own; ask ${userName()} in chat if you need the browser.`);
      process.exit(6);
    } else if (!a) {
      return; // the app went away mid-wait: let the command try and report what it finds
    }
    if (Date.now() > deadline) {
      io.error(`NOT ALLOWED (yet): no answer in RBV Control within ${waitSecs}s.\n  -> ask ${userName()} in chat to press Allow on the laptop, then try again.`);
      process.exit(6);
    }
    await sleep(a && a.access === 'granted' ? 700 : 1500);
    a = await ask();
  }
}

// --- daemon-first client: try the warm daemon, fall back to direct on any absent/dead/stale/
// wedged/pre-ack condition. render/status/connect/setup never reach here (bin/rbv routes them). ---
async function clientMain(argv) {
  if (argv[0] === 'journey') return journeyMain(argv);
  await permission(parseArgv(argv));
  const rbvd = require('./rbvd');
  if (process.env.RBV_NO_DAEMON === '1' || !rbvd.rundirOk()) return directRun(argv);
  const res = await rbvd.tryDaemon(argv);
  if (res.served) {                       // committed after ack — never auto-fallback
    // Do NOT process.exit() straight away: stdout to a pipe is async in Node, and exiting
    // immediately silently truncated large `eval` output to ~16-24 KB (found 2026-11-13 when a
    // 350 KB base64 fetch lost its tail). Flush both streams first, then exit.
    const flush = (s) => new Promise(r => s.write('', r));
    await Promise.all([flush(process.stdout), flush(process.stderr)]);
    process.exit(res.code);
  }
  return directRun(argv);                 // absent / dead / stale / wedged / pre-ack-reject
}

// --- rbv journey [n] [--json]: what happened in the laptop's RBV Browser (tabs, sites, sign-ins, downloads),
// by the user or by the agent, as RBV Control recorded it. Asks permission like any live command; never touches a tab. ---
async function journeyMain(argv) {
  const opts = parseArgv(argv);
  await permission(opts);
  const n = parseInt((opts.positional || [])[0] || '30', 10) || 30;
  const j = await controlGet(opts.endpoint, '/rbv-control/journey?n=' + n, 5000);
  if (!j) { console.error('No journey: RBV Control is not answering on this link.'); process.exit(4); }
  if (j.access && j.access !== 'granted') { console.error('NOT ALLOWED: ' + (j.message || j.access)); process.exit(6); }
  if (argv.includes('--json')) { console.log(JSON.stringify(j.entries || [], null, 1)); return; }
  if (!j.on) { console.log('Journey recording is switched off in RBV Control (Advanced › Settings).'); return; }
  const rows = j.entries || [];
  if (!rows.length) { console.log('Nothing recorded yet.'); return; }
  // the app marks the user's own steps "you"; every other value means the agent
  const names = [agentName(), userName()], width = Math.max(...names.map((n) => n.length));
  for (const e of rows) {
    const who = names[e.who === 'you' ? 1 : 0].padEnd(width);
    const extra = [e.title, e.url].filter(Boolean).join(' · ');
    console.log(`${e.at.slice(11)}  ${who}  ${e.text}${e.tab ? `  [tab ${e.tab}]` : ''}${extra ? '\n          ' + extra : ''}`);
  }
  console.log(`(${rows.length} most recent; who is judged from timing: ${agentName()} = while the server was driving the browser)`);
}

if (require.main === module) {
  clientMain(process.argv.slice(2)).catch(e => { console.error('FAIL', e.message); process.exit(1); });
}

module.exports = { controlGet, permission, parseArgv, execCmd, connectCDP, unreachableMsg, markPage, unmarkPage, DEFAULT_OUT };
