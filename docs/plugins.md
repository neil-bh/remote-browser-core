# Plugins

`rbv foo` runs an executable called `rbv-foo` when `foo` is not a built-in command. It is looked for in the
plugin directory, then on `PATH`. Names are lower-case letters, digits and hyphens, starting with a letter.
A plugin cannot replace a built-in command. It receives the remaining arguments, and these variables:
`RBV_HOME` (the `server/` directory), `RBV_PORT`, `RBV_SERVER_HINT`, `RBV_USER_NAME`, `RBV_AGENT_NAME`.
Its exit code is passed back. Installed plugins are listed by `rbv help`.

A plugin can describe itself there with a comment line among its first five lines:
`# rbv-plugin: <description>`. `rbv help` only reads it as text, never runs the file, shows at most 80 characters
without control characters, and shows just the name for a binary or unreadable file.

Example, saved as `~/.config/rbv/plugins/rbv-mobile` and made executable:

```bash
#!/usr/bin/env bash
# rbv-plugin: screenshot a page at phone size (rbv mobile <url> [out.png])
set -euo pipefail
url="${1:?usage: rbv mobile <url> [out.png]}"
out="${2:-mobile.png}"
exec "$RBV_HOME/bin/rbv" render "$url" "$out" --w 390 --h 844 --dsf 3
```

A plugin runs with your full rights: install only ones you have read.

[Back to the README](../README.md)
