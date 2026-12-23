# Building the app

## Build it from source

On Linux or anywhere else with the tools below. You need Go (version in `client/go.mod`), Node.js and the Wails 3 command line:

```bash
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
bash client/scripts/build-windows.sh      # runs the tests, then writes client/build/RBVControl.exe
```

## Shipping your own build of the app

Settings fixed at build time live in `client/build/brand.json`. Every field may be left empty.

A build of your own would otherwise be offered this repository's releases as updates: set `updateManifestURL`
and `updateAssetPrefix` to your own, or make both empty.

| Field | Use |
|---|---|
| `publisher` | Shown in Add/Remove Programs, the exe's details and About |
| `agentName` | How the app names the agent in prompts, menus and lists (e.g. `Claude`); empty means "the agent" |
| `startMenuFolder` | Start menu folder; empty puts the shortcut at the top level |
| `appID` | The Add/Remove Programs key (default `RBVControl`) |
| `instanceID` | Name of the single-instance lock and the Windows manifest identity (letters, digits, `.`, `-`, `_`) |
| `updateManifestURL` | A `latest.json` for published builds; default: this repository's. Empty means updates come only from your server |
| `updateAssetPrefix` | Every download URL in that manifest must start with this; default: this repository's release downloads |
| `defaultServerAddress` | Pre-filled server address |
| `reportURL` | If set (https), told which version is installed |
| `reportHeaders` | Headers sent with that report |

The pictures are in `client/frontend/`, `client/internal/brand/` and `client/build/appicon.png`. The Windows
icon, `client/build/windows/icon.ico`, is generated from `appicon.png` only when it is missing. A build also
needs the newest entry in `client/CHANGELOG.json` to match `VERSION`.

[Back to the README](../README.md)
