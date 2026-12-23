// The plugin lines of `rbv help`. A plugin may describe itself with `# rbv-plugin: <description>` in its first five
// lines. The file is only read as text, never run; anything unreadable or binary just shows its name.
//   node plugins.js <name> <file> [<name> <file> ...]
const fs = require('node:fs');

function description(file) {
  let fd;
  try {
    fd = fs.openSync(file, 'r');
    const buf = Buffer.alloc(4096);
    const head = buf.subarray(0, fs.readSync(fd, buf, 0, buf.length, 0));
    if (head.includes(0)) return '';
    for (const line of head.toString('utf8').split('\n').slice(0, 5)) {
      const m = line.match(/^# rbv-plugin:(.*)/);
      if (m) return [...m[1].replace(/[\p{Cc}\p{Cf}\u2028\u2029]/gu, '').trim()].slice(0, 80).join('');
    }
  } catch (e) { /* the name alone */ } finally {
    if (fd !== undefined) fs.closeSync(fd);
  }
  return '';
}

const args = process.argv.slice(2);
const width = Math.max(0, ...args.filter((_, i) => i % 2 === 0).map((n) => n.length));
for (let i = 0; i < args.length; i += 2) {
  const text = description(args[i + 1]);
  console.log(text ? `  ${args[i].padEnd(width)}  ${text}` : `  ${args[i]}`);
}
