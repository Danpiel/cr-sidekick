<div align="center">
  <a href="https://cr.danpiel.net">
    <img src="branding/GuildIcon.png" alt="Chain Reaction guild icon" width="160">
  </a>
  <h1>CR Sidekick</h1>
  <p>The Chain Reaction guild's tray app: combat logs, raid loot, the guild roster, bank and calendar.</p>
  <p>
    <a href="https://cr.danpiel.net">Chain Reaction</a> ·
    <a href="https://github.com/Danpiel/cr-sidekick/releases/latest">Download</a> ·
    <a href="https://foreverlogs.gg">Forever Logs</a>
  </p>
</div>

> **CR Sidekick** was Chronicle Sidekick until 0.25.0: it began as a fork of
> [Emyrk/chronicle-sidekick](https://github.com/Emyrk/chronicle-sidekick) and has been a standalone project since
> 2026-12-06, because it does far more than send logs to Chronicle. Combat logs go to
> [Forever Logs](https://foreverlogs.gg) by default (Chronicle stays one switch away, see [Forever Logs](#forever-logs));
> on top of that it carries raid loot and guild data between the guild site [cr.danpiel.net](https://cr.danpiel.net)
> and the WoW Forever addon Chain Reaction Companion ([Danpiel/ChainReactionCompanion](https://github.com/Danpiel/ChainReactionCompanion))
> (see [Chain Reaction guild sync](#chain-reaction-guild-sync)). Releases are Windows and Linux only, signed with the
> project's own update key: it updates itself from its own releases only. It installs a new version by itself and
> restarts (it looks at launch and every 4 hours, and waits for an upload under way to finish); **Install updates
> automatically** on the **Game & app** page turns that off, leaving the Update button.
>
> Until 0.39.0 its files kept the old name. 0.39.0 moves them by itself (see [The old name](#the-old-name)): no
> setting or sign-in is lost.

Sidekick runs on macOS, Windows, and Linux. It starts at login by default. It uploads supported combat logs after WoW exits, or live during the game, once you sign in to the log site and switch **Upload logs automatically** on; until then no log leaves the computer by itself. Everything is set in its settings window (a click on the tray icon opens it; the tray menu keeps only the essentials): **Combat logs** shows the upload status, whether the newest log was picked up, and the switch for automatic uploads; **Guild sync** is the bridge to the guild site; **Game & app** holds the WoW folders, start at login, updates and the interface language (English, or Russian). Each folder's `realmlist.wtf` routes its logs to the correct Chronicle site, using one Chronicle sign-in across all supported communities.

| WoW client | Combat logs | Communities |
| --- | --- | --- |
| WoW Forever | `Logs/WoWCombatLog.txt` and unique logs | Configured Blizzard client |
| Vanilla 1.12a | `CustomData/Chronicle_<character>.txt` | OctoWoW, CapyCraft, VanillaPlus, Kronos |
| Classic 1.14.2 through HermesProxy | `Logs/WoWCombatLog.txt` | Configured proxy server |
| TBC 2.4.3 | `Logs/WoWCombatLog.txt` | Moonwell, Crusader Storm |
| Wrath 3.3.5a | `Logs/WoWCombatLog.txt` | ChromieCraft, Warmane |

Legacy `realmlist.wtf` locations beside `Wow.exe` and under `Data/<locale>/` are supported.

## Forever Logs

The **Upload to** switch on the Combat logs page picks where logs go: **Forever Logs** (foreverlogs.gg, the WoW Forever
log site, the default) or **Chronicle**. With Forever Logs:

- **Sign in to Forever Logs** opens the site's own desktop sign-in in the browser, the one its Uploader uses (OAuth with
  PKCE, the answer comes back to a listener on 127.0.0.1). Sidekick keeps only the rotating refresh token, in the system
  keychain; access tokens live in memory for an hour.
- Every combat log becomes one public report, named after the guild (or "WoW Forever") and the time the log was
  started. The site has no appending, so each log is sent whole, gzipped (the site takes up to 100 MB), when the game
  closes or on Upload now.
- **Upload logs automatically** is off until you switch it on, and signing in does not switch it on: without it nothing
  goes up by itself, live or after the game, only what **Upload now** sends. An update from a version before 0.41.0,
  where it was on from the start, leaves it on for those who had signed in to the log site.
- **Live** (the site's choice in **Where the logs go** once automatic upload is on) streams the log while the game runs, so a raid is on the site as it
  happens. A live report opens once the newest log of a running WoW Forever client grows and holds a fight
  (damage or a miss), takes the new whole lines every five seconds as gzipped segments of up to 4 MB (the site's own
  Uploader contract: `/api/live/start`, `/segment`, `/heartbeat` every 30 seconds, `/finalize`), and closes when the
  game closes (the last line goes too), the game starts a newer log, the switch is turned off, or an hour passes
  without a fight. A later fight in the same log opens a new report from where the last one ended, after the log's
  `COMBAT_LOG_VERSION` line. The range being sent is saved in `live.json` (next to `state.json`) before it is sent, so
  a dropped connection or a restart of Sidekick resends the same bytes under the same number. The upload at game exit
  (and Upload now during the game) sends nothing again for a log that went live: the live report is its report. A
  report the site refuses or cannot take is given up, and the log is uploaded whole when the game closes, as before.
  During a raid, **Last report** opens the live report.
- **Reports go to** files the reports under one of the account's guilds on the site; with a single guild it is
  picked, and "Personal log" files them under no guild.
- Only WoW Forever logs are sent; other clients' logs need Chronicle. Chronicle's extras for WoW Forever (the
  collections artifact and the status Sidekick reports to Chronicle) are off while Forever Logs is chosen.

## Warcraft Logs

The **Where the logs go** card on the Combat logs page lists every site a log goes to, with what is happening at each
(waiting, live, uploading, uploaded, failed), the log in hand and a button for its report. Each site has its own
**Live / After the game** choice. Forever Logs or Chronicle is the main site; **Warcraft Logs**
(forever.warcraftlogs.com) is a second one with its own switch, off by default; with it on, a WoW Forever log goes to
both.

Warcraft Logs has no upload API and takes logs only from its own client, the
[Archon App](https://github.com/RPGLogs/Uploaders-archon/releases/latest). Sidekick does not talk to the site: it starts
Archon with its command line and follows Archon's log file.

- **Sign-in** is Archon's: sign in to Warcraft Logs in the Archon App once, choose **World of Warcraft: Forever**
  there, and the guild and who sees the reports. Sidekick never sees the password. With the switch off Sidekick does not
  touch Archon at all. With it on, it does not start Archon by itself until Archon's log shows a sign-in: the card asks
  for it and offers **Open Archon App**, and the logs wait in the queue. If Archon is signed out all the same when
  Sidekick starts it, it waits in its window and begins the upload right after the sign-in.
- **After the game** (the default): when the game closes and the engine archives the log, the same log is queued
  for Warcraft Logs (a hard link beside the archive, with the game's file name) and Archon is started with
  `--operation-name uploadALog --file-path <log>`. The report's code is read from Archon's log
  (`Report code: …`), the window shows the report, and Sidekick closes the Archon it started. A failed upload is tried
  three times, five minutes apart. The queue is `wcl.json` next to `state.json`.
- **Live** (it needs **Upload logs automatically**): once a running WoW Forever client writes its combat log, Archon is started with
  `--operation-name liveLog --directory-path <Logs>` (the whole file, real-time uploading) and stays open for the
  game; twenty seconds after the game closes Sidekick closes it. The log it covered is not uploaded again. A live
  report that stopped early (Archon closed during the raid) is followed by the whole log after the game.
- Archon takes a command only on the launch that starts it. An Archon you opened yourself is never closed by
  Sidekick: the card says it is waiting and offers **Close Archon App**.
- Archon's window opens when Sidekick starts it; with **Live** that happens during the game.
- If Archon is set to another game, Sidekick ends that launch at once and says so.

## Downloads

GitHub Releases provides both installed and portable options:

- **Windows:** per-user setup executables for x64 and ARM64, plus standalone executables.
- **macOS:** a drag-to-Applications DMG, plus the zipped universal app used by automatic updates.
- **Linux:** portable tarballs for x64 and ARM64.

### Antivirus check

Every release's Windows setup and program go to VirusTotal, which asks some 70 antivirus engines. The programs carry no
Windows signature, so an engine that judges by machine learning may take one for a threat; the report behind the file's
name has the details as of now, the table as of the release.

<!-- virustotal:start -->
[VirusTotal](https://www.virustotal.com) on the Windows files of **0.41.2**, 2026-12-28:

| File and its report | Engines that found something | Microsoft Defender |
| --- | --- | --- |
| [CR-Sidekick-Setup-windows-amd64.exe](https://www.virustotal.com/gui/file/d8e7c1737efb584a1a7c3b0b0c5a66c0dffe89ad51264af5481cdb5015ec8a5d) | 2 of 63: Kingsoft `malware.kb.a.711`, Trapmine `malicious.moderate.ml.score` | clean |
| [CR-Sidekick-windows-amd64.exe](https://www.virustotal.com/gui/file/b4d717f83b48d67b887d59b4f9bf6713f00e6c65794ed30b8e28f879b926f955) | 1 of 70: Trapmine `suspicious.low.ml.score` | clean |
<!-- virustotal:end -->

## Linux with Wine or Proton

Run the native Linux Sidekick build. If automatic detection misses a launcher-managed
installation, use **Add folder…** on the **Game & app** page and select the directory containing `WoW.exe`.
Sidekick resolves Wine and Proton game paths using the running process's
`WINEPREFIX` and `dosdevices` drive mappings, so each running client stays associated
with its own configured installation. Sidekick needs permission to read the game's
process information and read and write files in the game directory.

## ChronicleCompanion RPC

Vanilla 1.12a ChronicleCompanion can request an immutable combat-log upload
through Sidekick's versioned local file RPC. The initial RPC surface exposes only
`combat_log.upload`. See [the addon-facing RPC v1 contract](docs/chronicle-companion-rpc-v1.md)
for exact filenames, TSV records, retry behavior, processing states, and instance
links.

## Chain Reaction guild sync

For the guild Chain Reaction, Sidekick is the bridge between the guild site [cr.danpiel.net](https://cr.danpiel.net)
and the WoW Forever addon Chain Reaction Companion (`/cr` in game; its folder is `ChainReactionCompanion`,
`ChronicleCompanionForever` before the rename): the game has no internet, so Sidekick carries the data both
ways. While connected it writes what the site sends to
`Interface/AddOns/ChainReactionCompanion/LootSync.lua` in every Forever folder that has the addon (the addon
reads it at login or /reload), and uploads what the addon saved in
`WTF/Account/*/SavedVariables/ChainReactionCompanion.lua` (while the old version is installed, its folder and
`ChronicleCompanionForever.lua`):

| Data | Direction |
| --- | --- |
| Soft and hard reserves, loot awards | both ways |
| Raid edits: soft reserves closed or opened, raid finished, title, time, reserves per character | game to site |
| Raid signups made in game: coming or not, spec and soft reserves, handed to an officer's addon | game to site |
| Roster changes: joins, leaves, kicks, invites, rank changes | game to site |
| Guild bank: tabs, gold and the bank log | game to site |
| The in-game guild calendar | game to site |
| Upcoming raids (with their signups and loot lists) and events from the site | site to game |
| Game data: loot, creatures, vendors, trainers, quests and recipes the addon sees, without names, for the LibForever* libraries (WoW Forever installs only) | game to site |

Each kind has its own switch on the **Guild sync** page (raid edits and signups go with loot); a switch that is off stops both the addon's collecting
and the transfer on this computer. The guild master and officers connect from the same page; this sign-in is
separate from Chronicle's. The page also installs or updates the addon in each Forever folder with one click,
from the newest [release](https://github.com/Danpiel/ChainReactionCompanion/releases/latest), keeping the
replaced version in `Interface/CRSidekick-Backup`. Sidekick looks for a new release at launch and every
hour and, unless **Update automatically** is off, updates an installed addon by itself as soon as it finds one:
right away while the game is closed. While the game runs, it installs right away only when a `/reload` loads the
new version whole: the same `.toc` file list and load directives, and no file the installed version lacks, as the
game reads a `.toc` and finds new files only at its start. Otherwise it installs right after the game closes.
Development copies (links, git checkouts) are never touched. Installing the renamed addon where
`ChronicleCompanionForever` is moves the old folder to the backups too, so the game never loads both. While the game
is closed, Sidekick copies each account's `ChronicleCompanionForever.lua` (and `.lua.bak`) to
`ChainReactionCompanion.lua` where that file does not exist yet: the game names the SavedVariables file after the
folder. The addon itself renames the global inside to `ChainReactionCompanionDB`. `-loot-server` or `CR_LOOT_URL` points
it at another site for development. See [the loot sync contract](docs/cr-loot-sync.md),
[the guild sync contract](docs/cr-guild-sync.md) and [the game data contract](docs/cr-gamedata.md) for the endpoints and
file formats.

## When something goes wrong

- **Diagnostic logs → Open folder** on the **Game & app** page opens `%APPDATA%\cr-sidekick`: `uploader.log` is
  what Sidekick did, `crash.log` holds a crash, and `freeze.log` what every part was waiting for when Sidekick stopped
  answering for more than 30 seconds.
- Starting Sidekick again while it runs opens the running one's window. `cr-sidekick.exe -quit` asks it to quit
  and waits until it has; the Windows setup and the uninstaller do the same before they touch the program.
- A fresh install looks for WoW in the background (the registry, Battle.net, the usual folders of local drives); until
  it is done the window says so and nothing waits for it. **First steps** on the Combat logs page lists what is left to
  set up, and goes away when all of it is done or with **Hide**.

## The old name

What a version before 0.39.0 left under the name Chronicle Sidekick moves at the first start of a newer one:

| What | Before | Now |
| --- | --- | --- |
| Settings and logs | `%APPDATA%\chronicle-sidekick` (`~/.config/…`) | `%APPDATA%\cr-sidekick` |
| Sign-ins in the system keychain | `chronicle-sidekick` | `cr-sidekick` |
| Start at login | `com.chronicle.uploader`, `chronicle-sidekick.desktop` | `CR Sidekick`, `cr-sidekick.desktop` |
| Logs waiting for an upload, in the WoW folder | `ChronicleSidekick` | `CRSidekick` |
| Addon backups, in the WoW folder | `Interface/ChronicleSidekick-Backup` | `Interface/CRSidekick-Backup` |
| The installed program (Windows) | `chronicle-sidekick.exe` | `cr-sidekick.exe` |

- A folder that cannot be moved, because a program holds a file in it, stays in use as it is; the next start tries again.
- The installed program is renamed by the setup of the same version: once nothing is under way and the window is closed,
  Sidekick downloads it from the release (signed like every update), runs it silently and starts again under the new
  name. The setup renews the shortcuts, the entry in Apps and the uninstaller, and removes the old registry keys.
- A portable copy keeps the file name its user gave it.
- Releases carry every portable asset under both names, `CR-Sidekick-*` and `Chronicle-Sidekick-*`: versions before
  0.39.0 update themselves by the old one.
- What still says Chronicle means the log site [chronicleclassic.com](https://chronicleclassic.com), its protocols and
  its addons. The guild addon renames its saved data (`ChronicleCompanionForeverDB`) itself; Sidekick reads both names.

## Development

```sh
go test ./...
go build ./...
```

macOS requires the Xcode command-line tools and the pinned Sparkle framework:

```sh
sparkle_dir="$(scripts/setup-sparkle.sh)"
SPARKLE_DIR="$sparkle_dir" \
  CGO_CFLAGS="-F$sparkle_dir" \
  CGO_LDFLAGS="-F$sparkle_dir -Wl,-rpath,@executable_path/../Frameworks" \
  go build .
```

Windows builds are pure Go (`CGO_ENABLED=0`). The settings window is [Gio](https://gioui.org), which needs cgo and
these libraries on Linux (Debian and Ubuntu package names):

```sh
sudo apt-get install libwayland-dev libx11-dev libx11-xcb-dev libxkbcommon-x11-dev libgles2-mesa-dev \
  libegl1-mesa-dev libffi-dev libxcursor-dev libvulkan-dev
```

A Linux build without cgo still works, with the tray only. `go run ./scripts/ui-screenshot -out shots` draws every page
of the window with demo data in English and Russian; `-window -lang ru -page guild` opens the live window instead.

## Releases

Put the new version in `VERSION` (`0.36.0`) and push it to `main`: `.github/workflows/auto-release.yml` tags it
`v0.36.0` and starts the build on the tag, which tests and publishes the Windows portable and setup executables, the
Linux tarballs and the signed checksums. A tag pushed by hand (`v0.1.0`) still releases too.

Once a release is out, the build starts `.github/workflows/virustotal.yml`, which has VirusTotal check its Windows files
and commits the result to this README (so pull before the next push). It needs the secret `VT_API_KEY`, the key of a
VirusTotal account, and keeps to a free key's limits. To check a release again: Actions > VirusTotal > Run workflow.

Production releases require `UPDATE_SIGNING_KEY` in GitHub Actions. Keep encrypted offline backups. Losing either private key prevents normal update-key rotation.

The macOS app is ad-hoc signed, not notarized, so Gatekeeper may warn on the first manual installation.
