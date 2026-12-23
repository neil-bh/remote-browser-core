// bin/rbv itself: the config file (environment wins, parsed and never executed) and plugin dispatch.
// Every run gets its own HOME, so no real config or plugin is read. Run: npm test (from server/).
const test = require('node:test');
const assert = require('node:assert');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const SERVER = path.join(__dirname, '..');
const RBV = path.join(SERVER, 'bin', 'rbv');
const DUMP = '#!/bin/sh\necho "args=$*"\necho "home=$RBV_HOME"\necho "port=$RBV_PORT"\n' +
  'echo "hint=$RBV_SERVER_HINT"\necho "user=$RBV_USER_NAME"\necho "agent=$RBV_AGENT_NAME"\nexit 7\n';

function sandbox(t, config) {
  const home = fs.mkdtempSync(path.join(os.tmpdir(), 'rbv-test-'));
  t.after(() => fs.rmSync(home, { recursive: true, force: true }));
  const plugins = path.join(home, '.config', 'rbv', 'plugins');
  const bin = path.join(home, 'bin');
  fs.mkdirSync(plugins, { recursive: true });
  fs.mkdirSync(bin);
  if (config !== undefined) fs.writeFileSync(path.join(home, '.config', 'rbv', 'config'), config);
  const plugin = (dir, name, body = DUMP) => fs.writeFileSync(path.join(dir, name), body, { mode: 0o755 });
  const run = (args, env = {}) => spawnSync(RBV, args, {
    encoding: 'utf8', cwd: home, env: { HOME: home, PATH: `${bin}:${path.dirname(process.execPath)}:/usr/bin:/bin`, ...env },
  });
  return { home, plugins, bin, plugin, run };
}

test('defaults without a config file', (t) => {
  const s = sandbox(t);
  s.plugin(s.plugins, 'rbv-dump');
  const r = s.run(['dump']);
  assert.match(r.stdout, /port=9222\nhint=user@your-server\nuser=the user\nagent=Agent\n/, r.stderr);
});

test('config values are read; the environment wins', (t) => {
  const s = sandbox(t, '# comment\nRBV_SERVER_HINT=me@box\r\n RBV_USER_NAME = "Sam Smith"\nRBV_AGENT_NAME=Robo');
  s.plugin(s.plugins, 'rbv-dump');
  assert.match(s.run(['dump']).stdout, /hint=me@box\nuser=Sam Smith\nagent=Robo\n/);
  assert.match(s.run(['dump'], { RBV_AGENT_NAME: 'FromEnv' }).stdout, /user=Sam Smith\nagent=FromEnv\n/);
});

test('the config file is never executed, and only known keys are taken', (t) => {
  const s = sandbox(t, 'touch ran-line\nRBV_USER_NAME=$(touch ran-value)\nRBV_AGENT_NAME=`touch ran-tick`\nPATH=/nowhere\nRBV_PORT=1\n');
  s.plugin(s.plugins, 'rbv-dump');
  const r = s.run(['dump']);
  assert.match(r.stdout, /port=9222\nhint=user@your-server\nuser=\$\(touch ran-value\)\nagent=`touch ran-tick`\n/, r.stderr);
  assert.deepStrictEqual(fs.readdirSync(s.home).filter((f) => f.startsWith('ran-')), []);
});

test('plugin in the plugin dir gets the args, RBV_HOME and its exit code back; it beats PATH', (t) => {
  const s = sandbox(t);
  s.plugin(s.plugins, 'rbv-dump');
  s.plugin(s.bin, 'rbv-dump', '#!/bin/sh\necho from-path\n');
  const r = s.run(['dump', 'a b', '--x']);
  assert.strictEqual(r.status, 7, r.stderr);
  assert.match(r.stdout, new RegExp(`args=a b --x\\nhome=${SERVER}\\n`));
});

test('plugin found on PATH, and in RBV_PLUGIN_DIR', (t) => {
  const s = sandbox(t);
  s.plugin(s.bin, 'rbv-on-path');
  assert.strictEqual(s.run(['on-path']).status, 7);
  const other = path.join(s.home, 'other');
  fs.mkdirSync(other);
  s.plugin(other, 'rbv-elsewhere');
  assert.strictEqual(s.run(['elsewhere'], { RBV_PLUGIN_DIR: other }).status, 7);
});

test('no plugin: unknown command, exit 2', (t) => {
  const s = sandbox(t);
  const r = s.run(['nothing']);
  assert.strictEqual(r.status, 2);
  assert.match(r.stderr, /unknown command 'nothing'/);
});

test('bad plugin names are never run', (t) => {
  const s = sandbox(t);
  // each of these exists and is executable, so only the name check stops it
  for (const name of ['rbv-Upper', 'rbv-1x', 'rbv-a_b', 'rbv-a.sh']) s.plugin(s.plugins, name);
  fs.mkdirSync(path.join(s.plugins, 'rbv-x'));
  s.plugin(s.home, 'escape');
  for (const name of ['Upper', '1x', 'a_b', 'a.sh', 'x/../../../../escape', '../escape']) {
    const r = s.run([name]);
    assert.strictEqual(r.status, 2, name + ': ' + r.stdout + r.stderr);
    assert.strictEqual(r.stdout, '', name);
  }
});

test('help lists plugins by name, not ones a built-in hides', (t) => {
  const s = sandbox(t);
  s.plugin(s.plugins, 'rbv-alpha');
  s.plugin(s.bin, 'rbv-beta');
  s.plugin(s.plugins, 'rbv-render');
  const r = s.run(['help']);
  assert.strictEqual(r.status, 0, r.stderr);
  assert.match(r.stdout, /Installed plugins:\n  alpha\n  beta\n$/);
});

test('with no tunnel every hint leads with RBV Control and labels the raw tunnel as ungated', async (t) => {
  const s = sandbox(t);
  // a port that was just free, so nothing is listening on it
  const probe = require('node:net').createServer();
  await new Promise((r) => probe.listen(0, '127.0.0.1', r));
  const env = { RBV_PORT: String(probe.address().port) };
  await new Promise((r) => probe.close(r));
  for (const args of [['connect'], ['tunnel', 'up']]) {
    const r = s.run(args, env);
    assert.strictEqual(r.status, 4, r.stdout + r.stderr);
    const app = r.stdout.indexOf('RBV Control'), warn = r.stdout.search(/no permission prompt/i), raw = r.stdout.indexOf('ssh -N -R');
    assert.ok(app >= 0 && app < warn && warn < raw, r.stdout);
  }
  assert.match(s.run(['connect'], env).stdout, /^NOT connected ❌ — open RBV Control on your laptop/m);
  assert.doesNotMatch(s.run(['setup'], env).stdout, /Do step 1 above/);
});

test('client info prints the build manifest as it is', (t) => {
  const s = sandbox(t);
  const json = '{"version":"9.9.9","sha256":"a","size":1}\n';
  fs.writeFileSync(path.join(s.home, 'RBVControl.json'), json);
  const r = s.run(['client', 'info'], { RBV_CLIENT_RELEASE: s.home });
  assert.strictEqual(r.stdout, json, r.stderr);
});

test('RBV_CLIENT_RELEASE comes from the config file; the environment wins', (t) => {
  const s = sandbox(t);
  const dirs = ['from config', 'from-env'].map((n) => {
    const d = path.join(s.home, n);
    fs.mkdirSync(d);
    fs.writeFileSync(path.join(d, 'RBVControl.json'), n);
    fs.writeFileSync(path.join(d, 'RBVControl.exe'), 'exe ' + n);
    return d;
  });
  fs.writeFileSync(path.join(s.home, '.config', 'rbv', 'config'), `RBV_CLIENT_RELEASE="${dirs[0]}"\n`);
  assert.strictEqual(s.run(['client', 'info']).stdout, 'from config');
  assert.strictEqual(s.run(['client', 'get']).stdout, 'exe from config');
  assert.strictEqual(s.run(['client', 'info'], { RBV_CLIENT_RELEASE: dirs[1] }).stdout, 'from-env');
  s.plugin(s.plugins, 'rbv-rel', '#!/bin/sh\nprintf %s "$RBV_CLIENT_RELEASE"\n');
  assert.strictEqual(s.run(['rel']).stdout, dirs[0]);
  assert.match(s.run(['help']).stdout, /Config \([^]*RBV_CLIENT_RELEASE/);
});

test('help describes a plugin from its comment line, read as text and never run', (t) => {
  const s = sandbox(t);
  const sh = (head) => `#!/bin/sh\n${head}\ntouch "$HOME/ran"\n`;
  s.plugin(s.plugins, 'rbv-a', sh('# rbv-plugin: phone \x1b[31msize\u202e shot'));
  s.plugin(s.bin, 'rbv-long', sh('# rbv-plugin: ' + 'é'.repeat(100)));
  s.plugin(s.plugins, 'rbv-late', sh('#\n#\n#\n#\n# rbv-plugin: sixth line'));
  s.plugin(s.plugins, 'rbv-bin', '# rbv-plugin: not shown\n\0\0');
  s.plugin(s.plugins, 'rbv-noread', sh('# rbv-plugin: hidden'));
  fs.chmodSync(path.join(s.plugins, 'rbv-noread'), 0o111);
  const out = s.run(['help']).stdout;
  const noread = process.getuid() === 0 ? '  noread  hidden' : '  noread';
  assert.strictEqual(out.slice(out.indexOf('Installed plugins:\n')),
    `Installed plugins:\n  a       phone [31msize shot\n  bin\n  late\n  long    ${'é'.repeat(80)}\n${noread}\n`);
  assert.ok(!fs.existsSync(path.join(s.home, 'ran')));
});

test('hints name the agent as configured', async (t) => {
  const s = sandbox(t);
  const probe = require('node:net').createServer();
  await new Promise((r) => probe.listen(0, '127.0.0.1', r));
  const port = String(probe.address().port);
  await new Promise((r) => probe.close(r));
  for (const args of [['connect'], ['tunnel', 'up']]) {
    assert.match(s.run(args, { RBV_PORT: port }).stdout, /before the agent gets in/);
    const named = s.run(args, { RBV_PORT: port, RBV_AGENT_NAME: 'Robo' }).stdout;
    assert.match(named, /before Robo gets in/);
    assert.doesNotMatch(named, /the agent/i);
  }
});

test('install.sh fetches Chromium with the local playwright-core when none is cached', (t) => {
  const s = sandbox(t);
  const root = path.join(s.home, 'copy'), server = path.join(root, 'server');
  fs.cpSync(path.join(SERVER, 'lib'), path.join(server, 'lib'), { recursive: true });
  fs.cpSync(path.join(SERVER, 'bin'), path.join(server, 'bin'), { recursive: true });
  fs.copyFileSync(path.join(SERVER, 'install.sh'), path.join(server, 'install.sh'));
  fs.writeFileSync(path.join(root, 'VERSION'), '0.0.0\n');
  s.plugin(s.bin, 'npm', '#!/bin/sh\nexit 0\n');
  s.plugin(s.bin, 'npx', '#!/bin/sh\necho "$*" >> "$HOME/npx.log"\n');
  spawnSync('bash', [path.join(server, 'install.sh')], {
    env: { HOME: s.home, PATH: `${s.bin}:${path.dirname(process.execPath)}:/usr/bin:/bin`, RBV_PORT: '1' },
  });
  assert.strictEqual(fs.readFileSync(path.join(s.home, 'npx.log'), 'utf8'), '--no-install playwright-core install chromium\n');
});
