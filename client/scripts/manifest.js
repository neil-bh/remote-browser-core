// Writes the Windows manifest for a build: the committed one (build/windows/wails.exe.manifest, which carries the
// default identity) with its own assembly name replaced by brand.json's instanceID.
//   node scripts/manifest.js <brand.json> <manifest> <out>
const fs = require('fs');
const [brand, manifest, out] = process.argv.slice(2);
const id = JSON.parse(fs.readFileSync(brand, 'utf8')).instanceID || '';
let text = fs.readFileSync(manifest, 'utf8');
if (id) {
  const bad = (m) => { console.error('manifest: ' + m); process.exit(1); };
  if (!/^[A-Za-z0-9._-]+$/.test(id)) bad('instanceID may hold only letters, digits, dots, hyphens and underscores');
  const own = /(<assemblyIdentity\b[^>]*?\sname=")[^"]*(")/; // the first one is the app's own; dependencies follow
  if (!own.test(text)) bad('no assemblyIdentity in ' + manifest);
  text = text.replace(own, (_, a, b) => a + id + b);
}
fs.writeFileSync(out, text);
