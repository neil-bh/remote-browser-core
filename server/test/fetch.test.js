// rbv fetch against a local web server: readable text, JS-rendered content, --links, --html, --max, a wall (exit 5)
// and bad arguments. Run: npm test (from server/). Needs the cached Chromium, like rbv render.
const test = require('node:test');
const assert = require('node:assert');
const http = require('node:http');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const PAGES = {
  '/plain': '<title>Plain</title><h1>Hello reader</h1><p>Some text.</p><a href="/other">Other page</a><script>var captcha = 1</script>',
  '/js': '<title>Shell</title><div id=app></div><script>setTimeout(() => app.textContent = "Rendered by script", 200)</script>',
  '/wall': '<title>Just a moment...</title><p>Verify you are human by completing the action below.</p>',
  '/long': '<title>Long</title><p>' + 'word '.repeat(2000) + '</p>',
};

let base, server;
test.before(async () => {
  server = http.createServer((req, res) => {
    const body = PAGES[req.url];
    res.writeHead(body ? 200 : 404, { 'content-type': 'text/html' });
    res.end(body || 'not found');
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  base = `http://127.0.0.1:${server.address().port}`;
});
test.after(() => server.close());

const FETCH = path.join(__dirname, '..', 'lib', 'fetch.js');
// async so the test's own web server keeps answering while the fetch runs
function fetch(...args) {
  return new Promise((resolve) => {
    const { spawn } = require('node:child_process');
    const p = spawn(process.execPath, [FETCH, ...args, '--wait', '300']);
    let out = '', err = '';
    p.stdout.on('data', (d) => (out += d));
    p.stderr.on('data', (d) => (err += d));
    p.on('close', (code) => resolve({ code, out, err }));
  });
}

test('readable text, no wall even though a script says captcha', async () => {
  const r = await fetch('--url', base + '/plain');
  assert.strictEqual(r.code, 0, r.err);
  assert.match(r.out, /^# http:\/\/127\.0\.0\.1:\d+\/plain \| HTTP 200 \| Plain\n/);
  assert.match(r.out, /Hello reader/);
  assert.doesNotMatch(r.out, /WALL|var captcha/);
});

test('waits for content a script draws', async () => {
  const r = await fetch('--url', base + '/js');
  assert.strictEqual(r.code, 0, r.err);
  assert.match(r.out, /Rendered by script/);
});

test('--links lists links; --html gives the DOM, still no wall', async () => {
  const l = await fetch('--url', base + '/plain', '--links');
  assert.match(l.out, /--- links ---\nOther page -> http:\/\/127\.0\.0\.1:\d+\/other/);
  const h = await fetch('--url', base + '/plain', '--html');
  assert.strictEqual(h.code, 0, h.err);
  assert.match(h.out, /<h1>Hello reader<\/h1>/);
});

test('a bot wall exits 5 and says so in the header', async () => {
  const r = await fetch('--url', base + '/wall');
  assert.strictEqual(r.code, 5);
  assert.match(r.out.split('\n')[0], /WALL:/);
});

test('--max truncates and says so; --max 0 prints it all', async () => {
  const t = await fetch('--url', base + '/long', '--max', '100');
  assert.match(t.out, /truncated at 100 of \d+ chars/);
  const all = await fetch('--url', base + '/long', '--max', '0');
  assert.ok(all.out.length > 9000 && !/truncated/.test(all.out));
});

test('bad arguments exit 2', () => {
  for (const args of [[], ['--url', 'ftp://x'], ['--url', 'https://x', '--max', 'lots']]) {
    const r = spawnSync(process.execPath, [FETCH, ...args], { encoding: 'utf8' });
    assert.strictEqual(r.status, 2, args.join(' ') + ': ' + r.stderr);
  }
});

test('render --local-storage seeds the page before its scripts run; a bad file exits 2', async (t) => {
  const fs = require('node:fs'), os = require('node:os');
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rbv-shot-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const store = path.join(dir, 'store.json'), png = path.join(dir, 'shot.png');
  fs.writeFileSync(store, JSON.stringify({ token: 'abc' }));
  const seen = [];
  const site = http.createServer((req, res) => {
    seen.push(req.url);
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end('<script>fetch("/got-" + localStorage.getItem("token"))</script>');
  });
  await new Promise((r) => site.listen(0, '127.0.0.1', r));
  t.after(() => site.close());
  const shoot = (file) => new Promise((resolve) => {
    const p = require('node:child_process').spawn(process.execPath, [path.join(__dirname, '..', 'lib', 'shoot.js'),
      '--url', `http://127.0.0.1:${site.address().port}/`, '--out', png, '--wait', '300', '--local-storage', file]);
    p.on('close', resolve);
  });
  assert.strictEqual(await shoot(store), 0);
  assert.ok(seen.includes('/got-abc'), seen.join(' '));
  assert.ok(fs.statSync(png).size > 0);
  fs.writeFileSync(store, 'not json');
  assert.strictEqual(await shoot(store), 2);
});

test('render checks certificates unless --insecure, which --local-storage refuses', async (t) => {
  const fs = require('node:fs'), os = require('node:os'), { spawn } = require('node:child_process');
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'rbv-tls-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const key = path.join(dir, 'key.pem'), cert = path.join(dir, 'cert.pem'), png = path.join(dir, 'shot.png');
  const made = spawnSync('openssl', ['req', '-x509', '-newkey', 'rsa:2048', '-nodes', '-days', '1', '-subj', '/CN=localhost', '-keyout', key, '-out', cert]);
  if (made.status !== 0) return t.skip('openssl not available');
  let seen = 0;
  const site = require('node:https').createServer({ key: fs.readFileSync(key), cert: fs.readFileSync(cert) }, (req, res) => { seen++; res.end('ok'); });
  await new Promise((r) => site.listen(0, '127.0.0.1', r));
  t.after(() => site.close());
  const shoot = (...extra) => new Promise((resolve) => {
    const p = spawn(process.execPath, [path.join(__dirname, '..', 'lib', 'shoot.js'),
      '--url', `https://127.0.0.1:${site.address().port}/`, '--out', png, '--wait', '300', ...extra]);
    let err = '';
    p.stderr.on('data', (d) => (err += d));
    p.on('close', (code) => resolve({ code, err }));
  });
  const checked = await shoot();
  assert.strictEqual(seen, 0);
  assert.match(checked.err, /ERR_CERT[\s\S]*--insecure/);
  assert.strictEqual((await shoot('--insecure')).code, 0);
  assert.ok(seen > 0);
  assert.strictEqual((await shoot('--insecure', '--local-storage', 'x.json')).code, 2);
});
