# Contributing

## Before a pull request

```bash
bash server/install.sh      # once
tools/check                 # server tests, client vet and tests
tools/check --full          # adds the end-to-end run with a real Chromium
```

`tools/check` needs Node.js, Go on `PATH` (or `GO_BIN` set to the directory holding it) and a C compiler for
Go's race detector.

Some client tests run the real `rbv` of the server half. They look in `RBV_SERVER_DIR` (the `server/` directory;
default `../server`, a relative value counts from `client/`) and are skipped, with a message, if it is not there.
`tools/check` passes it, so you only set it when `client/` has been copied away from `server/`.

## Third-party notices

`THIRD_PARTY_NOTICES.md` is generated: after changing a dependency run `tools/notices` and commit the result.
`tools/check` fails while it is stale. A new Go module, a new Wails version or an npm licence outside the usual
permissive ones stops the script until somebody has read the licence and recorded it there. No GPL, AGPL or
unlicensed code.

## Cutting a release

For the maintainer. Builds are **unsigned**.

1. Through a pull request: bump `VERSION`, add the matching newest entry to `client/CHANGELOG.json` (and bump
   the version in `server/package.json` and its lock file), and merge.
2. On an up-to-date, clean `main`: `tools/release`. It runs `tools/check --full`, builds the exe (`WAILS3` and
   `GO_BIN` name the tools if they are not on `PATH`), writes `releases/latest.json` and collects the release
   assets (exe, notices, licence) with release notes. `tools/release --dry-run` runs the checks and prints the
   commands without building or writing.
3. Run the commands it prints, in order: tag, GitHub release with the assets, then the pull request for
   `releases/latest.json`. The manifest goes last, because installed apps offer the update as soon as it is on
   `main`, and the download must exist by then.

To withdraw a release, put the previous manifest back. Apps do not downgrade, so publish the fix as a higher
version.

## The contract

Users, agents and plugins rely on these. Do not break them without discussing it first:

- the command names and their arguments;
- exit codes: 4 cannot reach the browser, 5 wall, 6 refused;
- the plugin rule: an unknown `rbv foo` runs `rbv-foo` from the plugin directory, then `PATH`, with
  `RBV_HOME` and `RBV_PORT` set, and the `# rbv-plugin: <description>` line that `rbv help` shows;
- the configuration keys in `~/.config/rbv/config`, with the environment winning.

## Guidelines

- Keep anything personal or specific to one host or organisation out of the code. It belongs in a plugin, the
  configuration file or `client/build/brand.json`.
- A change in behaviour needs a test.
- No stealth or evasion, and nothing that bypasses the permission gate (see [SECURITY.md](SECURITY.md)).
- Never commit keys, tokens or other secrets.
