# Commands

| Command | What it does |
|---|---|
| `rbv render <url> [out] [--w --h --dsf --full --wait ms] [--local-storage file.json] [--insecure]` | Headless screenshot on the server (`--insecure`: ignore certificate errors) |
| `rbv fetch <url> [--out f] [--html] [--links] [--wait ms] [--max n]` | Readable text of a page, headless |
| `rbv connect` | Check the live link and list tabs |
| `rbv pages` | List the tabs in the laptop's browser |
| `rbv shot [--out p] [--match s \| --index N] [--full]` | Screenshot of a tab |
| `rbv goto <url>` / `click "<css>"` / `eval "<js>"` / `reload` / `size <w> <h>` | Drive a tab |
| `rbv save <url> [file]` | Fetch a file through the tab's session to the server, verified by size and SHA-256 |
| `rbv journey [n] [--json]` | What happened in the laptop's browser |
| `rbv clear` | Remove the marker from all tabs (also `unmark`) |
| `rbv status` | Is the live endpoint reachable? |
| `rbv tunnel status \| watch \| up \| down` | The SSH half: state, instructions, release a stale forward |
| `rbv daemon status \| start \| stop` | Optional warm connection; `rbv` works without it |
| `rbv client info \| get` | The app build held on this server |
| `rbv setup` / `version` / `doctor` / `help` | Laptop steps, version, install check, help |

Live commands other than `pages` accept `--match` or `--index` to choose a tab; without either, the last tab
listed is used.

## Exit codes

| Code | Meaning |
|---|---|
| 4 | Cannot reach the browser (`rbv tunnel status`: no tunnel) |
| 5 | `rbv fetch`: the page is a bot wall or login wall (`rbv tunnel status`: tunnel up, no browser answering) |
| 6 | RBV Control refused: access is off, you said "Not now", or nobody answered |

An agent that gets 6 should stop and ask you, not retry.

[Back to the README](../README.md)
