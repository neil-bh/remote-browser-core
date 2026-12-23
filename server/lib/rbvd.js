#!/usr/bin/env node
/* rbvd — OPTIONAL warm live-CDP connection keeper for rbv.
 *
 * One job: hold a warm chromium.connectOverCDP() attachment to the SSH-tunnelled
 * laptop browser at localhost:$RBV_PORT and execute the existing live verbs over it,
 * so a burst of connect->shot->eval->shot commands pays the ~0.7s connect cost once
 * instead of per command. HEADLESS render (rbv render, lib/shoot.js) is untouched.
 *
 * It is a pure cache: every rbv command still works identically with the daemon absent,
 * dead, or stale — the client falls back to direct one-shot mode (lib/cdp.js). The daemon
 * holds ONLY a CDP client websocket, so crash / SIGKILL / idle-exit / S5 just DETACH from
 * the user's browser (never close it). It self-exits after RBV_DAEMON_IDLE_SECS (default 600) idle,
 * generates no input, and holds no wake locks, so it never keeps the server awake.
 *
 * Subcommands (via `rbv daemon <sub>`):  run | status | stop | start
 * IPC: newline-delimited JSON over a unix socket in a user-private 0700 runtime dir. Never TCP.
 */
'use strict';
const net = require('net');
const fs = require('fs');
const path = require('path');
const http = require('http');
const os = require('os');
const util = require('util');
const { spawn } = require('child_process');
const { agentName } = require('./_names');

const IDLE_SECS = Math.max(5, parseInt(process.env.RBV_DAEMON_IDLE_SECS || '600', 10) || 600);
const VERBS = new Set(['pages', 'shot', 'goto', 'click', 'eval', 'reload', 'size', 'clear', 'unmark']);
const CTRL = new Set(['ping', 'dstatus', 'stop']);
const CONN_ERR = /Target closed|has been closed|websocket|ECONNRESET|disconnected|not connected/i;

// ---------------------------------------------------------------------------
// runtime dir / paths / security
// ---------------------------------------------------------------------------
function baseDir() {
  if (process.env.RBV_DAEMON_SOCK) return path.dirname(path.resolve(process.env.RBV_DAEMON_SOCK));
  const xdg = process.env.XDG_RUNTIME_DIR;
  return xdg ? path.join(xdg, 'rbv') : path.join(os.tmpdir(), 'rbv-' + process.getuid());
}
function dirIsPrivate(dir) {
  try {
    const st = fs.lstatSync(dir);
    return st.isDirectory() && !st.isSymbolicLink()
      && st.uid === process.getuid()
      && (st.mode & 0o077) === 0; // no group/other access => user-private (0700-equivalent)
  } catch (e) { return false; }
}
// Returns the runtime dir if it is (or can be made) user-private, else null.
function ensureDir() {
  const dir = baseDir();
  try { if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true, mode: 0o700 }); } catch (e) {}
  return dirIsPrivate(dir) ? dir : null;
}
function rundirOk() { return ensureDir() !== null; }
function sockPath() { return process.env.RBV_DAEMON_SOCK || path.join(baseDir(), 'rbvd.sock'); }
function pidPath() { return path.join(baseDir(), 'rbvd.pid'); }
function logPath() { return path.join(baseDir(), 'rbvd.log'); }
function stampPath() { return path.join(baseDir(), 'last-spawn'); }

// ---------------------------------------------------------------------------
// small helpers
// ---------------------------------------------------------------------------
function sleep(ms) { return new Promise(r => setTimeout(r, ms)); }
function readPid() { try { return parseInt(fs.readFileSync(pidPath(), 'utf8').trim(), 10) || null; } catch (e) { return null; } }
function pidIsRbvd(pid) { try { return fs.readFileSync('/proc/' + pid + '/cmdline', 'utf8').includes('rbvd.js'); } catch (e) { return false; } }
function isAlive(pid) { try { process.kill(pid, 0); return true; } catch (e) { return e.code === 'EPERM'; } }
// SIGTERM the recorded pid ONLY after verifying it is really an rbvd process (never an unrelated pid).
function killVerifiedPid() { const pid = readPid(); if (pid && pidIsRbvd(pid)) { try { process.kill(pid, 'SIGTERM'); } catch (e) {} } }
// Remove a stale socket file (only if it is a socket we own) + kill a verified stale daemon.
function reapStale() {
  const s = sockPath();
  try { const st = fs.lstatSync(s); if (st.isSocket() && st.uid === process.getuid()) fs.unlinkSync(s); } catch (e) {}
  killVerifiedPid();
}

// ---------------------------------------------------------------------------
// CLIENT helpers (used by lib/cdp.js clientMain, and by the daemon subcommands)
// ---------------------------------------------------------------------------
// Fire-and-forget spawn of the daemon; throttled so a burst does not spawn repeatedly.
function maybeSpawn(force) {
  if (process.env.RBV_NO_DAEMON === '1') return;
  const dir = ensureDir();
  if (!dir) return;
  if (!force) {
    try { if (Date.now() - fs.statSync(stampPath()).mtimeMs < 30000) return; } catch (e) {}
  }
  try { fs.writeFileSync(stampPath(), ''); } catch (e) {}
  let logfd;
  try { logfd = fs.openSync(logPath(), 'a'); } catch (e) { logfd = 'ignore'; }
  try {
    const child = spawn(process.execPath, [__filename, 'run'], {
      detached: true,
      stdio: ['ignore', logfd, logfd],
      env: process.env,
    });
    child.unref();
  } catch (e) { /* spawn failure is invisible: client already runs direct */ }
  if (typeof logfd === 'number') { try { fs.closeSync(logfd); } catch (e) {} }
}

// Try the warm daemon. Resolves { served:true, code } (daemon handled it — client exits code,
// never falls back) or { served:false } (client must run direct). Implements the client decision
// tree: absent -> spawn+direct; stale -> reap+spawn+direct; wedged (no ack) -> reap+direct;
// ack -> committed. Buffers out/err until ack so a pre-ack rejection cleanly falls back.
function tryDaemon(argv) {
  return new Promise((resolve) => {
    const dir = ensureDir();
    if (!dir) return resolve({ served: false });
    const conn = net.connect(sockPath());
    let settled = false, acked = false, exitCode = null, preAckReject = false;
    let buf = '', pre = [];
    let ackTimer = null;
    const done = (r) => { if (!settled) { settled = true; resolve(r); } };
    const connTimer = setTimeout(() => { try { conn.destroy(); } catch (e) {} reapStale(); maybeSpawn(); done({ served: false }); }, 250);

    const writeEv = (ev) => {
      if (ev.t === 'out') process.stdout.write(ev.d + '\n');
      else if (ev.t === 'err') process.stderr.write(ev.d + '\n');
    };
    const diedAfterAck = () => {
      const verb = argv[0];
      if (verb === 'click' || verb === 'eval')
        process.stderr.write('rbv: daemon died mid-command — ' + verb + ' may or may not have run; re-run to use direct mode\n');
      else
        process.stderr.write('rbv: daemon died mid-command — re-run (will use direct mode)\n');
    };

    conn.on('connect', () => {
      clearTimeout(connTimer);
      ackTimer = setTimeout(() => { if (!acked) { try { conn.destroy(); } catch (e) {} reapStale(); done({ served: false }); } }, 2000);
      try { conn.write(JSON.stringify({ v: 1, argv, cwd: process.cwd(), agent: agentName() }) + '\n'); } catch (e) {}
    });
    conn.on('data', (d) => {
      buf += d.toString();
      let nl;
      while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl); buf = buf.slice(nl + 1);
        if (!line) continue;
        let ev; try { ev = JSON.parse(line); } catch (e) { continue; }
        if (ev.t === 'ack') { acked = true; if (ackTimer) clearTimeout(ackTimer); for (const b of pre) writeEv(b); pre = []; }
        else if (!acked && (ev.t === 'out' || ev.t === 'err')) pre.push(ev);
        else if (ev.t === 'out' || ev.t === 'err') writeEv(ev);
        else if (ev.t === 'exit') { if (acked) exitCode = ev.c; else preAckReject = true; }
      }
    });
    conn.on('error', (e) => {
      clearTimeout(connTimer); if (ackTimer) clearTimeout(ackTimer);
      if (settled) return;
      if (acked) { diedAfterAck(); return done({ served: true, code: 1 }); }
      if (e && e.code === 'ENOENT') { maybeSpawn(); return done({ served: false }); }
      reapStale(); maybeSpawn(); done({ served: false });
    });
    conn.on('close', () => {
      clearTimeout(connTimer); if (ackTimer) clearTimeout(ackTimer);
      if (settled) return;
      if (preAckReject) return done({ served: false });
      if (exitCode != null) return done({ served: true, code: exitCode });
      if (acked) { diedAfterAck(); return done({ served: true, code: 1 }); }
      done({ served: false });
    });
  });
}

// ---------------------------------------------------------------------------
// DAEMON (run mode)
// ---------------------------------------------------------------------------
function serveDaemon() {
  const dir = ensureDir();
  if (!dir) process.exit(0); // refuse to run in a non-private runtime dir
  const SOCK = sockPath();

  // truncate an oversized log, then log start
  try { if (fs.statSync(logPath()).size > 262144) fs.truncateSync(logPath(), 0); } catch (e) {}

  let server = null;
  let iOwn = false; // set true ONLY after WE win the bind — losers must never touch the socket/pidfile
  let myIno = null; // inode of OUR socket, remembered at bind, so cleanup never removes a newer daemon's
  let cachedBrowser = null, cachedEndpoint = null, lastConnUse = 0;
  let lastActivity = Date.now();
  let inFlight = 0;
  let shuttingDown = false;
  const startedAt = Date.now();
  let chain = Promise.resolve(); // serialize live verbs (shared connection + mark/unmark sequence)

  function logline(s) { try { fs.appendFileSync(logPath(), new Date().toISOString() + ' ' + s + '\n'); } catch (e) {} }
  function safeEnd(sock) { try { sock.end(); } catch (e) {} }
  function dropConn() {
    if (cachedBrowser) { const b = cachedBrowser; cachedBrowser = null; cachedEndpoint = null; b.close().catch(() => {}); }
    // b.close() on a CDP connection only DETACHES — never closes the user's browser.
  }
  function cleanup() {
    dropConn(); // detach from the user's browser on every exit path (harmless if never connected)
    try { if (server) server.close(); } catch (e) {}
    if (!iOwn) return; // a racer that lost the bind must not remove the winner's socket/pidfile
    // Unlink SOCK only if it is STILL the socket we created. If this daemon was orphaned (its
    // socket reclaimed by a newer winner) the path now holds a different inode — deleting it would
    // knock out the live daemon and force a needless respawn. Only remove a matching (or unknown) inode.
    try { const st = fs.lstatSync(SOCK); if (myIno == null || st.ino === myIno) fs.unlinkSync(SOCK); } catch (e) {}
    try { if (readPid() === process.pid) fs.unlinkSync(pidPath()); } catch (e) {}
  }
  function shutdown(code) {
    if (shuttingDown) return; shuttingDown = true;
    const start = Date.now();
    (function drain() {
      if (inFlight === 0 || Date.now() - start > 3000) { cleanup(); process.exit(code); return; }
      setTimeout(drain, 50);
    })();
  }

  // HTTP /json/version preflight — catches a half-open tunnel after S3 resume where playwright's
  // 'disconnected' event never fires.
  function preflight(endpoint) {
    return new Promise((resolve) => {
      const req = http.get(endpoint + '/json/version', { timeout: 1500 }, (res) => { res.resume(); resolve(res.statusCode === 200); });
      req.on('timeout', () => { req.destroy(); resolve(false); });
      req.on('error', () => resolve(false));
    });
  }

  async function getConnection(C, endpoint) {
    if (cachedBrowser && cachedEndpoint !== endpoint) dropConn(); // RBV_PORT changed => detach old
    if (cachedBrowser) {
      if (!cachedBrowser.isConnected()) dropConn();
      else if (Date.now() - lastConnUse > 30000 && !(await preflight(endpoint))) dropConn();
    }
    if (!cachedBrowser) {
      const b = await C.connectCDP(endpoint);
      cachedBrowser = b; cachedEndpoint = endpoint;
      b.on('disconnected', () => { if (cachedBrowser === b) { cachedBrowser = null; cachedEndpoint = null; } });
    }
    lastConnUse = Date.now();
    return cachedBrowser;
  }

  function withWatchdog(ms, fn) {
    return new Promise((resolve, reject) => {
      let done = false;
      const t = setTimeout(() => { if (!done) { done = true; reject(new Error('command timed out')); } }, ms);
      Promise.resolve().then(fn).then(
        v => { if (!done) { done = true; clearTimeout(t); resolve(v); } },
        e => { if (!done) { done = true; clearTimeout(t); reject(e); } });
    });
  }

  async function execRequest(sock, req, send) {
    const C = require('./cdp'); // lazy: keeps the load-time graph acyclic
    const t0 = Date.now();
    let opts;
    try { opts = C.parseArgv(req.argv); }
    catch (e) { send({ t: 'err', d: 'FAIL ' + e.message }); send({ t: 'exit', c: 1 }); safeEnd(sock); return; }
    // the caller's configured name, not the one this daemon was started with
    if (typeof req.agent === 'string') opts.agent = req.agent;
    // resolve a relative --out against the CALLER's cwd (the daemon's cwd differs)
    if (opts.out && !path.isAbsolute(opts.out)) opts.out = path.resolve(req.cwd || process.cwd(), opts.out);
    const io = { log: (...a) => send({ t: 'out', d: util.format(...a) }), error: (...a) => send({ t: 'err', d: util.format(...a) }) };
    inFlight++;
    let code = 0;
    try {
      code = await withWatchdog(90000, async () => {
        let browser;
        try { browser = await getConnection(C, opts.endpoint); }
        catch (e) { io.error(C.unreachableMsg(opts.endpoint, e)); dropConn(); return 4; }
        try {
          await C.execCmd(browser, opts, io);
        } catch (e) {
          if (CONN_ERR.test(e.message || '')) {           // connection-level failure at dispatch: safe to retry once
            dropConn();
            try { browser = await getConnection(C, opts.endpoint); }
            catch (e2) { io.error(C.unreachableMsg(opts.endpoint, e2)); return 4; }
            try { await C.execCmd(browser, opts, io); }
            catch (e3) { io.error('FAIL', e3.message); return 1; }
          } else { io.error('FAIL', e.message); return 1; }
        }
        if (opts.cmd === 'clear' || opts.cmd === 'unmark') dropConn(); // "clear" honestly means detached
        return 0;
      });
    } catch (e) {
      io.error('FAIL', (e && e.message) || 'timeout'); dropConn(); code = 1;
    } finally {
      inFlight--; lastActivity = Date.now();
    }
    send({ t: 'exit', c: code }); safeEnd(sock);
    logline(opts.cmd + ' ' + (code === 0 ? 'ok' : 'exit=' + code) + ' ' + (Date.now() - t0) + 'ms'); // never logs argv/payload
  }

  function handleControl(sock, verb, send) {
    if (verb === 'ping') { send({ t: 'out', d: 'pong' }); send({ t: 'exit', c: 0 }); safeEnd(sock); return; }
    if (verb === 'dstatus') {
      const now = Date.now();
      send({ t: 'out', d: JSON.stringify({
        pid: process.pid, sock: SOCK,
        uptime: Math.round((now - startedAt) / 1000),
        idle: Math.round((now - lastActivity) / 1000), idleMax: IDLE_SECS,
        cdp: (cachedBrowser && cachedBrowser.isConnected()) ? cachedEndpoint : null,
      }) });
      send({ t: 'exit', c: 0 }); safeEnd(sock); return;
    }
    if (verb === 'stop') { send({ t: 'out', d: 'stopping' }); send({ t: 'exit', c: 0 }); safeEnd(sock); shutdown(0); return; }
  }

  function handleRequest(sock, req) {
    const send = (obj) => { try { sock.write(JSON.stringify(obj) + '\n'); } catch (e) {} };
    if (!req || req.v !== 1 || !Array.isArray(req.argv) || !req.argv.length) {
      send({ t: 'err', d: 'rbvd: unknown/bad request' }); send({ t: 'exit', c: 2 }); safeEnd(sock); return;
    }
    const verb = req.argv[0];
    if (CTRL.has(verb)) return handleControl(sock, verb, send);
    if (!VERBS.has(verb)) { send({ t: 'err', d: 'rbvd: unknown/bad request' }); send({ t: 'exit', c: 2 }); safeEnd(sock); return; }
    lastActivity = Date.now();
    // ack on ACCEPT (before queuing): guarantees the client never ack-times-out while this request
    // waits behind a slow verb in the mutex (which would double-execute via direct fallback). Still
    // at-most-once: no ack => not yet queued => nothing ran; after ack the client never falls back.
    send({ t: 'ack' });
    chain = chain.then(() => execRequest(sock, req, send)).catch((e) => { logline('exec error ' + (e && e.message)); });
  }

  function onConn(sock) {
    let buf = '', handled = false;
    sock.setEncoding('utf8');
    const noLine = setTimeout(() => { if (!handled) safeEnd(sock); }, 5000);
    sock.on('data', (d) => {
      buf += d;
      if (buf.length > 65536) { clearTimeout(noLine); safeEnd(sock); return; }
      const nl = buf.indexOf('\n');
      if (nl < 0 || handled) return;
      handled = true; clearTimeout(noLine);
      let req; try { req = JSON.parse(buf.slice(0, nl)); } catch (e) { req = null; }
      handleRequest(sock, req);
    });
    sock.on('error', () => {});
  }

  // --- startup: win the bind race, then set up. Bind FIRST and unlink ONLY a ping-verified
  // stale socket; a loser exits(0) before any handler is registered, so it can never remove the
  // winner's socket. (A pre-emptive unconditional unlink would delete a live racer's socket.)
  function bindOrExit() {
    return new Promise((resolve) => {
      let triedStale = false;
      const attempt = () => {
        const srv = net.createServer(onConn);
        srv.once('error', (e) => {
          if (e.code === 'EADDRINUSE') {
            pingExisting(SOCK).then((live) => {
              if (live) process.exit(0);                                   // a live daemon owns it — stand down
              if (!triedStale) { triedStale = true; try { fs.unlinkSync(SOCK); } catch (er) {} return attempt(); } // stale file — reclaim once
              process.exit(0);                                             // lost the stale-rebind race
            });
            return;
          }
          logline('server error ' + e.code); process.exit(1);
        });
        srv.listen(SOCK, () => {
          server = srv; iOwn = true;
          try { myIno = fs.lstatSync(SOCK).ino; } catch (e) {} // remember OUR socket for the cleanup inode guard
          resolve();
        });
      };
      attempt();
    });
  }

  process.umask(0o077);
  (async () => {
    await bindOrExit(); // resolves only for the winner; losers have already exited(0) with no side effects
    try { fs.chmodSync(SOCK, 0o600); } catch (e) {}
    try { fs.writeFileSync(pidPath(), String(process.pid)); } catch (e) {}
    logline('started pid=' + process.pid + ' idle=' + IDLE_SECS + 's');

    // idle sweep + S3-suspend detection via wallclock drift
    const tick = Math.max(1000, Math.min(30000, Math.floor(IDLE_SECS * 1000 / 2)));
    let expected = Date.now() + tick;
    setInterval(() => {
      const now = Date.now();
      const drift = now - expected; expected = now + tick;
      if (drift > 120000) { // we were suspended (S3): the tunnel's TCP died with it
        logline('wallclock jump ' + Math.round(drift / 1000) + 's (suspend/resume) — dropping cached CDP');
        dropConn();
        if (now - lastActivity > IDLE_SECS * 1000) { logline('idle after resume — exiting'); return shutdown(0); }
      }
      if (inFlight === 0 && now - lastActivity > IDLE_SECS * 1000) { logline('idle-exit'); shutdown(0); }
    }, tick);

    process.on('SIGTERM', () => shutdown(0));
    process.on('SIGINT', () => shutdown(0));
    process.on('SIGHUP', () => shutdown(0));
    process.on('exit', () => { try { cleanup(); } catch (e) {} });
    process.on('uncaughtException', (e) => { logline('uncaught ' + (e && e.message)); shutdown(1); });
    process.on('unhandledRejection', (e) => { logline('unhandledRejection ' + (e && e.message)); });
  })();
}

// Startup-race probe: does a LIVE listener currently own SOCK? A successful connect proves one
// does — the kernel accepts into the listen backlog even when the daemon is mid-CDP-burst and too
// busy to answer at the app level, so a busy owner is never misread as stale and orphaned. Only an
// explicit ECONNREFUSED/ENOENT (a socket file with no listener behind it) counts as reclaimable
// stale; anything ambiguous (a hung connect) is assumed live, so we stand down rather than risk
// unlinking a live daemon's socket.
function pingExisting(sock) {
  return new Promise((resolve) => {
    const c = net.connect(sock);
    const to = setTimeout(() => { try { c.destroy(); } catch (e) {} resolve(true); }, 1000);
    c.on('connect', () => { clearTimeout(to); try { c.destroy(); } catch (e) {} resolve(true); });
    c.on('error', (e) => { clearTimeout(to); resolve(!(e && (e.code === 'ECONNREFUSED' || e.code === 'ENOENT'))); });
  });
}

// ---------------------------------------------------------------------------
// `rbv daemon <sub>` — status / stop / start (client side)
// ---------------------------------------------------------------------------
// One-shot control query over the socket; returns the joined 'out' text, or null if no daemon.
function queryDaemon(verb) {
  return new Promise((resolve) => {
    if (!rundirOk()) return resolve(null);
    const c = net.connect(sockPath());
    let out = '', buf = '', ok = false;
    const to = setTimeout(() => { try { c.destroy(); } catch (e) {} resolve(ok ? out : null); }, 3000);
    c.on('connect', () => { try { c.write(JSON.stringify({ v: 1, argv: [verb], cwd: '/' }) + '\n'); } catch (e) {} });
    c.on('data', (d) => {
      buf += d.toString(); let nl;
      while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl); buf = buf.slice(nl + 1); if (!line) continue;
        let ev; try { ev = JSON.parse(line); } catch (e) { continue; }
        if (ev.t === 'out') { out += (out ? '\n' : '') + ev.d; ok = true; }
        else if (ev.t === 'exit') { clearTimeout(to); try { c.destroy(); } catch (e) {} resolve(ok ? out : null); }
      }
    });
    c.on('error', () => { clearTimeout(to); resolve(null); });
    c.on('close', () => { clearTimeout(to); resolve(ok ? out : null); });
  });
}

async function waitForDaemon(ms) {
  const end = Date.now() + (ms || 4000);
  while (Date.now() < end) { if (await queryDaemon('dstatus')) return true; await sleep(150); }
  return false;
}

async function cmdStatus() {
  const st = await queryDaemon('dstatus');
  if (!st) { console.log('rbvd: not running'); process.exit(1); }
  let d; try { d = JSON.parse(st); } catch (e) { console.log('rbvd: running (unparseable status)'); process.exit(0); }
  console.log('rbvd: running (pid ' + d.pid + ')');
  console.log('socket: ' + d.sock);
  console.log('uptime: ' + d.uptime + 's   idle: ' + d.idle + 's / ' + d.idleMax + 's');
  console.log('cdp: ' + (d.cdp ? 'connected (' + d.cdp + ')' : 'not connected'));
  process.exit(0);
}

async function cmdStop() {
  const pid = readPid();
  const running = (pid && pidIsRbvd(pid)) || (await queryDaemon('dstatus'));
  if (!running) { console.log('rbvd: not running'); process.exit(1); }
  await queryDaemon('stop'); // asks the daemon to drain + clean up + exit
  const target = pid;
  for (let i = 0; i < 30; i++) { if (!target || !isAlive(target)) break; await sleep(100); }
  if (target && isAlive(target) && pidIsRbvd(target)) { try { process.kill(target, 'SIGTERM'); } catch (e) {} await sleep(200); }
  console.log(target ? 'rbvd: stopped (pid ' + target + ')' : 'rbvd: stopped');
  process.exit(0);
}

async function cmdStart() {
  if (!rundirOk()) { console.log('rbvd: cannot start (runtime dir is not user-private)'); process.exit(1); }
  if (!(await queryDaemon('dstatus'))) { maybeSpawn(true); await waitForDaemon(); }
  await cmdStatus();
}

// ---------------------------------------------------------------------------
if (require.main === module) {
  const sub = process.argv[2] || 'status';
  if (sub === 'run') serveDaemon();
  else if (sub === 'status') cmdStatus();
  else if (sub === 'stop') cmdStop();
  else if (sub === 'start') cmdStart();
  else { process.stderr.write('rbvd: unknown subcommand: ' + sub + '\n'); process.exit(2); }
}

module.exports = { sockPath, rundirOk, ensureDir, tryDaemon, maybeSpawn, queryDaemon };
