# Laptop setup (Windows)

The laptop starts the link: the server cannot reach into the laptop, so the laptop runs `ssh -R 9222` to the
server and a browser with its debugging port open. RBV Control does both and asks you before the agent gets in.

## The picture, with the ports

```
 Laptop (Windows)                                    Server (Linux)
 +-----------------------------------+              +--------------------------------+
 | RBV Browser (Edge or Chrome,      |              | agent --> rbv (server/)        |
 |   own profile, debug port 9222)   |              |             |                  |
 |          ^                        |   ssh -R     |             v                  |
 | RBV Control (client/):            | <----------- |       localhost:9222           |
 |   tray app, relay and             |              |                                |
 |   permission gate                 |              | headless Chromium              |
 +-----------------------------------+              |   (rbv render, rbv fetch)      |
                                                    +--------------------------------+
```

## With RBV Control (recommended)
1. Install the server half (`bash server/install.sh` on the server), then build the app there:
   `bash client/scripts/build-windows.sh` (needs Go, Node.js and `wails3`; see [building.md](building.md)).
2. Copy the build to the laptop, for example from a laptop terminal (adjust the path to your clone):
   `scp user@your-server:rbv/client/build/RBVControl.exe .`
3. Run it. It installs itself for your user and lives in the notification area. The build is unsigned, so
   Windows or antivirus software may ask first.
4. In **Settings**, enter the server address (`user@your-server`). The app logs in with an SSH key and cannot
   type a password. If **Test login** fails, add the public key shown there to `~/.ssh/authorized_keys` on the
   server, or use the SSH terminal button once to accept the server's host key.

   <img src="images/screenshots/app-settings.png" alt="RBV Control's Settings page: the access choice Off, Ask first or Always allowed, how long Allow lasts, the server address user@your-server, the SSH key and the browser journey" width="100%">

5. Choose **Ask first** (the default) or **Always allowed**. Turn on *Start with Windows* if you want it always
   ready.
6. If `%USERPROFILE%\.ssh\config` has a `RemoteForward 9222 ...` line for this server, remove it: it would
   carry the agent straight to the browser, past the permission prompt.

Then ask your agent to look at your browser. On the server, `rbv tunnel status` shows the link and the access
mode. In the app, the Connection page shows each part of the link:

<img src="images/screenshots/app-connection.png" alt="RBV Control's Connection page on Windows: the agent can see your browser, with your browser running, the secure tunnel up and the agent's server able to see it, then the browser's version, port and profile folder, and the SSH tunnel's start time and process id" width="640">

The Connection picture is the real app on Windows, with the server address and the user folder changed (the build
shown names the agent "Claude"). The Settings picture shows sample data, rendered from the app's interface outside
Windows.

## Without the app
The link needs two things: a tunnel (step 1) and a browser in debugging mode (step 2). Set up this way there is
**no permission prompt, no activity list and no journey**: once both are up, anything on the server that can
reach the port can use that browser.

### Step 1: the tunnel
Either run this on the laptop and leave it running:

    ssh -N -R 9222:127.0.0.1:9222 user@your-server

or add a block to `%USERPROFILE%\.ssh\config`, so your ordinary SSH session carries the tunnel:

    Host your-server
        RemoteForward 9222 127.0.0.1:9222

### Step 2: the debugging browser
Start Edge with a profile of its own:

    msedge.exe --remote-debugging-port=9222 --remote-allow-origins=* --user-data-dir="%LOCALAPPDATA%\edge-rbv-debug"

Close both when you have finished, and remove the `RemoteForward` lines if you later move to the app.

## Troubleshooting
- The tunnel target must be `127.0.0.1`, not `localhost`: Windows may resolve `localhost` to IPv6 first, and
  the debugging port is IPv4 only.
- If the browser is open but `rbv pages` lists nothing, close every window using the `edge-rbv-debug` profile
  and start it again.
- A `Host` block in `~/.ssh/config` applies only when the host you type matches it.
- `rbv` never closes your browser; it only detaches.
- Never set `GatewayPorts` on the server or bind the debugging port to `0.0.0.0`.
