# Configuration

`~/.config/rbv/config` holds `KEY=VALUE` lines. It is read, never executed. A variable already set in the
environment wins.

| Key | Default | Use |
|---|---|---|
| `RBV_SERVER_HINT` | `user@your-server` | The `user@host` shown in setup instructions |
| `RBV_USER_NAME` | `the user` | How messages refer to you |
| `RBV_AGENT_NAME` | `Agent` | Name shown on the tab marker and in messages |
| `RBV_CLIENT_RELEASE` | `client/build/release` | Folder `rbv client info\|get` serves the app build from (use an absolute path; `~` is not expanded) |

The app has its own setting for the agent's name (`agentName`, below), fixed when it is built.

Environment only:

| Variable | Default | Use |
|---|---|---|
| `RBV_PORT` | `9222` | The server end of the tunnel |
| `RBV_ASK_WAIT` | `120` | Seconds to wait for an answer to the permission prompt |
| `RBV_PLUGIN_DIR` | `~/.config/rbv/plugins` | Where plugins are looked for first |
| `RBV_DAEMON_IDLE_SECS` | `600` | The warm daemon exits after this long idle |
| `RBV_DAEMON_SOCK` | in a private runtime directory | The daemon's socket |
| `RBV_NO_DAEMON` | unset | Set to `1` to connect directly every time |

[Back to the README](../README.md)
