#!/usr/bin/env bash
# make-icons: draws every copy of the app icon from the three pictures in client/build/icon/.
#   appicon.svg        the browser window with an eye (40 px and larger)
#   appicon-small.svg  the eye alone, for 16 to 32 px
#   appicon-tray.svg   the small icon with the eye clear of the tray's status dot
# Run it after changing one of them and commit what it writes. Needs rsvg-convert and python3 with Pillow.
set -euo pipefail
cd "$(dirname "$0")/.."
command -v rsvg-convert >/dev/null || { echo "make-icons: rsvg-convert is not installed (librsvg2-bin)" >&2; exit 1; }
python3 -c 'import PIL' 2>/dev/null || { echo "make-icons: python3 needs Pillow" >&2; exit 1; }

src=build/icon
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
draw() { rsvg-convert -w "$2" -h "$2" "$src/$1.svg" -o "$3"; }

draw appicon 1024 build/appicon.png
draw appicon 256 internal/brand/rbv-icon-256.png
cp internal/brand/rbv-icon-256.png frontend/app-icon-256.png
draw appicon-tray 64 internal/brand/rbv-icon-64.png

# The Windows icon: each size drawn from the picture, never scaled down from a larger one.
for s in 16 20 24 32; do draw appicon-small "$s" "$tmp/$s.png"; done
for s in 40 48 64 128 256; do draw appicon "$s" "$tmp/$s.png"; done
python3 - "$tmp" build/windows/icon.ico <<'PY'
import sys
from PIL import Image
tmp, out = sys.argv[1], sys.argv[2]
sizes = [256, 128, 64, 48, 40, 32, 24, 20, 16]
images = [Image.open(f"{tmp}/{s}.png").convert("RGBA") for s in sizes]
images[0].save(out, format="ICO", sizes=[(s, s) for s in sizes], append_images=images[1:])
PY
echo "make-icons: wrote build/appicon.png, build/windows/icon.ico, internal/brand/rbv-icon-{64,256}.png, frontend/app-icon-256.png"
