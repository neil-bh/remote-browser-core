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
