# Customising Remote Browser View with an overlay

Remote Browser View (RBV) is published as a **core**: this repository. It is the whole product, and it holds nothing
that belongs to one person or one machine. Everything that is yours (your settings, your own `rbv` commands, your
name on a build of the app) can live in a second, private repository that sits on top of the core: an **overlay**.
You never have to fork the core or edit its files to make it yours.

You do not need one to use RBV: `bash server/install.sh`, a few lines in `~/.config/rbv/config` and a plugin or two
are enough. An overlay pays off when you want that setup in version control, repeatable on a new server, and tested
against a core version you chose.

## How the core works

There are two halves. The **server** half is the `rbv` command: it renders and reads pages on the server, and
reaches a browser on your laptop through a tunnel. The **client** half is RBV Control, the tray app on the laptop
that runs that browser and is the permission gate. The [How it works](how-it-works.md) page has the full picture.
What matters here is where the core reads something from outside itself:

| The core reads | From | When absent |
|---|---|---|
| settings | `~/.config/rbv/config`, `KEY=VALUE` lines, read on every run and never executed; a variable already in the environment wins ([configuration](configuration.md)) | neutral defaults: "the user", "Agent", `user@your-server` |
| plugins (your own `rbv` commands) | executables named `rbv-<name>` in `~/.config/rbv/plugins` (or `RBV_PLUGIN_DIR`), then on `PATH` ([plugins](plugins.md)) | only the built-in commands |
| where `rbv` is put | `RBV_BIN_DIR` when `server/install.sh` runs | `~/.local/bin` |
| the app build your server hands to the app | the folder named by the config key `RBV_CLIENT_RELEASE` | `client/build/release` inside the core |
| the app's brand (publisher, the agent's name, update address, app identity) | `client/build/brand.json` and the emblem pictures in the app's source folders, read when the app is **built** ([building](building.md)) | the neutral RBV Control brand |

These are the core's **extension points**. The first two are part of
[the contract](../CONTRIBUTING.md#the-contract), and the [CHANGELOG](../CHANGELOG.md) says when one changes.

## What an overlay is

A small private git repository of your own, holding only your differences from the core:

- **a pin**: the exact core commit your overlay is tested against;
- **your values** for the core's settings;
- **your additions**: plugins that only make sense on your systems, such as a screenshot command that knows how
  to sign in to a dashboard of yours;
- **your brand**, if you build the app under your own name;
- **one install script** that puts the pinned core and your differences together.

An overlay holds no copy of the core's code. If you need the core itself to behave differently, that is a change to
the core: open an issue or a pull request ([CONTRIBUTING.md](../CONTRIBUTING.md)), and everyone gets it.

If you work with a coding agent, the overlay is also the place to run it: a session opened in your overlay
repository can write your plugins, change your settings and move the pin, and the core stays as published. Its
instructions and notes about your machines stay in the private repository too.

## How an overlay is applied over the core

An overlay's install script does three things, in this order:

1. **Pin and export.** The overlay names a core commit. The script unpacks exactly that commit (`git archive`) into
   a folder of its own, one per commit, and installs from there. Uncommitted edits, or a core checkout that somebody
   updated, never reach the running copy.
2. **Add on.**
   - *Plugins.* Each `rbv-<name>` in the overlay is linked into `~/.config/rbv/plugins`. A plugin adds a command;
     it **cannot replace a built-in one**, because `rbv` looks at its own commands first. It can call them:
     `$RBV_HOME/bin/rbv` is the core that started it.
   - *Settings.* The overlay's `config` becomes `~/.config/rbv/config`. The file is replaced whole, so a key you
     leave out goes back to the core's default. Only the four keys in [configuration](configuration.md) are read
     from it; the other variables come from the environment.
   - *The core itself.* The script then runs the pinned copy's own `server/install.sh`, which installs the Node
     dependencies there and points `rbv` on your `PATH` at that copy. Moving the pin and installing again is how
     you switch versions; the previous copy stays on disk, so going back is quick.
3. **Overwrite, only where the core says you may, and only in a copy.** The app's brand is fixed when the app is
   built, and the core has no setting that names a brand file somewhere else. So an overlay that ships its own
   build copies the pinned core's `client/` to a temporary folder, puts its own `brand.json`, emblem pictures and
   `CHANGELOG.json` over the neutral ones, and runs the core's own `client/scripts/build-windows.sh` there, with
   `VERSION` set to the overlay's own version. The result goes to a folder outside the core, which the config key
   `RBV_CLIENT_RELEASE` names, so that it survives a new pin.

**What an overlay must not overwrite:** anything under `server/`, the Go code of the app, or files in the unpacked
core. The next pin replaces them, and your change would never have been tested by the core's gate. An overlay must
never weaken the permission gate either: see [SECURITY.md](../SECURITY.md).

## Example: the maintainer's own overlay

The maintainer runs RBV through a private overlay. It is not published, but this is what it holds, as a model for
yours:

| In the overlay | What it does |
|---|---|
| `overlay/CORE` | The pin: where the core checkout is, and the core commit to use. An empty commit means "the core's working tree", used only while developing a core change. |
| `overlay/config` | Three settings: the server address shown in setup instructions, how messages name the owner, and the agent's name on the tab marker. |
| `overlay/plugins/rbv-ha` | A plugin: `rbv ha` takes a screenshot of a home-automation dashboard, signed in with a token that is read from a file on the server and is not in the repository. |
| `overlay/plugins/rbv-design` | A plugin: `rbv design` keeps a second, signed-in browser on the server itself, for web tools that need an account. |
| `overlay/plugins/lib/` | The plugins' Node.js code: one helper for each, which its `rbv-<name>` script starts. |
| `overlay/brand.json`, `overlay/brand/` | The brand of the maintainer's own build of the app: publisher, the agent's name, the app's identity, where it looks for updates, and the emblem pictures. |
| `overlay/CHANGELOG.json`, `VERSION` | That build's own version and "what is new" list, separate from the core's. |
| `overlay/build-app.sh` | Builds that app from a temporary copy of the pinned core's `client/`, as in step 3 above, and puts the result where `rbv client` serves it. |
| `overlay/install.sh` | Unpacks the pinned core, links the plugins, installs the config (keeping a dated copy of a file that differs), stops a warm `rbv` daemon left from the previous version, then runs the core's `server/install.sh`. It can also report or rehearse without changing anything. |
| `overlay/core-watch` | Says when the public core has moved ahead of the pin. It updates nothing: taking a new core stays a deliberate step. |
| `overlay/check`, `overlay/test/` | The overlay's gate: the core's own `tools/check` on the pinned copy, then tests of the plugins and scripts. |
| `docs/`, agent instructions | Private notes: decisions, plans and the state of those machines. |

Keys are not in it. The dashboard token and the browser sign-ins exist only on the server.

## Start your own overlay

You need git and what the core needs: Linux, bash, Node.js 20 or newer with npm. Put the core and your overlay side
by side:

```bash
git clone https://github.com/neil-bh/remote-browser-core.git
mkdir my-rbv-overlay && cd my-rbv-overlay && git init
mkdir -p overlay/plugins
printf 'CORE_DIR=../remote-browser-core\nCORE_REF=%s\n' \
  "$(git -C ../remote-browser-core rev-parse HEAD)" > overlay/CORE
printf 'RBV_SERVER_HINT=you@your-server\nRBV_USER_NAME=you\nRBV_AGENT_NAME=Agent\n' > overlay/config
```

That gives this layout, once the two files below are added:

```
my-rbv-overlay/
  overlay/
    CORE              the pin: CORE_DIR (relative to this repository) and CORE_REF (a core commit)
    config            your settings, installed as ~/.config/rbv/config
    plugins/
      rbv-mobile      your own commands, one executable each
    install.sh        puts the pinned core and the rows above together
```

Edit `overlay/config` ([the keys](configuration.md)). Then add a plugin, here the one from
[plugins](plugins.md), as `overlay/plugins/rbv-mobile`:

```bash
#!/usr/bin/env bash
# rbv-plugin: screenshot a page at phone size (rbv mobile <url> [out.png])
set -euo pipefail
url="${1:?usage: rbv mobile <url> [out.png]}"
out="${2:-mobile.png}"
exec "$RBV_HOME/bin/rbv" render "$url" "$out" --w 390 --h 844 --dsf 3
```

And the install script, `overlay/install.sh`:

```bash
#!/usr/bin/env bash
# Installs the pinned core with this overlay's plugins and config. Safe to re-run.
set -euo pipefail
OVERLAY="$(cd "$(dirname "$(readlink -f "$0")")" && pwd)"
key() { sed -n "s/^$1=//p" "$OVERLAY/CORE" | head -1; }
CORE_DIR="$(cd "$OVERLAY/.." && cd "$(key CORE_DIR)" && pwd)"
CORE_REF="$(key CORE_REF)"
CONF="$HOME/.config/rbv"
BIN="${RBV_BIN_DIR:-$HOME/.local/bin}"

# 1. pin and export: one private copy for each core commit
if [[ -n "$CORE_REF" ]]; then
  sha="$(git -C "$CORE_DIR" rev-parse --verify "$CORE_REF^{commit}")"
  store="$HOME/.local/share/rbv-overlay/core"
  CORE="$store/$sha"
  if [[ ! -d "$CORE" ]]; then
    mkdir -p "$store"
    tmp="$(mktemp -d "$store/.new.XXXXXX")"
    git -C "$CORE_DIR" archive "$sha" | tar -x -C "$tmp"
    mv "$tmp" "$CORE"
  fi
else
  CORE="$CORE_DIR"      # an empty CORE_REF: the core's working tree, for developing a core change
fi
echo "core: $CORE"

# 2. add on: your plugins and your settings
mkdir -p "$CONF/plugins"
for p in "$OVERLAY"/plugins/rbv-*; do
  if [[ -f "$p" && -x "$p" ]]; then ln -sfn "$p" "$CONF/plugins/${p##*/}"; fi
done
if [[ -e "$CONF/config" ]] && ! cmp -s "$OVERLAY/config" "$CONF/config"; then
  cp -p "$CONF/config" "$CONF/config.bak-$(date +%Y%m%d-%H%M%S)"
fi
install -m 644 "$OVERLAY/config" "$CONF/config"

# 3. the core's own installer: dependencies, and `rbv` on PATH pointing at this copy
if [[ -x "$BIN/rbv" ]]; then "$BIN/rbv" daemon stop >/dev/null 2>&1 || true; fi
bash "$CORE/server/install.sh"
```

Make both executable, install and try it:

```bash
chmod +x overlay/install.sh overlay/plugins/rbv-mobile
overlay/install.sh
rbv help                               # "Installed plugins:" lists mobile
rbv mobile https://example.com phone.png
git add -A && git commit -m "My RBV overlay"
```

The first install of a new pin takes a minute or two, because the core's installer fetches the Node dependencies
for that copy. Chromium is shared between copies.

Three things to know:

- A plugin runs with your full rights, and so does an install script. Read what you add.
- Keep the overlay **private** if it holds host names, addresses or anything else about your systems, and keep keys
  and tokens out of it altogether: a plugin reads them from a file on the server that only you can read.
- A build of the app under your own brand is optional and more work: [building](building.md) lists the fields of
  `brand.json`, and step 3 of the section above is the method. Set `updateManifestURL` and `updateAssetPrefix`, or
  empty both, or your build will be offered this repository's releases as updates.

## Updating to a new core version

1. `git -C ../remote-browser-core pull`, and read the core's [CHANGELOG](../CHANGELOG.md) for changes to the
   extension points and to [the contract](../CONTRIBUTING.md#the-contract).
2. Move the pin: put the new commit in `overlay/CORE`.
3. Run `overlay/install.sh`, then `rbv doctor` and one of your own commands.
4. Commit the new pin, so the repository says which core you run.
5. To go back, restore the previous pin and run the install script again. Its copy is still on disk.

Old copies are not removed: delete the folders you no longer need from `~/.local/share/rbv-overlay/core/`. A
plugin that you take out of the overlay leaves a dangling link in `~/.config/rbv/plugins`; delete it. If you build
your own app, build it again from the new pin and check it before you hand it to your laptop.

## Contributing to the core while keeping your overlay private

Having an overlay does not stop you contributing; it makes it easier, because your personal changes are already
somewhere else.

**Which repository does a change belong in?** Ask two questions:

- *Would anyone else want it?* A bug fix, a new automation verb, a clearer message, a client for another desktop,
  a new setting with a neutral default: that is the **core**.
- *Does it name your machine?* A host name, an address, an account, a path on your server, your name or your
  brand, a plugin for a service only you run: that stays in your **overlay**.

A change is often both. Then split it: the general mechanism goes to the core (say, a new environment variable
that plugins receive), and the personal use of it stays in the overlay (your plugin that reads it).

**A general improvement goes to the core by fork, branch and pull request**, as
[CONTRIBUTING.md](../CONTRIBUTING.md) describes:

1. Fork the core on GitHub and, from your overlay's folder, add your fork to the checkout beside it:

   ```bash
   git -C ../remote-browser-core remote add fork https://github.com/<you>/remote-browser-core.git
   git -C ../remote-browser-core switch -c my-fix
   ```
2. Point your overlay at that work, so you can try the change with your real plugins and settings. While you
   are editing, empty the pin so the overlay uses the checkout's working tree:

   ```bash
   printf 'CORE_DIR=../remote-browser-core\nCORE_REF=\n' > overlay/CORE
   overlay/install.sh
   ```

   Or commit on your branch and pin that commit, which tests exactly what you will propose:
   `CORE_REF=<the commit on my-fix>`. Do not commit either pin to your overlay as its lasting state.
3. **Test against a plain core, with no overlay.** The pull request must work for somebody who has none. In the
   core checkout run the gate, which uses no overlay files:

   ```bash
   bash server/install.sh      # once
   tools/check
   ```

   If the change touches plugins or settings, also try it as a new user would, for example with
   `RBV_PLUGIN_DIR` set to an empty folder and no `~/.config/rbv/config`. A test that only passes with your
   plugin or your host is not a test of the core.
4. Push the branch to your fork and open the pull request. It holds **core files only**: no file, path, host
   name or screenshot from your overlay. The pull request template asks you to confirm that.
5. **After the merge, move the pin back to an upstream commit:**

   ```bash
   git -C ../remote-browser-core switch main
   git -C ../remote-browser-core pull origin main
   printf 'CORE_DIR=../remote-browser-core\nCORE_REF=%s\n' \
     "$(git -C ../remote-browser-core rev-parse origin/main)" > overlay/CORE
   overlay/install.sh
   ```

   Then commit the pin in your overlay. A pin on a fork branch is fine for a few days; left there, you stop
   getting everybody else's fixes.

**Your overlay repository stays private and is never part of the pull request.** Nobody needs to see it to review
your change, and you do not have to publish it to contribute. If a maintainer cannot reproduce a problem without
it, reduce it to a small neutral example (a five-line plugin, a config with made-up values) and put that in the
issue.

**If the core lacks a hook your overlay needs, propose the extension point upstream; do not patch the core.** A
private patch has to be carried over every new pin and is tested by nobody else. Open an idea issue or a thread
in [Discussions](https://github.com/neil-bh/remote-browser-core/discussions) that says what you are trying to do
and what the smallest neutral hook would be: a new config key, a variable passed to plugins, a way to name a brand
file at build time. Something that touches [the contract](../CONTRIBUTING.md#the-contract) is discussed before it
is built. Once it is merged, your overlay uses it like any other extension point.

[Back to the README](../README.md)
