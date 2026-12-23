// Locate the Playwright-managed Chromium that's cached on this box (version-agnostic).
const fs = require('fs'), path = require('path'), os = require('os');
function findChromium() {
  const base = path.join(os.homedir(), '.cache/ms-playwright');
  let dirs = [];
  try { dirs = fs.readdirSync(base).filter(d => d.startsWith('chromium-') && !d.includes('headless')); } catch (e) {}
  for (const d of dirs.sort().reverse()) {
    for (const sub of ['chrome-linux64/chrome', 'chrome-linux/chrome']) {
      const p = path.join(base, d, sub);
      if (fs.existsSync(p)) return p;
    }
  }
  return null; // headless render won't work; CDP attach does not need a local browser
}
module.exports = { findChromium };
