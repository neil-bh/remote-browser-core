#!/usr/bin/env bash
# The server half of Remote Browser View, in one step:
#   bash server/install.sh           install: node deps, a Chromium for headless renders, `rbv` on PATH, then check
#   bash server/install.sh --check   check only (this is what `rbv doctor` runs)
# Safe to re-run. Installs nothing system-wide: deps live in server/node_modules, the Chromium in
# ~/.cache/ms-playwright, and `rbv` is a symlink in ~/.local/bin.
set -uo pipefail
HERE="$(cd "$(dirname "$(readlink -f "$0")")" && pwd)"
ROOT="$(cd "$HERE/.." && pwd)"
BIN="${RBV_BIN_DIR:-$HOME/.local/bin}"
check_only=0; [[ "${1:-}" == "--check" ]] && check_only=1

ok()   { printf '  \033[32m✓\033[0m %s\n' "$*"; }
bad()  { printf '  \033[31m✗\033[0m %s\n' "$*"; fails=$((fails+1)); }
note() { printf '  · %s\n' "$*"; }
fails=0

if (( ! check_only )); then
  echo "Installing rbv $(cat "$ROOT/VERSION")…"
  command -v node >/dev/null || { echo "node is required (18 or newer)"; exit 1; }
  (cd "$HERE" && npm ci --no-audit --no-fund --loglevel=error) || exit 1
  node -e "process.exit(require('$HERE/lib/_chromium').findChromium() ? 0 : 1)" >/dev/null 2>&1 || (cd "$HERE" && npx --no-install playwright-core install chromium) || exit 1
  mkdir -p "$BIN" && ln -sfn "$HERE/bin/rbv" "$BIN/rbv"
  echo
fi

echo "rbv $(cat "$ROOT/VERSION" 2>/dev/null) — server check"
v=$(node -p 'process.versions.node.split(".")[0]' 2>/dev/null || echo 0)
(( v >= 18 )) && ok "node $(node -v)" || bad "node 18+ needed (found: ${v})"
[[ -d "$HERE/node_modules/playwright-core" ]] && ok "playwright-core installed" || bad "node deps missing: bash server/install.sh"
c=$(node -e "console.log(require('$HERE/lib/_chromium').findChromium())" 2>/dev/null) && [[ -x "$c" ]] \
  && ok "Chromium for headless renders: $c" || bad "no Chromium: (cd server && npx playwright-core install chromium)"
t=$(readlink -f "$(command -v rbv 2>/dev/null)" 2>/dev/null)
[[ "$t" == "$HERE/bin/rbv" ]] && ok "rbv on PATH → $t" || bad "rbv on PATH points to '${t:-nothing}', not $HERE/bin/rbv (re-run install.sh)"
sudo -n ss -ltnp >/dev/null 2>&1 && ok "passwordless sudo for ss (tunnel owner lookup)" \
  || note "no passwordless sudo for ss: rbv tunnel status still works, but cannot name the owner or release a stale forward"
st=$(RBV_PORT="${RBV_PORT:-9222}" node "$HERE/lib/tunnel.js" status --json 2>/dev/null)
note "live link now: $(node -e 'const j=JSON.parse(process.argv[1]); console.log(j.state + (j.control ? " via RBV Control " + j.control.version + " (access: " + j.control.access + ")" : ""))' "$st" 2>/dev/null || echo unknown)"
(( fails )) && { echo "$fails problem(s)."; exit 1; } || echo "All good."
