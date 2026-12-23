# Security

## What you are handing over

The live link gives an automated agent control of a web browser. If that browser is signed in anywhere, the
agent can act there as you: read pages, click, run JavaScript and download files. An agent can also be misled
by text on a page it reads (prompt injection). Treat access accordingly: sign in to as little as you can in the
RBV Browser, and allow access only while you need it.

## What protects you

- **A separate browser profile.** RBV Control starts Edge or Chrome with its own profile, not your main one.
- **The permission gate.** With the app, the tunnel ends in a relay inside RBV Control, which lets a
  connection through only if access is **Always allowed** or you have answered a prompt under **Ask first**
  (the default). **Off** refuses everything. Without access, a client can learn only the browser's name from
  `/json/version`, and from the app itself its name and version, the access mode, the access state and whether a
  prompt is waiting. **Stop** cuts open connections and withdraws the permission.
- **A visible marker.** `rbv` marks the tabs it works on with a red border, a label and a title prefix.
- **Loopback only.** The tunnel is `ssh -R` to 127.0.0.1, over your own SSH login.
- **The journey log.** The app records tabs, sites, sign-ins and downloads on the laptop, marked as yours or
  the agent's.

## Updates of the app

The app reads this repository's `releases/latest.json` (a request to GitHub shortly after start and every six
hours) and, when you press *Update*, downloads the build it names, only from this repository's releases, and
checks size and SHA-256. Builds are unsigned: the check is only as trustworthy as the repository. To switch it
off, build with `updateManifestURL` and `updateAssetPrefix` empty.

## Limits to know about

- Without RBV Control (a plain `ssh -R` to a debug browser) there is **no gate, no prompt and no log**.
- The marker is applied by `rbv`. Another program speaking to the debugging port would not show it, and a page
  navigation can clear it. It is a courtesy signal, not a security control.
- The gate is per tunnel, not per program. While access is granted, **any process on the server** that can
  reach the port can use the browser. Do not use the live link from a server shared with people you do not
  trust.
- On the laptop, the browser's own debugging port is open to local programs, which bypass the gate.
- The browser is started with `--remote-allow-origins=*`, which the server side needs.
- "You or the agent" in the journey is a judgement from timing, not proof.
- The headless browser used by `render` and `fetch` runs without the Chromium sandbox. Be careful what you
  point them at.
- `render` checks TLS certificates. `--insecure` turns that off (for self-signed hosts) and is refused together
  with `--local-storage`, which puts values such as sign-in tokens into the page.

**Never expose the debugging port beyond localhost.** Do not bind it to `0.0.0.0`, forward it to a network
interface, or set `GatewayPorts` on the server. Anyone who reaches it controls the browser.

## Walls and evasion

`rbv fetch` reports a bot wall or login wall (exit 5) and never tries to get round it. Changes that add
stealth or evasion (user-agent spoofing, hiding automation and the like), or that bypass or weaken the
permission gate, will not be accepted.

## Plugins

A plugin is an ordinary program run with your full rights. `rbv` looks for them in the plugin directory and on
`PATH`. Install only plugins you have read and trust. `rbv help` reads a plugin's description line as text
and does not run it.

## Reporting a vulnerability

Please report privately, through a
[GitHub security advisory](https://github.com/neil-bh/remote-browser-view/security/advisories/new) on this
repository (Security tab, "Report a vulnerability"). Do not open a public issue for it. Say which half is
affected (the `rbv` command or the RBV Control app), the version (`rbv version`) and how to reproduce it.

Only the newest release is supported with fixes while the project is below 1.0. This is a small project looked
after in spare time: expect a first answer within about a week. Anything that lets a connection past the
permission gate without the user's answer, or that reaches the debugging port from outside localhost, is treated
as the most serious kind.

For everything that is not a vulnerability, see [SUPPORT.md](SUPPORT.md).
