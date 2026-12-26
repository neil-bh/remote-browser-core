<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/banner-dark.svg">
  <img src="docs/images/banner-light.svg" alt="Remote Browser View: a browser window with an eye in it, and the words Let your remote coding agent see the web" width="880">
</picture>

**Let an AI coding agent on a remote server see and drive web pages, including your own browser, with you in charge.**

**[Get started in five minutes](#quick-start-five-minutes-on-the-server)**

[How it works](#how-it-works) &nbsp;|&nbsp;
[The permission gate](#what-the-permission-gate-guarantees) &nbsp;|&nbsp;
[Make it yours](#make-it-yours) &nbsp;|&nbsp;
[Commands](docs/commands.md) &nbsp;|&nbsp;
[Contribute](#contributing-and-community) &nbsp;|&nbsp;
[Sponsor](https://github.com/sponsors/neil-bh)

</div>

## What it is, and why it exists

You run a coding agent on a server, over SSH. It writes a web page, a dashboard or a fix for one, and then it is
stuck: **it cannot see the result.** It has no screen, and your browser is on your laptop, where it cannot reach.
So you take screenshots by hand, describe what looks wrong, and become the agent's eyes.

Remote Browser View (RBV) closes that gap with one command, `rbv`:

| | |
|---|---|
| **See any page** | `rbv render` takes a headless screenshot on the server. The agent opens the picture and looks. |
| **Read any page** | `rbv fetch` prints a page's readable text, after its JavaScript has run. |
| **Look at your browser** | With your permission, the agent sees and drives a tab in a browser on your own laptop, over a live link. |
| **You stay in charge** | A tray app on the laptop, **RBV Control**, is the permission gate: Off, Ask first or Always allowed. |
| **Nothing hidden** | The tab is visibly marked while the agent is attached, and a journey log records what happened. |
| **Make it yours** | Plugins add your own commands, and it works with any agent that can run a shell command. |

**An honest limit.** The live link hands an automated agent a browser. Read [SECURITY.md](SECURITY.md) before you
use it. RBV is at version 0.1.0, the app is Windows only today and its builds are unsigned.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/how-it-works-dark.svg">
  <img src="docs/images/how-it-works-light.svg" alt="Three steps: your agent on a server runs rbv, which renders and reads pages there or asks to use your own browser; RBV Control on your laptop is the permission gate, Off, Ask first or Always allowed; then your own browser, in a separate profile, with the tab marked while the agent is attached" width="880">
</picture>

There are two halves, released under one version ([`VERSION`](VERSION)).

- **Server** (`server/`): the `rbv` command.
- **Client** (`client/`): **RBV Control**, a Windows tray app. It runs the browser and the SSH tunnel, and is
  the permission gate: **Off**, **Ask first** (the default) or **Always allowed**. While the agent is
  attached the tab is visibly marked, and the app keeps an activity list and a journey log.

The laptop opens the connection; the server never connects to the laptop.

[The same picture, with the ports](docs/laptop-setup.md#the-picture-with-the-ports).

## In the app

<table>
  <tr>
    <td width="33%"><img src="docs/images/app-home.webp" alt="RBV Control's Home page: ready when the agent needs it, a list of what the agent did, and status chips showing it asks first and is linked to the server" width="100%"></td>
    <td width="33%"><img src="docs/images/app-prompt.webp" alt="The permission prompt: the agent wants to take a screenshot of your browser, with the buttons Allow for 1 hour, Allow until I stop it and Not now" width="100%"></td>
    <td width="33%"><img src="docs/images/app-journey.webp" alt="The Journey page: a timed log of sites, tabs and downloads, each marked You or Agent" width="100%"></td>
  </tr>
  <tr>
    <td align="center" valign="top">Home: the link's state and what the agent did.</td>
    <td align="center" valign="top">Ask first: nothing happens until you answer.</td>
    <td align="center" valign="top">Journey: who did what in the RBV Browser.</td>
  </tr>
</table>

Sample data, rendered from the app's interface outside Windows. Click a picture to see it full size.

## Quick start: five minutes on the server

Requirements: Linux, bash, Node.js 20 or newer with npm, `curl` and `ss`. Passwordless `sudo` for `ss` is
optional; it lets `rbv tunnel status` name the process holding the port.

```bash
git clone https://github.com/neil-bh/remote-browser-core.git rbv
cd rbv
bash server/install.sh
rbv doctor
rbv render https://example.com shot.png
rbv fetch https://example.com
```

`install.sh` installs the Node dependencies into `server/node_modules`, a Chromium into
`~/.cache/ms-playwright` if there is none, and links `rbv` into `~/.local/bin` (set `RBV_BIN_DIR` to change
that). That directory must be on your `PATH`. If Chromium will not start, your system is probably missing some
of the libraries it needs.

`render` and `fetch` need no laptop and ask nobody: they never touch your browser.

That is already useful on its own: your agent can now look at any page the server can reach. The next two
sections add your own browser.

## Install the app

The app, **RBV Control**, is **Windows only** today. Download `RBVControl-<version>.exe` from the
[Releases page](https://github.com/neil-bh/remote-browser-core/releases) and run it. If no release is listed
there yet, [build it from source](docs/building.md).

Builds are **unsigned**: SmartScreen may say "Windows protected your PC" (*More info*, then *Run anyway*), and
antivirus software may prompt. Before running a download, check that it is the file that was published:

```powershell
Get-FileHash .\RBVControl-<version>.exe -Algorithm SHA256
```

The result must match the SHA-256 in the release notes (letter case does not matter). That shows the download is
intact and the one listed; it is not a signature. Third-party licences are in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md), also attached to each release.

## The live link

Follow [docs/laptop-setup.md](docs/laptop-setup.md) (also printed by `rbv setup`). Once installed, the app looks
for updates in two places and offers the newer build, which is installed when you press *Update*: this
repository's releases (`releases/latest.json`, read from `raw.githubusercontent.com` shortly after start and
every six hours) and your own server over SSH (`rbv client`, which serves `client/build/release/`, where each
build of yours is placed). See [client/README.md](client/README.md) for more about the app.

With the app running:

```bash
rbv tunnel status    # is the link up, and what may the agent do?
rbv connect          # check the link and list tabs
rbv shot             # screenshot of a tab
```

## What the permission gate guarantees

With RBV Control, every connection from the server passes through a relay inside the app.

- **Off** refuses everything. **Ask first** (the default) lets a connection through only after you have answered
  a prompt on the laptop. **Always allowed** does not ask.
- **Stop** cuts open connections and withdraws the permission at once.
- The agent gets **a separate browser profile**, never your main one.
- The tunnel is **loopback only**: `ssh -R` to 127.0.0.1, over your own SSH login.
- A refusal is exit code **6**, so an agent can tell "no" from "broken" and ask you, not retry.

And what it does not guarantee: the gate is per tunnel, not per program, so while access is granted any process
on the server that can reach the port can use the browser; the marker is a courtesy signal, not a security
control; and without the app (a plain `ssh -R`) there is no gate at all. The full list is under "Limits to know
about" in [SECURITY.md](SECURITY.md).

## Make it yours

This repository is the **core**: the whole product, with nothing in it that belongs to one person or one machine.
Your settings, your own `rbv` commands (plugins) and your brand on a build of the app can live in a small private
repository on top of it, an **overlay**, which pins a core version and installs both together. You never need to
fork the core just to customise it, and you can still send improvements back: the overlay stays yours and private.
[docs/OVERLAY.md](docs/OVERLAY.md) explains how that works, shows what the maintainer's own overlay contains, gives
the steps to start yours, and says how to contribute to the core while you keep one.

## Reference

- [Commands and exit codes](docs/commands.md): every `rbv` command. Exit **6** means access was refused: an agent
  should stop and ask you, not retry.
- [Configuration](docs/configuration.md): the config file and environment variables.
- [Plugins](docs/plugins.md): add your own `rbv` commands.
- [Overlays](docs/OVERLAY.md): keep your settings, plugins and brand in a private repository on top of this one.
- [Building the app](docs/building.md): from source, and shipping your own build.
- [Telling your agent about it](docs/agent-instructions.md): a block to paste into its instructions file.

## Status and roadmap

Version 0.1.0: young, and honest about it. The commands, exit codes, plugin rule
and configuration keys may still change before 1.0. Changes are listed in [CHANGELOG.md](CHANGELOG.md).

Possible later work, not promised, and all of it open to contributors:

- signed builds of the app;
- clients for other desktops (macOS, Linux);
- more ways to drive a tab than `goto`, `click`, `eval`, `reload` and `size`.

Not planned: stealth, getting round bot or login walls, or anything that weakens the permission gate.

## Contributing and community

Help is welcome, whatever its size: this is a small project and one more person makes a real difference. You do
not need to know both halves, or to ask before fixing something small.

Good first areas are a macOS or Linux client, more automation verbs, docs, testing on other setups and plugins:
see [where help is wanted](CONTRIBUTING.md#where-help-is-wanted).

```bash
bash server/install.sh      # once
tools/check                 # the gate: server tests, client vet and tests
```

Start with [CONTRIBUTING.md](CONTRIBUTING.md); please follow the [Code of Conduct](CODE_OF_CONDUCT.md).
Questions go to [SUPPORT.md](SUPPORT.md) and Discussions, security reports to [SECURITY.md](SECURITY.md), and
the issue forms cover bugs, ideas, setup reports and plugins.

## Support the project

RBV is free and open source. If it saves you time, you can
[sponsor the project](https://github.com/sponsors/neil-bh) with the **Sponsor** button at the top of the page.
Sponsoring is optional and changes nothing about what you can use. A star, a setup report or a kind word in
Discussions helps as well.

## Licence

MIT: see [LICENSE](LICENSE). Third-party licences are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
&copy; One Development and RBV contributors.
Remote Browser View is not affiliated with, endorsed by or sponsored by Anthropic, Google, Microsoft or any
browser vendor; those names are used only to describe what it works with, and belong to their owners.
