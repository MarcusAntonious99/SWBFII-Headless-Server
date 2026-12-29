# SWBF II (2005) Dedicated Server: Specification

Draft v0.13 · December 29, 2026

Changes since v0.1:

- Default permissions: five toggles added, for kick and swap team, server messages, rotation presets, logs and admin history, and backups.
- GAM-2: two settings added, the number of players needed to start and whether matches go on when everyone has left.
- NET-7: removed, because it only stated possible future work.
- NET-8: a setting for who can join, by network address. The server answers from the address the player asked.
- NET-9: playing over Tailscale from outside the local network, with an add-on for the player’s game.
- INT-5, INT-6: a live map tab with command posts, and with player and bot positions behind a permission of their own.
- INT-7: team colors on the live map, set for everyone by accounts with a permission of their own.
- GAM-3, GAM-4: settings for automatic team assignment, starting with the app, and the address to announce.
- GAM-5: balancing the teams between maps.
- ACC-8: accounts that manage accounts can link a client without the chat code.
- ACC-10: nicknames for accounts, which work in admin commands.
- ADM-6: heroes are given through the game's own offer, also from game chat. The other side's hero can be chosen too.
- ADM-7: any award that can be earned in a match instead of an elite rifle, one or all at once, for one life or until the map ends, also from game chat. Awards can be removed too.
- ADM-8: killing a player, behind a permission of its own.
- ADM-2: a player who isn’t connected can be blocked by client ID.
- OPS-2: the web GUI also accepts Tailscale addresses.
- OPS-3: how often backups are made, how many are kept, and downloading them.
- CFG-1 to CFG-5: a new section for the settings in the app’s YAML.
- MAP-7: when loop is off, the last map repeats.
- MAP-10: voting for the next map, as a stretch goal.

## Purpose and scope

A self-hosted dedicated server for Star Wars Battlefront II (2005) on a LAN, managed from a terminal and a web GUI, and deployed as a TrueNAS app. Battlefront (2004) is a later phase.

**Priority:** M = must (first release), S = should, G = stretch goal. Items marked *(proposed)* are suggestions beyond the original requirements.

## Findings that shape the design

- [SWBF2Admin](https://github.com/jweigelt/swbf2admin) (GPL-3.0, C#/.NET, Windows) covers a web panel, map rotation, kick and ban, chat commands, statistics and in-game Lua. It did not appear functional when tried, so it serves as a design guide, not the foundation.
- Its README describes web admin accounts but no per-feature permission toggles, account tiers or full terminal control.
- It supports the original dedicated server package as well as the GOG/Steam one. The GOG/Steam route depends on a GOG Galaxy account, which suits a container poorly.
- A community [LAN fix project](https://github.com/afrowebster/Battlefront-II-2005-1.1-GoG-Steam-version-Tailscale-LAN) reports that `/norender` (no 3D rendering) crashes the GOG/Steam 1.1 server at startup, and provides a proxy DLL to work around it.
- A [Docker image for Battlefront (2004)](https://github.com/LANCommander/LANCommander.Servers.StarWarsBattlefront) already runs that game’s server headless under Wine. This is encouraging for the same approach here, and useful for phase two.

## Proposed architecture

One Linux container holding two parts:

1. **Game server:** the Windows `BattlefrontII.exe` dedicated server running under Wine, controlled through an RCON plugin.
2. **Management service:** owns accounts, permissions, maps, moderation and stats, and exposes one internal API.

The web GUI and the terminal tool (working name `swbfctl`) are both clients of that API. A feature is written once, so both interfaces get the same behavior and permission checks.

## Platform and deployment

| ID | Requirement | Priority |
| --- | --- | --- |
| PLT-1 | The server shall run on Linux. Native Windows support is not required. | M |
| PLT-2 | The server shall install as a TrueNAS SCALE custom app (Docker Compose, 24.10 or later). | M |
| PLT-3 | Game files, database, config, logs and add-on maps shall live on mounted datasets and survive app updates. | M |
| PLT-4 | The image shall contain no game files; the owner supplies their own copy. | M |
| PLT-5 | The app shall report health and restart a crashed or hung game server. | S |
| PLT-6 | The same container should be easy to set up on other x86 Docker hosts, not only TrueNAS. | S |

## Game hosting and LAN

| ID | Requirement | Priority |
| --- | --- | --- |
| NET-1 | The server shall host one multiplayer session of Battlefront II (2005). | M |
| NET-2 | Clients on the same LAN shall find and join the session from the in-game LAN browser. | M |
| NET-3 | The session shall run with no internet connection. | S |
| NET-4 | The app shall use host networking or an equivalent that passes LAN discovery traffic. | M |
| NET-5 | Steam version clients shall be able to join the session. The disc version is out of scope for now. | M |
| NET-6 | GOG version clients should be able to join the same session. | S |
| NET-8 | A server setting decides who can join: the local network only, the local network and Tailscale (the default), or anyone. A join request from any other address is ignored. Whatever is chosen, a join request can't stop the server. A change applies when the game server next starts, like most other settings. The server answers from the address the player asked, so a player on the local network can also join with Tailscale running. | S |
| NET-9 | Players outside the local network can find and join the server over Tailscale. For this they put a small add-on file in their game folder and enter the server’s address once. Each release has the add-on as a separate download, so players don’t need the server’s files. It contains no game files, and is removed by deleting it. Players on the local network don’t need it. | S |
| GAM-1 | An authorized user shall start, stop and restart the game server. | M |
| GAM-2 | Server name, password, player limit, bot count, difficulty, heroes, friendly fire, tick rate, the number of players needed to start, and whether matches go on when everyone has left shall be configurable. | M |
| GAM-3 | The server settings can have the game assign teams automatically (off by default) and start the game server together with the app (on by default). | S |
| GAM-4 | The LAN address that the game server announces to clients can be set. Without it, the server uses the address of the network that has the default route. | S |
| GAM-5 | Optionally, teams are balanced between maps. Off by default, and it needs automatic team assignment. When a match ends, the players are divided for the next map so that the teams differ by at most one player and their average points per match are as close as possible. The average comes from all of a player’s saved matches, with or without an account. A player without saved matches counts as average for that group. Bots don’t count. Someone who joins later goes to the side with fewer players, as the game does by itself. Balancing never changes teams during a match. A manual swap still works and lasts until the next map. | S |

## Interfaces

| ID | Requirement | Priority |
| --- | --- | --- |
| INT-1 | Every server feature shall be available in both the terminal and the web GUI. | M |
| INT-2 | The terminal shall work from the app shell and require an account login. | M |
| INT-3 | The terminal shall offer scriptable commands with optional JSON output. | S |
| INT-4 | The web GUI shall show live status, players and current map. | M |
| INT-5 | The web GUI shall have a live map tab that shows the map being played, its command posts and the team that holds each. | S |
| INT-6 | The live map shall be able to mark where players and bots are. The marks can be switched on and off by any account with the permission for them. | S |
| INT-7 | An admin shall be able to choose the live map's colors for the Rebels, Empire, Republic, CIS and neutral posts, for everyone, and to go back to the defaults. This is a permission that other accounts can be given. | S |

## Accounts and permissions

| ID | Requirement | Priority |
| --- | --- | --- |
| ACC-1 | The server shall create and store user accounts. | M |
| ACC-2 | Accounts are for operating the server only; game clients shall never need one to connect. | M |
| ACC-3 | Accounts shall have a tier: admin or standard. | M |
| ACC-4 | Each account shall have individually toggleable feature permissions. | M |
| ACC-5 | Admins shall have all features by default. | M |
| ACC-6 | An account may optionally be linked to one or more client IDs. | M |
| ACC-7 | Linked accounts shall store leaderboard stats for those IDs. | M |
| ACC-8 | An account’s owner links it by typing a one-time code in game chat. Accounts with the permission to manage accounts can also link or unlink a client ID directly, without a code. | S |
| ACC-9 | Passwords shall be stored hashed, first run shall force an admin password, and the last admin cannot be removed. | M |
| ACC-10 | An account can have a nickname. In admin commands, from game chat, the terminal or the web GUI, it stands for the connected player linked to that account. Everyone can set their own, and accounts with the permission to manage accounts can set anyone’s. A nickname can’t be the same as another account’s name or nickname, or the in-game name of any other player the server has seen. If a connected player’s in-game name is the same as a nickname, the command goes to the player with that in-game name. The Players page shows the nickname beside the player’s name. A new nickname works right away. | S |

### Default permissions *(proposed)*

| Feature | Admin | Standard |
| --- | --- | --- |
| See map list | On | On |
| Display current map, with the live map and its command posts | On | On |
| See player and bot positions on the live map | On | Off |
| Change the live map's team colors | On | Off |
| Display leaderboard | On | On |
| Display stored user stats (own) | On | On |
| Display stored user stats (others) | On | Off |
| Add map | On | Off |
| Delete map | On | Off |
| Change map order | On | Off |
| Set next map | On | Off |
| End current match | On | Off |
| Toggle map rotation loop | On | Off |
| Timeout, block, unblock | On | Off |
| Grant hero, give and remove awards | On | Off |
| Kill a player | On | Off |
| Start, stop, server settings | On | Off |
| Manage accounts and permissions | On | Off |
| Kick and swap team | On | Off |
| Send server messages | On | Off |
| Save, load and delete rotation presets | On | Off |
| View logs and admin history | On | Off |
| Back up and restore | On | Off |

## Maps

| ID | Requirement | Priority |
| --- | --- | --- |
| MAP-1 | Users shall view the installed maps and the current rotation. | M |
| MAP-2 | Users shall add, delete and reorder rotation entries without ending the session. | M |
| MAP-3 | The current and next map shall be displayed. | M |
| MAP-4 | Deleting the map in play shall take effect after the match ends. | M |
| MAP-5 | Users shall set the next map without interrupting the current match. | S |
| MAP-6 | Rotations shall be savable as named presets. | S |
| MAP-7 | Map rotations shall have a toggleable “loop” setting that starts from the beginning of the list when the end is reached. When it is off, the last map repeats. | M |
| MAP-8 | Users shall end the current match and load the next map without ending the session. | S |
| MAP-9 | The server shall support modded add-on maps. The first version shall not rule this out. | G |
| MAP-10 | Players shall be able to vote for the next map. | G |

“Add” and “delete” here mean rotation entries. Installing new add-on map files may require a game server restart.

## Admin commands and moderation

| ID | Requirement | Priority |
| --- | --- | --- |
| ADM-1 | Timeout: remove a player and refuse rejoining for a set duration. | M |
| ADM-2 | Block: refuse a player until unblocked. A player who isn’t connected can be blocked, or timed out, by their client ID. | M |
| ADM-3 | Unblock: lift a block or timeout. | M |
| ADM-4 | Kick, swap team and send a server message. | S |
| ADM-5 | Every admin action shall be logged with account, target, time and reason. Reason shall be an optional field. | S |
| ADM-6 | Offer a chosen player the hero of their side with one command, from game chat, the terminal, or a button beside the player in the web GUI. The player has 30 seconds to accept, as with the game's own offer. A player who is dead isn't asked and can spawn as the hero right away. The player needs no account, and in chat the same rule applies as for award weapons. If their side already has a hero, the map has none, or heroes are switched off, the command says so. Optionally, the other side's hero of the same map can be chosen, for one life. A player on foot becomes that hero at once, anyone else at their next spawn, without an offer. | G |
| ADM-7 | Give a chosen player any award that can be earned in a match, from game chat, the terminal, or the player's row in the web GUI. All awards that work for the player's class can also be given at once. Each gift lasts for one life or until the map ends. If all awards are given until the map ends and the player changes class, they get the ones for the new class. If no award is named, the player gets the award weapon of their class. Awards can also be removed, one at a time or all at once, and the player can earn them again. The player needs no account. In chat, the command is only accepted from a player whose game is linked to an account with this permission. If an award does nothing for the player's class, or the player isn't alive, the command says so. | G |
| ADM-8 | Kill a chosen player who is alive, from game chat, the terminal, or the player's row in the web GUI. It counts as a death and costs 1 point, like a suicide, and nobody gets the kill. This has its own permission, on for admins and off for other accounts. The player needs no account, and in chat the same rule applies as for awards. | G |

Blocks should key on the client’s CD-key hash rather than name. IP blocks do not work on GOG servers, according to the SWBF2Admin README.

## Leaderboard and stats

| ID | Requirement | Priority |
| --- | --- | --- |
| STA-1 | The server shall display the current leaderboard: kills, deaths and score. | M |
| STA-2 | The server shall display stored stats for linked accounts. | M |
| STA-3 | Lifetime totals shall include matches played, wins, K/D ratio, and earned superlatives (public enemy, traitor, etc.). | S |
| STA-4 | Stats shall be exportable as CSV or JSON. | G |

## Security and operations

| ID | Requirement | Priority |
| --- | --- | --- |
| OPS-1 | The RCON port shall not be exposed outside the container. | M |
| OPS-2 | By default, the web GUI shall only accept devices on the local network and on Tailscale, with optional HTTPS. CFG-2 can open it to any address. | M |
| OPS-3 | The database and config shall be backed up and restorable. A backup is made every day, and others can be made at any time. The newest 14 are kept. Restoring one first saves the present state. Backups can be downloaded from the web GUI and the terminal. | S |
| OPS-4 | Logs shall be viewable from both interfaces. | S |

## App settings

These are set in the app’s YAML and apply when the app restarts.

| ID | Requirement | Priority |
| --- | --- | --- |
| CFG-1 | The port of the web GUI can be chosen. It is 8656 unless changed. | S |
| CFG-2 | The web GUI can be opened to any address, instead of only the local network and Tailscale. Off by default. | S |
| CFG-3 | The app can run a simulated game server with made-up players, to try everything without the game files. Off by default. | S |
| CFG-4 | Extra command line options can be passed to the game server. None by default. | S |
| CFG-5 | The game server only starts with the game version that the RCON plugin knows. This check can be switched off to try another version, which then has no RCON, so the app can’t control it. Off by default. | S |

## Acceptance tests

1. Two LAN clients find and join the server with the internet disconnected.
2. A map is added, moved and removed mid-match, nobody disconnects, and the next map follows the new order.
3. A standard account without a permission is refused in both the terminal and the GUI.
4. A blocked player cannot rejoin under a new name, and can after being unblocked.
5. Accounts, blocks and stats remain after the app is updated.

## Risks to test before building

1. **Headless server under Wine:** confirm it starts, stays up and is visible to LAN clients.
2. **RCON on the chosen server build:** confirm players, map rotation and moderation all work.
3. **Client ID:** confirm each LAN client reports a distinct, stable key hash.
4. **Heroes and awards:** the plugin can give and remove awards, offer heroes and kill players.

## Open decisions

- Server build: a Steam client has joined a GOG LAN server with no modifications to either side, so GOG is the leading choice. Still to confirm: that it works as a headless dedicated server under Wine.
