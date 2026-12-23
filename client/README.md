# RBV Control: the client (laptop) half

A Windows tray app that lets an AI coding agent, running on your server, use a browser on your laptop, with you in
charge. Go + Wails 3, built as one `RBVControl.exe`. The server half (the `rbv` command) is `../server/`.

## What it does
- Runs the **RBV Browser**: Edge or Chrome with its own profile and a debug port. Never your main profile.
- Holds an **SSH reverse tunnel** from your server to that browser (your own key; no password prompts), reconnects
  by itself, and can release a stale forward left behind by a sleeping laptop.
- Is the **permission gate**. Every connection from the server passes through a relay in the app:
  - **Off**: nothing gets in.
  - **Ask first** (default): a prompt says what the agent wants to do; allow for a while, until you stop it, or not.
  - **Always**: no prompts.
  - **Stop the agent now** cuts open connections and withdraws the grant at once.
- Shows what happened: an activity list, a journey of tabs, sites, sign-ins and downloads (a sign-in is spotted
  by checking a sent form for a password field, in memory on the laptop; the password is never stored, logged or
  sent), a live view, each tab's console, a log.
- Docks beside the browser as a slim panel, or hides the browser and shows it live.

## Set it up
1. Start the app. It installs itself to `%LOCALAPPDATA%\Programs\RBV Control` (`-portable` skips that) and adds
   itself to the Start menu and *Settings › Apps*, per user, no admin.
2. In *Settings*, enter your server's address (`user@your-server`, or a Host name from `~/.ssh/config`).
3. Add your laptop's public key to `~/.ssh/authorized_keys` on the server, then *Test login*.
4. *Connect*.

Command line: `-tray`, `-connect`, `-disconnect`, `-open <url>`, `-shot out.png`, `-uninstall [-quiet] [-purge]`.

## Updates
The app asks your server which build it keeps (`rbv client info`), and *Update* fetches it over SSH
(`rbv client get`), checks size and SHA-256, swaps it in and restarts. A build can also name a release manifest
(below; by default this repository's `releases/latest.json`), which is then asked too. The newer of the two is
offered. While no manifest is published there (HTTP 404) the app uses the server alone, without complaint.

## Building
Needs Go, Node and `wails3` (on `PATH`, or `WAILS3=/path/to/wails3`):

    scripts/build-windows.sh      # writes build/RBVControl.exe and build/release/ (what `rbv client` serves)

The newest entry in `CHANGELOG.json` must match `../VERSION`. The script writes the Windows manifest's identity
from `instanceID` (`scripts/manifest.js`), so a build of your own only needs its `brand.json`.

## Build settings: `build/brand.json`
Embedded at build time. Replace it (and the `emblem-*.png` pictures) to make your own build.

| key | meaning | core |
|---|---|---|
| `publisher` | Add/Remove Programs, exe details, About, status bar | `RBV Control contributors` |
| `agentName` | how user-facing text names the agent; the journey still stores `agent` / `you` | none ("the agent") |
| `startMenuFolder` | Start menu folder for the shortcut | none |
| `appID` | Add/Remove Programs key | `RBVControl` |
| `instanceID` | single-instance lock name and Windows manifest identity | `io.github.neil-bh.rbv-control` |
| `updateManifestURL`, `updateAssetPrefix` | a `latest.json` (`app`, `version`, `url`, `sha256`, `size`), and what every download URL must start with; both needed, both empty switches it off | this repository's releases |
| `defaultServerAddress` | pre-filled server address | none |
| `reportURL`, `reportHeaders` | https address told `{app, version, path, installed}` after start and every 6 hours | none (nothing is sent) |

## Tests
    GOOS=windows go vet ./...
    go test -race ./internal/...
    CGO_ENABLED=0 go test -tags purego .
    RBV_E2E_CHROME=/path/to/chromium CGO_ENABLED=0 go test -tags 'purego e2e' .   # real rbv + Chromium

The update and end-to-end tests run the real `rbv` from `../server`, or from `RBV_SERVER_DIR`; without one they
are skipped.

The window code only runs on Windows; docking, hiding the browser and self-install need checking there by hand.
