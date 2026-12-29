# Battlefront II (2005) headless server

A dedicated server for Star Wars Battlefront II (2005) on your own LAN. It runs the GOG version 1.1 of the game under Wine without a screen, and is managed from a web GUI or a terminal. It installs as a TrueNAS SCALE custom app or on any x86 Docker host.

You need your own copy of the game. No game files are included here or in the image.

## State of the project

It runs on the real game: it starts without a screen, plays matches with bots, and a real player has played many full matches over the LAN, staying connected from map to map. It runs as an app on TrueNAS 25.10.

These points still have to be settled:

| To check | What the code assumes now | Where to change it |
|---|---|---|
| Client IDs | They stay the same between visits, and differ between players. Seen for one player only. IDs shared by two connected players are refused for blocks and links | `internal/server/server.go` |
| Who won a match | Flag and assault modes by score, others by reinforcements. Which team is side 1 is worked out from the player counts in `/status` | `winner`, `learnSides` in `internal/server/server.go` |

Superlatives (public enemy, traitor and so on) are not recorded yet, because it is unknown how to read them from the game.

The requirements are in the [specification](docs/specification.md). The [original version](docs/specification-v0.1-original.md) is kept for comparison.

## Install on TrueNAS SCALE (24.10 or later)

1. Create two folders on a dataset, for example `swbf2/game` and `swbf2/data`. Give the user `apps` (568) write access to `data` and read access to `game`. If only a group such as `builtin_users` can read your game, add `group_add: ["545"]` with that group's number to the YAML.
2. Copy your game into `game`, so that `game/GameData/BattlefrontII.exe` exists.
3. In **Apps > Discover Apps**, open the three-dot menu, choose **Install via YAML** and paste [compose.yaml](compose.yaml) with your two paths.
4. Open `http://<your server>:8656` and create the admin account. Do this right away: until then, anyone on your LAN can.

The image is published to `ghcr.io` when a version tag such as `v0.1.0` is pushed. GitHub makes a new package private: set it to public once, under **Package settings > Change visibility**, or sign TrueNAS in to `ghcr.io`. On another Docker host, `docker compose up -d` with the same file does the job.

To look around without the game files, set `SWBF_SIM: "true"`.

## The terminal

From the app's shell:

```
swbfctl                       # a prompt; asks for your account first
swbfctl status --json         # one command, for scripts
swbfctl rotation add tat2g_con 2
swbfctl timeout "Some Player" 30m spamming
swbfctl help
```

It uses the same API as the web GUI, with the same permission checks. From another computer, set `SWBF_URL=http://<your server>:8656`.

## Good to know

- **Ports:** UDP 3656 and 3658 for the game, TCP 8656 for the web GUI. The remote console listens on 127.0.0.1 only and has a new random password at every start. With host networking, 127.0.0.1 is shared with the host itself.
- **Access:** the web GUI accepts only the local network and Tailscale addresses. `SWBF_ALLOW_PUBLIC=true` lifts that.
- **Several networks on the host:** if clients see the server but can't join, set the LAN address in the server settings. Without it, the app announces the address of the network with the default route.
- **Who can join:** the local network and Tailscale addresses by default. The server settings have a choice for the local network only and one for anyone. Others are ignored.
- **Playing from outside your network:** over Tailscale, with an add-on for the player's game. See [Playing over Tailscale](docs/tailscale.md).
- **Settings** apply when the game server next starts. The rotation applies at once.
- **Loop off:** when the list ends, the last map repeats until you change something.
- **Deleting the map in play** takes effect when the match ends.
- **Add-on maps** go in `data/addon`. Restart the app to pick them up.
- **Backups** are made daily in `data/backups`; the last 14 are kept.

| Variable | Default | |
|---|---|---|
| `SWBF_LISTEN` | `:8656` | address of the web GUI and API |
| `SWBF_HTTPS` | `false` | HTTPS, with `data/tls/cert.pem` and `key.pem` or a self-signed certificate |
| `SWBF_ALLOW_PUBLIC` | `false` | accept clients from outside private networks |
| `SWBF_SIM` | `false` | simulated game server |
| `SWBF_EXTRA_ARGS` | | extra switches for the game |
| `SWBF_ANY_BUILD` | `false` | start an unknown build of the game; it will have no remote console |

## How it fits together

- `cmd/swbfd`: the management service. It runs the game and serves the API and web GUI.
- `cmd/swbfctl`: the terminal tool, a client of the API.
- `internal/server`: features. `internal/api`: the API and its permission checks. `internal/store`: the database.
- `internal/rotation`: the map order. The service keeps the game's own list at two maps, the current and the next one, so edits never disturb a match.
- `internal/sim`: the simulated game server.
- `plugin/addon`: the add-on for players outside the network, a `dinput8.dll` of its own.
- `plugin`: `dinput8.dll`, which the game loads from its folder. It makes `/norender` work and adds the remote console.

```
go test ./...
make -C plugin all test    # needs gcc-mingw-w64-i686; go test then also runs it under Wine
SWBF_SIM=true SWBF_DATA=/tmp/swbf go run ./cmd/swbfd
```

## Licence and credits

GPL-3.0, because the plugin builds on two GPL-3.0 projects:

- [SWBF2Admin](https://github.com/jweigelt/swbf2admin) by Jan "LeKeks" Weigelt, Yoni and AsLan: remote console protocol, addresses and patches.
- [Battlefront II LAN over Tailscale](https://github.com/afrowebster/Battlefront-II-2005-1.1-GoG-Steam-version-Tailscale-LAN) by afrowebster: the `/norender` fix, ports and switches.

An unofficial fan project, not affiliated with Lucasfilm, Disney, Pandemic, Aspyr, GOG or Valve.
