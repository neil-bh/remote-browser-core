#!/usr/bin/env bash
# Tests the platform-neutral packages, then builds the Windows GUI executable with its icon and version resource.
# Needs go, node and wails3 (on PATH, or WAILS3=/path/to/wails3). Writes build/RBVControl.exe and build/release/.
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION="${VERSION:-$(cat ../VERSION 2>/dev/null || echo 0.0.0)}"
WAILS3="${WAILS3:-wails3}"
OUT="build/RBVControl.exe"

# No release without a "What's new" entry: CHANGELOG.json must be valid, newest first, and start with this version.
node -e '
const c = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8")), v = process.argv[2];
const e = c.entries || [];
const bad = (m) => { console.error("CHANGELOG.json: " + m); process.exit(1); };
if (c.app !== "rbv") bad("app must be \"rbv\"");
for (const x of e) if (!/^\d+\.\d+\.\d+$/.test(x.version) || !/^\d{4}-\d{2}-\d{2}$/.test(x.date) || !x.title || !Array.isArray(x.notes) || !x.notes.length) bad("entry " + JSON.stringify(x.version) + " needs version, date, title and notes");
if (!e.length || e[0].version !== v) bad("the newest entry must be " + v + " (add what changed, in plain English, before releasing)");
' CHANGELOG.json "$VERSION"

CGO_ENABLED=0 go test -count=1 -tags purego . ./internal/...
mkdir -p build

# Icon and version resource. The icon is generated once from build/appicon.png. The publisher and the manifest's
# identity come from build/brand.json.
if [[ ! -f build/windows/icon.ico ]]; then
  "$WAILS3" generate icons -input build/appicon.png -windowsfilename build/windows/icon.ico
fi
node -e '
const fs = require("fs"), pub = JSON.parse(fs.readFileSync("build/brand.json", "utf8")).publisher || "";
const text = fs.readFileSync("build/windows/info.json", "utf8");
fs.writeFileSync("build/windows/info.generated.json", text.split("PUBLISHER_PLACEHOLDER").join(JSON.stringify(pub).slice(1, -1)).split("VERSION_PLACEHOLDER").join(process.argv[1]));
' "$VERSION"
node scripts/manifest.js build/brand.json build/windows/wails.exe.manifest build/windows/wails.exe.generated.manifest
"$WAILS3" generate syso -arch amd64 -icon build/windows/icon.ico \
  -manifest build/windows/wails.exe.generated.manifest -info build/windows/info.generated.json \
  -out rsrc_windows_amd64.syso

GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -H=windowsgui -X main.version=${VERSION}" -o "$OUT" .
rm -f rsrc_windows_amd64.syso build/windows/info.generated.json build/windows/wails.exe.generated.manifest
sha256sum "$OUT"

# The release the app's updater fetches over SSH (`rbv client info|get`): the exe first, then its description, each
# swapped in whole so a reader never sees half a file.
REL=build/release
mkdir -p "$REL"
cp "$OUT" "$REL/.RBVControl.exe.tmp" && mv -f "$REL/.RBVControl.exe.tmp" "$REL/RBVControl.exe"
SUM=$(sha256sum "$REL/RBVControl.exe" | cut -d' ' -f1)
SIZE=$(stat -c %s "$REL/RBVControl.exe")
printf '{"version":"%s","sha256":"%s","size":%s,"builtAt":"%s"}\n' "$VERSION" "$SUM" "$SIZE" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" > "$REL/.RBVControl.json.tmp"
mv -f "$REL/.RBVControl.json.tmp" "$REL/RBVControl.json"
cp CHANGELOG.json "$REL/.changelog.json.tmp" && mv -f "$REL/.changelog.json.tmp" "$REL/changelog.json"
echo "release: $REL ($VERSION)"
