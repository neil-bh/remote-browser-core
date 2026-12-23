// Shared --flag/value parser for the CLI entry scripts (cdp.js, shoot.js).
// BOOL_FLAGS are boolean switches: they never consume the following token, so a
// bare boolean flag directly before a positional (e.g. `eval --no-mark "1+1"`)
// no longer swallows that positional. Any flag NOT in this set takes the next
// token as its value (unless that token is another --flag / missing => true).
// Exported so cdp.js's positional scanner shares exactly one source of truth.
const BOOL_FLAGS = new Set(['full', 'no-mark', 'html', 'links', 'insecure']);

function arg(name, def, argv = process.argv) {
  const i = argv.indexOf('--' + name);
  if (i === -1) return def;
  if (BOOL_FLAGS.has(name)) return true;                     // boolean: never consume the next token
  const v = argv[i + 1];
  return (v === undefined || v.startsWith('--')) ? true : v; // value, or bare flag => true
}

module.exports = { arg, BOOL_FLAGS };
