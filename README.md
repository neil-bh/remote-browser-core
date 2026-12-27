<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/banner-dark.svg">
  <img src="docs/images/banner-light.svg" alt="Remote Browser View: a browser window with an eye in it, and the words Let your remote coding agent see the web" width="880">
</picture>

**Let an AI coding agent on a remote server see and drive web pages, including your own browser, with you in charge.**

**[Get started in five minutes](#quick-start)**

[How it works](docs/how-it-works.md) &nbsp;|&nbsp;
[Install](docs/install.md) &nbsp;|&nbsp;
[Make it yours](#make-it-yours) &nbsp;|&nbsp;
[Docs](#documentation) &nbsp;|&nbsp;
[Contribute](#contributing) &nbsp;|&nbsp;
[Sponsor](https://buymeacoffee.com/one.development)

</div>

Remote Browser View (RBV) is one command, `rbv`, for a coding agent that runs on a server over SSH and cannot
see the web pages it works on. It is for anyone who is tired of taking screenshots by hand to show the agent
what went wrong.

<img src="docs/images/screenshots/app-home.png" alt="RBV Control on Windows, docked as a narrow panel beside the RBV Browser: the Home page says it is ready when the agent needs it and lists recent activity" width="100%">

The real app on Windows, docked beside its browser (the maintainer's own build, so the agent is named). More views are in
[How it works](docs/how-it-works.md#in-the-app), and the `rbv` command's real output is in [Install](docs/install.md).

## What it does

- **See any page.** `rbv render` takes a headless screenshot on the server. The agent opens the picture and looks.
- **Read any page.** `rbv fetch` prints a page's readable text, after its JavaScript has run.
- **Look at your browser.** With your permission, the agent sees and drives a tab in a browser on your own laptop.
- **You stay in charge.** A tray app on the laptop, **RBV Control**, is the permission gate: Off, Ask first or
  Always allowed.
- **Nothing hidden.** The tab is visibly marked while the agent is attached, and a journey log records what
  happened.
- **Any agent.** It works with any agent that can run a shell command, and plugins add your own commands.

## Quick start

On the server (Linux, with Node.js 20 or newer):

```bash
git clone https://github.com/neil-bh/remote-browser-core.git rbv
cd rbv
bash server/install.sh
rbv doctor
rbv render https://example.com shot.png
rbv fetch https://example.com
```

`render` and `fetch` need no laptop and ask nobody: they never touch your browser. Your agent can now look at
any page the server can reach.

To add your own browser, install the app, **RBV Control** (Windows only today, unsigned builds):
[docs/install.md](docs/install.md) has the full steps. The live link hands an automated agent a browser, so read
[SECURITY.md](SECURITY.md) before you use it.

## Make it yours

This repository is the **core**: the whole product, with nothing in it that belongs to one person or one machine.
Your settings, your own `rbv` commands (plugins) and your brand on a build of the app can live in a small private
repository on top of it, an **overlay**, which pins a core version and installs both together. You never need to
fork the core just to customise it, and you can still send improvements back: the overlay stays yours and private.
[docs/OVERLAY.md](docs/OVERLAY.md) explains how that works, shows what the maintainer's own overlay contains, gives
the steps to start yours, and says how to contribute to the core while you keep one.

## Documentation

| Page | What it answers |
|---|---|
| [How it works](docs/how-it-works.md) | Why it exists, the two halves, what the app looks like, and what the permission gate does and does not guarantee. |
| [Install](docs/install.md) | Requirements, what the installer does, getting the app and checking the download, updates. |
| [Laptop setup](docs/laptop-setup.md) | Linking your own browser, with the app or without it, and troubleshooting the link. |
| [Commands](docs/commands.md) | Every `rbv` command, and the exit codes. |
| [Configuration](docs/configuration.md) | The config file and the environment variables. |
| [Plugins](docs/plugins.md) | Adding your own `rbv` commands. |
| [Overlays](docs/OVERLAY.md) | Keeping your settings, plugins and brand in a private repository on top of this one. |
| [Building the app](docs/building.md) | Building from source, and shipping your own build. |
| [Telling your agent about it](docs/agent-instructions.md) | A block to paste into your agent's instructions file. |
| [Status and roadmap](docs/roadmap.md) | What may still change, what may come later, and what is not planned. |

## Contributing

Help is welcome, whatever its size: this is a small project and one more person makes a real difference. You do
not need to know both halves, or to ask before fixing something small. Good first areas are listed under
[where help is wanted](CONTRIBUTING.md#where-help-is-wanted).

```bash
bash server/install.sh      # once
tools/check                 # the gate: server tests, client vet and tests
```

Start with [CONTRIBUTING.md](CONTRIBUTING.md); please follow the [Code of Conduct](CODE_OF_CONDUCT.md).
Questions go to [SUPPORT.md](SUPPORT.md) and Discussions, security reports to [SECURITY.md](SECURITY.md).

## Support the project

RBV is free and open source. If it saves you time, you can
[buy me a coffee](https://buymeacoffee.com/one.development), which is the preferred way,
or [sponsor on GitHub](https://github.com/sponsors/neil-bh).
Sponsoring is optional and changes nothing about what you can use. A star, a setup report or a kind word in
Discussions helps as well.

## Licence

MIT: see [LICENSE](LICENSE). Third-party licences are in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
&copy; One Development and RBV contributors.
Remote Browser View is not affiliated with, endorsed by or sponsored by Anthropic, Google, Microsoft or any
browser vendor; those names are used only to describe what it works with, and belong to their owners.
