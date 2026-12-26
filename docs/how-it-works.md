# How it works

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

**An honest limit.** The live link hands an automated agent a browser. Read [SECURITY.md](../SECURITY.md) before you
use it. RBV is at version 0.1.0, the app is Windows only today and its builds are unsigned.

## The two halves

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/how-it-works-dark.svg">
  <img src="images/how-it-works-light.svg" alt="Three steps: your agent on a server runs rbv, which renders and reads pages there or asks to use your own browser; RBV Control on your laptop is the permission gate, Off, Ask first or Always allowed; then your own browser, in a separate profile, with the tab marked while the agent is attached" width="880">
</picture>

There are two halves, released under one version ([`VERSION`](../VERSION)).

- **Server** (`server/`): the `rbv` command.
- **Client** (`client/`): **RBV Control**, a Windows tray app. It runs the browser and the SSH tunnel, and is
  the permission gate: **Off**, **Ask first** (the default) or **Always allowed**. While the agent is
  attached the tab is visibly marked, and the app keeps an activity list and a journey log.

The laptop opens the connection; the server never connects to the laptop.

[The same picture, with the ports](laptop-setup.md#the-picture-with-the-ports).

## In the app

RBV Control, the tray app on the laptop, in its dark theme.

<img src="images/screenshots/app-prompt.png" alt="The permission prompt: the agent wants to take a screenshot of your browser, with the buttons Allow for 1 hour, Allow until I stop it and Not now" width="100%">

Ask first: nothing happens until you answer. (Sample data, rendered from the app's interface outside Windows.)

<img src="images/screenshots/app-home.png" alt="RBV Control on Windows, docked as a narrow panel beside the RBV Browser: the Home page says it is ready when the agent needs it, lists the last sites and tabs, and shows chips for Asks first, the browser, the link to the server and whether the server can reach it; the browser beside it shows a public sign-up page" width="100%">

Home, docked beside the RBV Browser: the link's state and what happened in the browser.

<img src="images/screenshots/app-journey.png" alt="The Journey page on Windows: filters for who and what, a search box, and a timed log of sites, pages and tabs with their addresses, each marked You or the agent's name" width="640">

Journey: who did what in the RBV Browser.

Home and Journey are the real app on Windows, with names changed and some Journey rows cut out. The build shown
sets [`agentName`](../client/README.md) to "Claude", so the app says Claude where a plain build says "the agent".
The page in the browser is a public sign-up form, opened only to have something to show.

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
about" in [SECURITY.md](../SECURITY.md).

[Back to the README](../README.md)
