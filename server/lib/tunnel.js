#!/usr/bin/env node
/* rbv tunnel — the server's view of the reverse SSH tunnel (laptop 127.0.0.1:9222 -> server localhost:9222).
 *
 * Why this exists: "RBV Control is open" / "the browser is open" does not mean "the agent can see the browser".
 * Live attach needs TWO independent halves, and they fail differently:
 *   1. TUNNEL  — an sshd session on the server LISTENS on PORT (only the laptop can create this:
 *                the server cannot reach into the laptop, so the laptop must originate `ssh -R`).
 *   2. BROWSER — that listener actually answers CDP (debug browser running on the laptop).
 * Plus a third, sneaky state: a STALE forward. Where sshd has ClientAliveInterval 0 (the default), a
 * laptop that sleeps or drops Wi-Fi leaves the old session holding PORT for hours. A new tunnel then
 * fails with "remote port forwarding failed" and nothing reclaims it. `down` releases it.
 *
 * Verbs:
 *   status            one-shot: which half is up, who owns the forward, how old it is (exit 0 = fully up,
 *                     4 = no tunnel, 5 = tunnel up but no browser answering)
 *   watch [--every s] [--log file]   print a line on every state change (for Monitor / long sessions)
 *   up                explain how the laptop brings it up (the server cannot originate it)
 *   down [--force]    release the forward by ending the sshd session that holds it. Refuses an
 *                     interactive (tty) session unless --force: that would also kill a terminal
 *                     the user may be typing in.
 *
 * Read-only apart from `down`. Owner lookup uses `sudo -n ss -ltnp` (the listener belongs to an sshd
 * process `ss` cannot attribute without root); without sudo it still reports up/down, just no owner.
 */
const { execFileSync } = require('child_process');
const http = require('http');
const fs = require('fs');
const { arg } = require('./_args');
const { agentPhrase, serverHint } = require('./_names');

const PORT = parseInt(process.env.RBV_PORT || '9222', 10);
const VERSION = (() => { try { return fs.readFileSync(require('path').join(__dirname, '..', '..', 'VERSION'), 'utf8').trim(); } catch (e) { return '?'; } })();

function sh(cmd, args) {
  try { return execFileSync(cmd, args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'], timeout: 5000 }); }
  catch (e) { return null; }
}

function listener() {
  const plain = sh('ss', ['-ltnH', `sport = :${PORT}`]) || '';
  if (!plain.trim()) return null;
  const priv = sh('sudo', ['-n', 'ss', '-ltnpH', `sport = :${PORT}`]) || '';
  const m = priv.match(/pid=(\d+)/);
  return { pid: m ? parseInt(m[1], 10) : null };
}

function ownerInfo(pid) {
  if (!pid) return null;
  const out = sh('ps', ['-o', 'etimes=,args=', '-p', String(pid)]);
  if (!out || !out.trim()) return null;
  const [, etimes, args] = out.trim().match(/^(\d+)\s+(.*)$/) || [];
  return { pid, ageSecs: parseInt(etimes, 10), title: args, interactive: /@pts\//.test(args || '') };
}

function cdpVersion(timeoutMs = 3000) {
  return new Promise((resolve) => {
    const req = http.get({ host: '127.0.0.1', port: PORT, path: '/json/version', timeout: timeoutMs }, (res) => {
      let b = ''; res.on('data', (d) => (b += d));
      res.on('end', () => { try { resolve(JSON.parse(b)); } catch (e) { resolve(null); } });
    });
    req.on('error', () => resolve(null));
    req.on('timeout', () => { req.destroy(); resolve(null); });
  });
}

function fmtAge(s) {
  if (s == null || isNaN(s)) return '?';
  if (s < 90) return s + 's';
  if (s < 5400) return Math.round(s / 60) + 'm';
  return (s / 3600).toFixed(1) + 'h';
}

async function probe() {
  const l = listener();
  const owner = l ? ownerInfo(l.pid) : null;
  const ver = l ? await cdpVersion() : null;
  const state = !l ? 'NO_TUNNEL' : ver ? 'UP' : 'NO_BROWSER';
  // RBV Control (the laptop app) answers /rbv-control/info through the tunnel when it is the one carrying it.
  const control = l ? await require('./cdp').controlGet(`http://127.0.0.1:${PORT}`, '/rbv-control/info') : null;
  return { state, owner, browser: ver && ver.Browser, control: control && { version: control.version, mode: control.mode, access: control.access, pending: !!control.pending }, rbv: VERSION };
}

function describe(p) {
  const own = p.owner
    ? (/^sshd/.test(p.owner.title || '')
      ? `held by sshd pid ${p.owner.pid} (${p.owner.interactive ? 'an interactive terminal' : 'a forward-only/background session'}, up ${fmtAge(p.owner.ageSecs)})`
      : `held by a local process, NOT an ssh tunnel: pid ${p.owner.pid} ${(p.owner.title || '').split(' ')[0]}`)
    : 'owner unknown (no sudo)';
  const ctl = p.control
    ? `\n   RBV Control ${p.control.version} on the laptop: ` + ({ granted: `${agentPhrase()} is ALLOWED in right now`, ask: `${agentPhrase()} must ask first (a prompt appears on the laptop)`, off: 'browser access is switched OFF' }[p.control.access] || p.control.access) + (p.control.pending ? ' · a request is waiting for an answer' : '')
    : '';
  if (p.state === 'UP') return `UP ✅  tunnel ${own}; browser answering: ${p.browser}` + ctl;
  if (p.state === 'NO_BROWSER')
    return `HALF ⚠️  tunnel is up (${own}) but nothing answers CDP on the laptop end.` + ctl + `\n` +
      `   Either the debug browser is closed (→ open RBV Control), or this is a STALE forward left by a\n` +
      `   laptop that slept/disconnected (→ if the browser IS open, \`rbv tunnel down\`, then reconnect).`;
  return `DOWN ❌  no tunnel: nothing listens on port ${PORT} here. This is the SSH half, not the browser.\n` +
    `   → open RBV Control on the laptop (it keeps the tunnel up itself).\n` +
    `     Without the app only (no permission prompt: ${agentPhrase()} reaches the browser directly):\n` +
    `     in a spare laptop terminal:  ssh -N -R ${PORT}:127.0.0.1:${PORT} ${serverHint()}`;
}

const stamp = () => new Date().toLocaleString('en-GB', { hour12: false });

async function main(argv) {
  const verb = argv[0] || 'status';
  if (verb === 'status') {
    const p = await probe();
    // --json is for RBV Control on the laptop, which asks this over SSH to decide whether a busy
    // port is a stale forward it may release, or another live session already doing the job.
    if (argv.includes('--json')) console.log(JSON.stringify({ port: PORT, ...p }));
    else console.log(`port ${PORT}: ` + describe(p));
    process.exitCode = p.state === 'UP' ? 0 : p.state === 'NO_TUNNEL' ? 4 : 5;
  } else if (verb === 'watch') {
    const every = parseFloat(arg('every', '5', argv)) * 1000;
    const logf = arg('log', null, argv);
    let last = null;
    const emit = (line) => { console.log(line); if (logf) fs.appendFileSync(logf, line + '\n'); };
    emit(`${stamp()} watching port ${PORT} every ${every / 1000}s (Ctrl-C to stop)`);
    for (;;) {
      const p = await probe();
      const key = p.state + ':' + (p.owner && p.owner.pid);
      if (key !== last) { emit(`${stamp()} ${p.state}` + (p.owner ? ` (sshd ${p.owner.pid})` : '') + (p.browser ? ` ${p.browser}` : '')); last = key; }
      await new Promise((r) => setTimeout(r, every));
    }
  } else if (verb === 'up') {
    const p = await probe();
    console.log(`port ${PORT}: ` + describe(p));
    if (p.state !== 'NO_TUNNEL') return;
    console.log(`
The server cannot open this tunnel: the laptop has to. Open RBV Control on the laptop (client/ in this repo):
it runs the tunnel and the browser, and asks you before ${agentPhrase()} gets in.

Only if you do not use the app (no permission prompt: ${agentPhrase()} reaches the browser directly), either:
  • run \`ssh -N -R ${PORT}:127.0.0.1:${PORT} ${serverHint()}\` on the laptop and leave it open;
  • or add \`RemoteForward ${PORT} 127.0.0.1:${PORT}\` to %USERPROFILE%\\.ssh\\config, so the SSH session
    you talk to ${agentPhrase()} through carries it.
Then: rbv tunnel status   (or rbv tunnel watch to see it come up)`);
    process.exitCode = 4;
  } else if (verb === 'down') {
    const p = await probe();
    if (p.state === 'NO_TUNNEL') { console.log(`nothing listens on port ${PORT}; nothing to release`); return; }
    if (!p.owner) { console.error('cannot identify the owning sshd (needs passwordless sudo for `ss -p`)'); process.exitCode = 1; return; }
    if (!/^sshd/.test(p.owner.title || '')) {
      console.error(`refusing: port ${PORT} is held by pid ${p.owner.pid} (${p.owner.title}), which is not an sshd tunnel`);
      process.exitCode = 3; return;
    }
    if (p.owner.interactive && !argv.includes('--force')) {
      console.error(`refusing: the forward is held by an INTERACTIVE ssh session (pid ${p.owner.pid}, ${p.owner.title}).\n` +
        `Ending it would also close that terminal. Re-run with --force if that is really intended.`);
      process.exitCode = 3; return;
    }
    try { process.kill(p.owner.pid, 'SIGTERM'); } catch (e) {
      // the per-user sshd child is ours, but fall back to sudo if it isn't
      if (sh('sudo', ['-n', 'kill', '-TERM', String(p.owner.pid)]) === null) { console.error('kill failed: ' + e.message); process.exitCode = 1; return; }
    }
    for (let i = 0; i < 20 && listener(); i++) await new Promise((r) => setTimeout(r, 250));
    console.log(listener() ? `sent SIGTERM to sshd ${p.owner.pid} but port ${PORT} is still held` :
      `released port ${PORT} (ended sshd ${p.owner.pid}). The laptop's tunnel will reclaim it if it retries on its own (RBV Control does).`);
  } else {
    console.error('usage: rbv tunnel status|watch [--every s] [--log file]|up|down [--force]');
    process.exitCode = 2;
  }
}

if (require.main === module) main(process.argv.slice(2)).catch((e) => { console.error('FAIL', e.message); process.exit(1); });
module.exports = { probe, describe };
