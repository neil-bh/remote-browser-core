# Changelog

Format: [Keep a Changelog](https://keepachangelog.com/). Versions follow `VERSION`. What the app shows as its own
"what is new" comes from `client/CHANGELOG.json`.

## [Unreleased]

## [0.1.1] - 2026-12-27

### The repository
- Banner, how-it-works and social artwork in `docs/images/`.
- Community files: Code of Conduct, SUPPORT, this changelog, issue forms, a pull request template, CODEOWNERS,
  a Sponsor button and Dependabot for GitHub Actions, npm and Go modules.
- README: screenshots of the app; the command, configuration, plugin, build and agent-instruction reference moved
  into `docs/`.
- README: shorter front page with one screenshot of real `rbv` output. The rest moved to `docs/how-it-works.md`,
  `docs/install.md` and `docs/roadmap.md`. App screenshots are now dark-theme PNGs in `docs/images/screenshots/`.
- CI runs the gate on Node 22 and 24.
- Docs: the Home, Journey and Connection pictures are now captures of the real app on Windows, with names changed.
- `docs/OVERLAY.md`: how to keep your settings, plugins and brand in a private overlay on this core, and how to
  contribute to the core while you keep one. The README has a "Make it yours" section that links it.

### The app (RBV Control)
- Tabs: closing a tab no longer leaves "The console stream stopped: websocket upgrade refused" in the status bar.
  The app moves to a tab that is open; the message is kept for a stream that stops while its tab is still there.
- The app icon is now the orange browser window with an eye, the same mark as the README banner. Sizes from 16
  to 32 px and the tray icon use a simpler picture (the eye alone). The sources are in `client/build/icon/`;
  `client/scripts/make-icons.sh` draws every copy.

## [0.1.0] - 2026-12-23

First public version. The commands, exit codes, plugin rule and configuration keys may still change before 1.0.

### The server (`rbv`)
- `rbv render`: a headless screenshot of any URL on the server, with size, scale, full-page and wait options,
  `--local-storage` to seed a page's local storage and `--insecure` for self-signed hosts.
- `rbv fetch`: the readable text of a page (or its links, or the rendered HTML) through a headless Chromium. A
  bot wall or login wall is reported with exit code 5 and never worked around.
- The live link to a browser on the laptop: `connect`, `pages`, `shot`, `goto`, `click`, `eval`, `reload`,
  `size`, and `save`, which fetches a file through the tab's session and checks its size and SHA-256.
- A visible marker on every tab the agent works on (`rbv clear` removes it), and `rbv journey` to read what
  happened in the browser.
- `rbv tunnel status|watch|up|down` for the SSH half, an optional warm daemon (`rbv daemon`), `rbv doctor`,
  `rbv setup` and `rbv client info|get`.
- Exit codes 4 (cannot reach the browser), 5 (wall) and 6 (RBV Control refused).
- Plugins: an unknown `rbv foo` runs `rbv-foo` from the plugin directory, then `PATH`.
- Configuration in `~/.config/rbv/config`, read and never executed, with the environment winning.

### The app (RBV Control, Windows)
- A tray app that runs the RBV Browser (Edge or Chrome with its own profile) and the SSH reverse tunnel to your
  server.
- The permission gate: Off, Ask first (the default) or Always allowed, and a Stop that cuts open connections.
- An activity list, a journey of tabs, sites, sign-ins and downloads, a live view, each tab's console and a log.
- Docks beside the browser as a slim panel, or hides the browser and shows it live.
- Updates from this repository's releases or from your own server over SSH, checked by size and SHA-256.
  Builds are unsigned.
- Build-time settings in `client/build/brand.json` for people who ship their own build.

### The repository
- The gate `tools/check`, run by CI on pull requests and `main`; `tools/notices` for
  `THIRD_PARTY_NOTICES.md`; `tools/release` for the maintainer.
