# Install

## The server: five minutes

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

<img src="images/screenshots/rbv-render-fetch.png" alt="A terminal on a server: rbv render saves a screenshot of example.com to shot.png, and rbv fetch prints the page's text; beside it, the screenshot that was written" width="100%">

Real output: `rbv` on a server, and the picture it wrote.

## Install the app

The app, **RBV Control**, is **Windows only** today. Download `RBVControl-<version>.exe` from the
[Releases page](https://github.com/neil-bh/remote-browser-core/releases) and run it. If no release is listed
there yet, [build it from source](building.md).

Builds are **unsigned**: SmartScreen may say "Windows protected your PC" (*More info*, then *Run anyway*), and
antivirus software may prompt. Before running a download, check that it is the file that was published:

```powershell
Get-FileHash .\RBVControl-<version>.exe -Algorithm SHA256
```

The result must match the SHA-256 in the release notes (letter case does not matter). That shows the download is
intact and the one listed; it is not a signature. Third-party licences are in
[THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md), also attached to each release.

## The live link

Follow [laptop-setup.md](laptop-setup.md) (also printed by `rbv setup`). Once installed, the app looks
for updates in two places and offers the newer build, which is installed when you press *Update*: this
repository's releases (`releases/latest.json`, read from `raw.githubusercontent.com` shortly after start and
every six hours) and your own server over SSH (`rbv client`, which serves `client/build/release/`, where each
build of yours is placed). See [client/README.md](../client/README.md) for more about the app.

With the app running:

```bash
rbv tunnel status    # is the link up, and what may the agent do?
rbv connect          # check the link and list tabs
rbv shot             # screenshot of a tab
```

[Back to the README](../README.md)
