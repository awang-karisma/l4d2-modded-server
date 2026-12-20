# Left 4 Dead 2 Modded Docker Server

Modded Left 4 Dead 2 dedicated server extending [`sourceservers/left4dead2`](https://hub.docker.com/r/sourceservers/left4dead2) with **Metamod:Source**, **SourceMod**, a Go management dashboard (`l4d2-panel`) running as PID 1, and a lightweight custom bridge plugin (`l4d2_panel_bridge.sp`).

## Quick Start

```bash
cp .env.example .env
# Edit .env (set PANEL_OIDC_* or PANEL_PASSWORD, RCON_PASSWORD, HOSTNAME, SM_ADMINS, L4D2_UID/L4D2_GID, etc.)
docker compose up -d --build
```

Open the authenticated panel and complete the three-step game setup before the game can start. Choose **Save and start** or **Save without starting**; setup is persisted independently of configuration overrides. On later panel boots, `PANEL_GAME_AUTOSTART=true` (the default) starts configured servers; set it to `false` to leave them stopped. This variable does not override the setup wizard's explicit choice.

Useful Docker Compose commands:

```bash
docker compose up -d --build   # Build image and start the dashboard in background
docker compose logs -f l4d2    # Follow l4d2-panel HTTP/supervisor logs
docker compose restart         # Restart container and re-sync mods/configs
docker compose down            # Stop and remove container (keeps l4d2_data and l4d2_logs volumes)
```

> **First-boot / build time:** The initial `docker compose up -d --build` pulls `sourceservers/left4dead2` (full L4D2 dedicated server image), `node:22-bookworm`, and `golang:1.25-bookworm`, builds the SolidJS frontend and Go dashboard, downloads Metamod:Source and SourceMod, and compiles `l4d2_panel_bridge.sp`. Expect several minutes on first build depending on network speed; subsequent restarts reuse the built image with no new downloads.

> **Architecture:** `docker-compose.yml` sets `platform: linux/amd64` because `srcds_linux` is an x86/x86_64 Linux binary (required on Docker Desktop for Apple Silicon / ARM64 hosts).

## Local Development Without Docker

Use this workflow on x86-64 Linux to run the native supervisor, game server, and both panel plugins together. You need the distro's 32-bit Linux runtime (the retail `srcds_linux` and SteamCMD need it), plus Go, Node.js, pnpm, `curl`, and `tar`. Run the commands from the repo root. `make dev` and `make run` use a placeholder game directory by default; use the launch command below for game integration.

### Install the retail server and mod loaders

Install Steam app `222860` (Left 4 Dead 2 Dedicated Server), not the separate legacy Beta tool. If you already have SteamCMD or the retail server, reuse that installation rather than downloading it again. This example keeps both under the gitignored `.dev/` directory:

```bash
local_root="$PWD/.dev/l4d2-local"
mkdir -p "$local_root/steamcmd" "$local_root/server"
(
  set -euo pipefail
  curl -fsSL https://steamcdn-a.akamaihd.net/client/installer/steamcmd_linux.tar.gz \
    | tar -xz -C "$local_root/steamcmd"
  "$local_root/steamcmd/steamcmd.sh" \
    +force_install_dir "$local_root/server" \
    +login anonymous +app_update 222860 validate +quit
  test -x "$local_root/server/srcds_linux"
  test -d "$local_root/server/left4dead2"
)
```

Install the same Linux branches as the Docker build (Metamod:Source 1.12 and SourceMod 1.12). The archives go into `server/left4dead2`, not the server root. `.tmp/` may hold optional add-ons and source snippets; it is not required for the base setup.

```bash
(
  set -euo pipefail
  for spec in 'mms.alliedmods.net/mmsdrop mmsource' 'sm.alliedmods.net/smdrop sourcemod'; do
    read -r host project <<< "$spec"
    base="https://$host/1.12"
    archive=$(curl -fsSL "$base/$project-latest-linux")
    curl -fsSL "$base/$archive" -o "$local_root/$archive"
    tar -xzf "$local_root/$archive" -C "$local_root/server/left4dead2"
  done
)
```

### Build and launch

Copy the local config and starter menu once. Use these copies rather than pointing the supervisor at the repo's `config/` and `mods/`: first launch can migrate `config/server.cfg` to `mods/cfg/server.cfg`. This setup loads the panel plugins without the deployment's optional add-ons.

```bash
mkdir -p "$local_root/data" "$local_root/config" "$local_root/mods/sourcemod/configs/panel_menus"
cp -n config/{server.cfg,admins_simple.ini,host.txt,motd.txt} "$local_root/config/"
cp -n mods/sourcemod/configs/panel_menus/rescue.txt "$local_root/mods/sourcemod/configs/panel_menus/"
```

Compile both plugins with SourceMod's bundled compiler. Repeat this block after changing either `.sp` file:

```bash
(
  set -e
  sm="$local_root/server/left4dead2/addons/sourcemod"
  for plugin in l4d2_panel_bridge l4d2_panel_menus; do
    "$sm/scripting/spcomp64" -i "$sm/scripting/include" \
      -o "$sm/plugins/$plugin.smx" "$PWD/plugins/$plugin.sp"
  done
)
```

Build the frontend and supervisor with `make build`. Then run the supervisor in a dedicated terminal (`Ctrl+C` to stop it). Use a shell without `PANEL_OIDC_*` variables for Basic Auth. Both listeners bind only to loopback; the Steam anti-cheat and master-server listing are disabled for this local instance.

```bash
make build
(
  umask 077
  export PANEL_ADDR=127.0.0.1:8080 PANEL_GAME_AUTOSTART=true
  export SERVER_DIR="$local_root/server" MODS_DIR="$local_root/mods" CONFIG_DIR="$local_root/config"
  export STATS_DB_PATH="$local_root/data/rankings.db"
  export BIND_IP=127.0.0.1 PORT=27185 CLIENT_PORT=27186 SV_LAN=1
  export EXTRA_ARGS='-console -insecure -nomaster'
  export LD_LIBRARY_PATH="$SERVER_DIR/bin${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
  exec ./bin/l4d2-panel >> "$local_root/supervisor.log" 2>&1
)
```

### Verify and iterate

- Open [the local dashboard](http://127.0.0.1:8080), sign in as `admin`, and choose **Save and start** in the first-run setup. The password is `PANEL_PASSWORD` if set; otherwise use the newest generated password in `.dev/l4d2-local/supervisor.log`. Treat that log as private.
- In the dashboard **Console**, run `meta list` and `sm plugins list`. Expect **SourceMod**, **L4D2 Panel Bridge**, and **L4D2 Panel Menus**. The stock `nextmap.smx` warning is expected on L4D2; it does not prevent the panel plugins from loading. The dashboard **Commands** catalog should populate once the bridge responds.
- To join from the L4D2 client on the same machine, enter `connect 127.0.0.1:27185` in its developer console.
- After recompiling, run `sm plugins reload l4d2_panel_menus` to reload the menu plugin. If changing the bridge's map/session tracking or changing the bridge protocol on either side, restart the game through the supervisor so the bridge starts with fresh map state. For other bridge changes, use `sm plugins reload l4d2_panel_bridge`.
- After changing the Go supervisor or embedded frontend, run `make build` and restart the supervisor. If you launched it as the omp service `l4d2-local`, use `o2ctl services restart l4d2-local` instead of starting a second process on the same ports.
- Follow the game output in the dashboard **Console** (and inspect `server/left4dead2/addons/sourcemod/logs/` under the local root for SourceMod errors). Follow supervisor output with `tail -f .dev/l4d2-local/supervisor.log`. The local SQLite database is `.dev/l4d2-local/data/rankings.db`; it is separate from Docker. `make clean` deletes `.dev/`, including the downloaded server and local data.

## Web Dashboard & Authentication

- The dashboard is published on **localhost only**: `127.0.0.1:${PANEL_PORT:-8080}:8080` (`http://127.0.0.1:8080`).
- **OpenID Connect (OIDC):** Set `PANEL_OIDC_ISSUER`, `PANEL_OIDC_CLIENT_ID`, `PANEL_OIDC_CLIENT_SECRET`, and `PANEL_OIDC_ORIGIN` in `.env` to require OAuth2/OIDC login, and register `<PANEL_OIDC_ORIGIN>/auth/callback` as the exact callback URL. Optionally set `PANEL_OIDC_ALLOWED_SUBJECTS` to a comma-separated list of `sub` values to restrict access to specific users; when empty, any authenticated user verified by the configured issuer is allowed. Setting any `PANEL_OIDC_*` variable disables Basic Auth.
- **HTTP Basic Auth fallback:** When all five `PANEL_OIDC_*` variables are empty, the panel uses HTTP Basic Auth with username `admin` and `PANEL_PASSWORD`. If `PANEL_PASSWORD` is also empty, the panel generates a fresh password on startup and logs it once to the operator console (`docker compose logs l4d2`). There is no anonymous management mode.
- **Remote access (SSH tunnel):** Keep port `8080` bound to `127.0.0.1` and forward it over SSH:
  ```bash
  ssh -N -L 8080:127.0.0.1:8080 user@your-server
  ```
  Then open `http://127.0.0.1:8080` in your local browser.

### Extra launch arguments

Game settings resolve in order: an explicit SQLite override, the process environment, then the supervisor default. Empty saved strings and empty environment variables are intentional values; reset an override in Config to follow the current environment/default. `EXTRA_ARGS` is one such fallback. Compose operators set `HOSTNAME` for the game hostname; native invocations use `L4D2_HOSTNAME` to avoid Docker's automatically injected `HOSTNAME`.

The authenticated Config editor previews the next-start argument vector and, when running, the actual running vector. Shell-style quotes and escapes preserve argument boundaries, but expansion, command substitution, backticks and shell operators are not executed. Exact managed flag overrides require confirmation and can disagree with published ports or the panel's management target. Do not put secrets in arguments: redacted previews do not hide OS process arguments. Changes take effect on the next start or restart.

Authenticated API clients use `GET/POST /api/config`, `POST /api/config/preview`, and `GET/POST /api/setup`. Settings mutations use `{"values":{"hostname":"Example","extra_args":null}}`; `null` resets a key to its environment/default fallback and omitted keys are unchanged. Preview does not write. Managed launch overrides require `confirm_managed_overrides:true` as shown in the editor.

### Public leaderboard and in-game MOTD

The public leaderboard is disabled by default. Configure a reverse proxy with two distinct hostnames: one for the authenticated panel and one for the public leaderboard. The default Compose port binding stays on `127.0.0.1`, so a proxy on the Docker host can forward both hosts to `127.0.0.1:${PANEL_PORT:-8080}`. Forward the original `Host` header unchanged; forwarded-host headers are deliberately ignored. Terminate TLS at the proxy and protect the panel with HTTPS.

When TLS terminates at the proxy, panel mutations require a browser that sends the standard `Sec-Fetch-Site: same-origin` header. Forwarded scheme headers are not trusted; older browsers that omit Fetch Metadata can view the panel but cannot save changes through such a proxy.

Open the panel through its intended hostname (matching `PANEL_OIDC_ORIGIN` when OIDC is enabled), then enter that exact authority and the leaderboard authority in the public settings and enable it. Include a port only if browsers actually send it in the Host header (for example, `scores.example.com:8443`); hostnames are case-insensitive, but ports must match exactly. The two authorities must differ. The scheme selects the public URL, not the listener's TLS configuration. Routing changes immediately: the public host serves the leaderboard and game history, while the panel host still requires authentication; other hosts return 404. Changing the panel hostname requires disabling the feature, opening the panel through the new hostname, and enabling it again. Configure DNS and proxy routes first. Direct-IP and localhost access do not bypass the configured host restrictions.

The public and optional MOTD HTTP hosts serve the leaderboard at `/`, a paginated game history at `/history`, and individual recorded games at `/history/<id>`. Configure the proxy to forward all three paths on both hosts. Only GET and HEAD are accepted. A game is a recorded map run; game history and details show its duration and the recorded statistics for each player. Older per-player rows without a reliable shared game identity remain in rankings but are not grouped retroactively. Times in game history are UTC.

The leaderboard offers `/players/<steam64>/card.png` links for lifetime statistics, including when the leaderboard is filtered. Game details link to `/history/<game_id>/players/<steam64>/card.png` for that player's recorded map run. These existing links are direct PNG URLs. For social sharing, use `/players/<steam64>/card` for lifetime statistics or `/history/<game_id>/players/<steam64>/card` for a game session. Both serve HTML with Open Graph and Twitter image metadata pointing to the corresponding card PNG, a client-side meta refresh redirect to that PNG, and a fallback link. Both public and MOTD hosts serve the card routes; forward these paths through the reverse proxy too. Configure an HTTPS public host that is publicly reachable by crawlers when sharing. Discord, WhatsApp, and other services may not display an embed or immediately refresh cached images. Cards use the latest saved statistics, not unsaved live play. Workshop artwork is not included.

Optionally set `STEAM_WEB_API_KEY` to use your own Steam Web API key for player card identity artwork. If unset, the panel uses its bundled fallback key. Keep the key server-side and do not expose it to clients.

On the next game server start, the panel writes a separate `l4d2-panel-motd.txt` in the game directory containing the configured leaderboard URL and selects it with `+motdfile`. It never changes `config/motd.txt`. Restart the game server after enabling, disabling, or changing the public host or scheme; disabling returns to the ordinary MOTD on restart. The game client must be able to reach the public URL, and its embedded browser must support the chosen HTTP/TLS configuration; some game client settings may suppress MOTDs. The page uses server-rendered HTML and does not require JavaScript.

For L4D2's direct MOTD URL, configure the optional MOTD HTTP host in public settings. Its authority must differ from the panel authority; it may be the same as the public leaderboard authority if that host also serves HTTP. Configure the proxy to forward that HTTP host directly to the leaderboard without an HTTP-to-HTTPS redirect, preserving `Host`. The game client accepts direct `http://` MOTD URLs but not bare `https://` URLs, and its older embedded browser may not support modern TLS. The regular public URL and its scheme remain unchanged. Leaving the MOTD HTTP host empty preserves the previous generated URL, including HTTPS, so existing installations are not silently downgraded. Restart the game after changing the MOTD HTTP host.

HTTP is unencrypted and unauthenticated: anyone on the network can observe or alter the MOTD (including through a man-in-the-middle attack). Publish only information intended to be public, and do not enter credentials into an HTTP MOTD. Keep the authenticated panel exclusively behind HTTPS. Configure the proxy's HTTP listener to accept only the configured MOTD/public leaderboard authority and reject requests with the panel authority or any unknown `Host`; do not forward a catch-all HTTP virtual host to the application. The `Host` header is attacker-controlled: an attacker can send the panel authority to the HTTP listener regardless of the URL or DNS name used. The application receives proxied HTTP requests and cannot determine whether the original connection used TLS, so application host routing alone cannot enforce HTTPS for the panel.

Settings persist in `/data/rankings.db`, independently of container recreation. If a stored hostname, OIDC origin mismatch, or lost proxy configuration locks you out, align `PANEL_OIDC_ORIGIN` and callback registration with the stored panel authority, or stop the container, back up the database (including any SQLite WAL files), and use SQLite on the stopped database to run `DELETE FROM public_settings WHERE id=1;`. Restart the container to restore the default disabled routing, then correct the proxy and settings. The database is in the Compose `l4d2_data` volume; `docker volume inspect` shows its host mountpoint.

### Dashboard development

The Go module lives in `panel/`: `cmd/l4d2-panel` is the executable, `internal/panel` owns the application and embedded assets, and `internal/mapfile` provides map-name and VPK parsing. The dashboard frontend lives in `panel/frontend` as a SolidJS/Vite project. Node.js and pnpm 12.23.0 are required for local frontend work. Build its assets before building or testing the Go panel: the Go binary embeds `panel/internal/panel/web/dist`.

```bash
cd panel/frontend
pnpm install --frozen-lockfile
pnpm build
cd ..
go test ./...
go build ./cmd/l4d2-panel
```

For frontend development, run `pnpm dev` in `panel/frontend`; Vite proxies `/api` and `/auth` to the panel at `http://127.0.0.1:8080`. The production Docker build performs the frontend build automatically before compiling the panel. No Node.js runtime is needed in the final image.

## Host Permissions (`L4D2_UID` / `L4D2_GID`) & `/data` Volume

The container runs as non-root user `l4d2` (defaulting to `L4D2_UID=1000`, `L4D2_GID=1000`, safely reusing/renaming the Ubuntu base UID/GID 1000). The container user needs write permission on `./mods/addons/`, `./mods/native-addons/`, `./mods/sourcemod/`, and `./mods/cfg/` to manage files from the dashboard.

On Linux hosts where your user ID is not `1000:1000`, set them in `.env` before building:

```dotenv
L4D2_UID=1001   # output of `id -u`
L4D2_GID=1001   # output of `id -g`
```

If you change `L4D2_UID` or `L4D2_GID` **after** the named Docker volumes (`l4d2_data`, `l4d2_logs`) have already been created with the old owner, either recreate the volumes (if existing stats/logs can be discarded):

```bash
docker compose down -v
```

or update ownership on the existing volumes before restarting:

```bash
docker compose down
docker run --rm -u 0 \
  -v l4d2server_l4d2_data:/data \
  -v l4d2server_l4d2_logs:/logs \
  ubuntu:24.04 chown -R "$(id -u):$(id -g)" /data /logs
```

## Directory Layout

| Host / Volume Path | Mount Mode | Purpose |
|---|---|---|
| `config/server.cfg` | `:ro` | Legacy server config, copied once to `mods/cfg/server.cfg` if absent |
| `config/admins_simple.ini` | `:ro` | SourceMod admins list |
| `config/host.txt`, `config/motd.txt` | `:ro` | Server banner and MOTD |
| `mods/addons/*.vpk` | writable | Custom campaigns & `.vpk` addons (symlinked into `left4dead2/addons/` on boot; disabled addons live in `mods/addons/disabled/`) |
| `mods/native-addons/` | writable | Native addon files, mirrored as managed links under `left4dead2/addons/` on game start |
| `mods/sourcemod/plugins/*.smx` | writable | Custom SourceMod plugins (symlinked into `left4dead2/addons/sourcemod/plugins/` on boot; disabled plugins live in `mods/sourcemod/plugins/disabled/`) |
| `mods/sourcemod/{configs,extensions,gamedata,translations}/` | writable | Supporting SourceMod files overlaid on boot |
| `mods/cfg/` | writable | Server and plugin `.cfg` files overlaid into `left4dead2/cfg/` (including `server.cfg` and `sourcemod/*.cfg`) |
| `plugins/l4d2_panel_bridge.sp` | build-time | Custom bridge plugin compiled into the image when `INSTALL_SOURCEMOD=true` |
| `l4d2_data` (`/data`) | named volume | Persistent SQLite leaderboard and desired runtime settings (`/data/rankings.db` by default) |
| `l4d2_logs` (`/server/left4dead2/logs`) | named volume | Persistent SRCDS log directory |

## Drop-in Mods & Toggle Behavior

### `.vpk` Campaigns & Workshop Addons
1. Drop `.vpk` files into `mods/addons/`.
2. Enable or disable them from the Web Dashboard (which moves files between `mods/addons/` and `mods/addons/disabled/` and marks changes as pending until you click **Apply / Restart**), or restart manually (`docker compose restart`).
3. On every server start/restart, `l4d2-panel` clears stale managed symlinks and re-links only active `mods/addons/*.vpk` files.
4. Removing a `.vpk` or moving it to `disabled/` removes its symlink on the next restart.
5. Collisions with non-managed or framework files at the destination are skipped with a warning in logs rather than overwritten.

### Native addons

In **Mods → Native add-on files**, select individual files or a folder, optionally choose a directory relative to `addons/`, and install them. Folder structure is retained; paths beginning with `addons/` are interpreted relative to that directory. For example, install L4DToolZ's `l4dtoolz.vdf` at the addons root and its library at the relative path expected by that descriptor. Only install native binaries from sources you trust: they execute inside the game server. Archives must be extracted before upload.

Files are persisted in the writable `mods/native-addons/` bind mount. You can also place files there directly, preserving their paths relative to `left4dead2/addons/`. Restart the game to synchronize additions and removals. Existing game, Metamod, SourceMod, and other unmanaged files are never replaced; destination collisions are skipped and reported in the server log. Removing a managed file removes only its matching managed link on the next start. Manage top-level VPKs and SourceMod plugins through their respective controls instead. Uploads accept up to 256 files, 8 MiB per file, and 32 MiB per request.

The authenticated `GET /api/native-addons` lists managed files; `POST /api/native-addons` accepts `{"files":[{"path":"l4dtoolz.vdf","content":"<base64>"}]}`, and `POST /api/native-addons/remove` accepts `{"path":"l4dtoolz.vdf"}`. Paths are relative to the game addons directory.

### Steam Workshop Maps & Collections
1. In the **Maps** tab, queue public Left 4 Dead 2 Steam Workshop item or collection URLs (`https://steamcommunity.com/sharedfiles/filedetails/?id=...`). One background worker processes jobs FIFO; you can queue another while it runs. Duplicate active jobs and a full queue are rejected.
2. `l4d2-panel` downloads `.vpk` files directly from Steam's public Workshop CDN (no Steam login or SteamCMD required). The queue displays Steam Workshop titles for queued, active, and recent jobs (falling back to the Workshop ID when unavailable), alongside item-level titles, current download bytes and percentage when the size is known, collection counts, and per-item outcomes.
   The dashboard also keeps a compact Workshop status indicator in the page header across all tabs, showing queue activity, job titles, and an inline download progress bar, with an expandable details popover and **Maps** / **Open Maps & queue** link to return to the full queue and per-item results.
3. Downloads are bounded (2 GiB per item, 8 GiB per job, up to 64 items / depth 3 for collections); collection failures or non-L4D2/private items are reported per item as partial results. Pending jobs and recent history are held in memory and do not survive a panel restart.
4. Files are saved as `mods/addons/workshop-<id>.vpk` (existing active or disabled `workshop-<id>.vpk` files are skipped without overwriting) and require **Apply / Restart** to load. Apply after the queue drains; the pending restart is also available in **Mods**.

### SourceMod Plugins, Extensions & Configs
1. Drop compiled `.smx` plugins into `mods/sourcemod/plugins/`.
2. Place supporting files in `mods/sourcemod/{configs,extensions,gamedata,translations}/` and plugin `.cfg` files in `mods/cfg/sourcemod/`.
3. Toggling a user `.smx` in the Web Dashboard moves it between `mods/sourcemod/plugins/` and `mods/sourcemod/plugins/disabled/` and marks changes as pending (`pending_restart`) until you click **Apply / Restart**.
4. On every server start/restart, `l4d2-panel` clears previously managed symlinks in `left4dead2/addons/sourcemod/plugins/`, links only active top-level `mods/sourcemod/plugins/*.smx`, and overlays other SourceMod subdirectories (excluding `plugins/disabled/` and top-level `plugins/*.smx` so disabled or removed plugins are never copied back).
5. Bundled SourceMod plugins (such as `basecommands.smx` and `l4d2_panel_bridge.smx`) are preserved; if a host `.smx` has the same filename as a bundled plugin, `l4d2-panel` logs a warning and skips linking it.

The panel can also upload `.sp` sources and `.inc` dependencies to the persistent `mods/sourcemod/scripting/` workspace and compile a source with the installed SourceMod `spcomp64` (or `spcomp`) and both workspace and SourceMod include directories. A successful build atomically replaces the managed `.smx` in `mods/sourcemod/plugins/`; an existing disabled plugin stays disabled. Compilation errors return compiler diagnostics without changing the installed plugin. Builds and package changes take effect on the next game restart. A compiler is available only when SourceMod was installed in the image.

Include lookup searches the source file's directory first, then the workspace `include/` directory, the workspace root, and finally SourceMod's bundled includes; duplicate directories are searched only once.

The authenticated plugin-build API accepts JSON and base64-encoded file contents: `GET`/`POST /api/plugin-build/workspace` lists or uploads workspace files, `GET /api/plugin-build/file?path=...` reads one, and `POST /api/plugin-build/compile` accepts `{"source":"example.sp"}`. `POST /api/plugin-build/install` accepts `{"files":[{"path":"addons/sourcemod/plugins/example.smx","content":"..."}]}` with individual package files, not archives. Supported package paths are top-level `addons/sourcemod/plugins/*.smx`, files under `addons/sourcemod/{configs,gamedata,translations,extensions}/`, and `cfg/sourcemod/`; the latter is persisted through the writable `mods/cfg` mount. Uploads are limited to 256 files, 8 MiB per file and 32 MiB per JSON request. `POST /api/plugin-build/remove` with `{"name":"example.smx"}` removes a managed plugin; enable and disable continue to use Mods. Package files are written atomically one at a time; if an I/O error interrupts a package install, earlier files may already have been installed. Only install trusted source and packages: SourceMod extensions are native code, and compiling source is not a sandbox.

### In-game admin menu builder

Open **Files → In-game admin menu** to edit SourceMod's `adminmenu_custom.txt`. The builder supports categories, command entries, and nested argument menus that run in order: connected players, configured groups, mapcycle, fixed choices, and on/off. Add `#1`, `#2`, etc. to the command for quoted substitutions, or `@1`, `@2`, etc. for unquoted substitutions. SourceMod supports one category level; argument screens are sequential, not arbitrary subcategories. See the [SourceMod custom admin menu reference](https://wiki.alliedmods.net/Custom_Admin_Menu_(SourceMod)).

An empty, unmanaged menu opens with an editable **L4D2 Tools → Respawn player** starter. It uses `sm_respawn #1` with a live player picker that passes `#userid`. Install a respawn plugin that provides `sm_respawn` and grant the appropriate SourceMod access; the builder does not implement respawning. Save the menu, then choose **Reload in-game menu** to reload `adminmenu.smx` without restarting the game. Check Console for the result and reopen `!admin` (or `sm_admin` in the client console). If the game is stopped, the saved menu loads on its next start. **Reload file** only refreshes the web editor.

The builder saves a panel file override, not a change to the host copy. It reads the current config first and rewrites supported configs in standard KeyValues format, removing comments; it refuses files with unsupported structure instead of dropping entries. For hand-written syntax, use the text editor in Files. Prefer **Run as admin player**, which preserves the underlying command's access checks. **Run as server** bypasses them; set an explicit access command or override with the intended permissions before using it. This is an admin menu, not a public player menu.

### Standalone in-game menus

**Files → Standalone in-game menus** manages a separate set of KeyValues files for the bundled `l4d2_panel_menus.smx` plugin. Rebuild the image to install the plugin. Each file lives at `addons/sourcemod/configs/panel_menus/<id>.txt`; host files go in `mods/sourcemod/configs/panel_menus/`, and builder edits are stored as panel file overrides. The native `!admin` builder and the stats/config bridge are unchanged.

The `"Menu"` root contains `"title"`, an optional `"command"` (e.g. `"sm_rescue"` for `!rescue`), `"admin"` (a SourceMod command or override; omit it for public access), and `"enabled"` (`1` or `0`). The `"Commands"` section holds categories and entries. A command entry uses `"cmd"` with the native-style placeholders `#1` (quoted) and `@1` (unquoted) and numbered picker sections. A submenu entry uses `"menu" "other_id"` instead and opens `other_id.txt`, with Back returning to its parent. A file without an opening command can still be linked as a submenu. Opening commands must be unique, including against existing server commands. Access rules on menu, category, and entry are cumulative; commands execute as the clicking player by default.

The bundled example, [`rescue.txt`](mods/sourcemod/configs/panel_menus/rescue.txt), opens the dead-survivor picker directly with `!rescue`. Selecting a survivor passes their `#userid` to `sm_respawn`, which must already be provided by an enabled respawn plugin. Set **Menu layout → Open argument picker directly** (`"direct" "1"`) to skip navigation in any standalone menu with exactly one category, one command entry, and one argument picker. The category and entry access rules still apply. Other menus retain category navigation. Pickers also support lists, on/off, mapcycle, and SourceMod groups. Save, click **Reload in-game menu** to reload only the standalone menu plugin, and check Console for the result. Disabling a menu removes its opening command and hides links to it after the plugin reloads.

### Config Sync, Runtime Settings & Map Catalog
On every game start/restart, `l4d2-panel` syncs configs in order:
1. Overlays `mods/sourcemod/` into `left4dead2/addons/sourcemod/` and `mods/cfg/` into `left4dead2/cfg/`.
2. Copies non-empty `config/host.txt` and `config/motd.txt` to `left4dead2/`, and `config/admins_simple.ini` (plus deduplicated `SM_ADMINS`) to `left4dead2/addons/sourcemod/configs/admins_simple.ini`.
3. Applies supervisor-managed config overrides saved in `/data/rankings.db` via the **Files** tab (`#files`), including `cfg/server.cfg`, on top of the overlay.

For existing installations, if `config/server.cfg` exists and `mods/cfg/server.cfg` does not, startup copies it to the writable overlay before syncing. The legacy file is retained. If both exist, the overlay wins and the panel logs a warning; compare and reconcile the two files before removing the legacy file. Later changes to the legacy file are not applied. Startup fails if the migration cannot write the overlay. The `config/` mount remains necessary for the other configuration files.

The **Files** tab provides a file browser and text editor scoped to existing `cfg/server.cfg` and plugin config files (`.cfg`, `.ini`, `.txt`, `.kv`, `.vdf`, `.json`, `.toml`, `.yaml`, `.yml`, up to 512 KiB) under `cfg/sourcemod/` and `addons/sourcemod/configs/` (excluding `admins_simple.ini`, symlinks, and binary files). Edits are stored in `/data/rankings.db` and applied to the live game directory immediately without altering the host overlay; reset restores the `mods/` overlay copy when one exists. While the game server is running, type-aware **Reload config** (`exec server.cfg`, `exec sourcemod/...` or `sm_reloadadmins`) and **Reload plugin** (`sm plugins reload ...`) actions apply saved changes live. Executing `server.cfg` can change runtime CVars and other server behavior.
The server config executes at startup before the bridge applies desired runtime settings, which can override its CVars. Do not execute the obsolete `env_overrides.cfg`: it is no longer generated and an old copy could contain stale secrets.

The dashboard stores only explicit game-setting overrides in SQLite on `/data`. Runtime changes are queued for the current child's SourceMod bridge; the editor reports acknowledged live readbacks separately from saved values and reports waiting, unavailable, or error when application cannot be confirmed. Startup applies the latest resolved runtime values. **Push saved** retries all resolved runtime settings; **Pull live** reads non-secret settings and atomically saves them only if the child and relevant overrides have not changed. Bridge rejection or timeout leaves the desired setting intact. The `mods/cfg/server.cfg` overlay remains an advanced startup config; `sv_pure` is not managed by the panel.

`SV_PASSWORD` is a managed runtime setting: it may be stored in SQLite and is returned in plaintext to authenticated settings clients. Clearing it saves an empty string; resetting it follows the `SV_PASSWORD` environment fallback. The bridge cannot read passwords back; it reports whether the current child acknowledged the desired password. `RCON_PASSWORD` remains a deployment-only secret (generated when unset). Protect the database, environment and management interface. The bridge sends values as hex and suppresses protocol frames and known passwords from logs, but console output is not a secure transport against other server-side plugins or administrators. `l4d2-panel` runs `srcds_linux` on a private PTY with echo disabled.

Treat `sv_pure` as startup-only: configure it in `config/server.cfg` before starting the server. It is not managed by the dashboard or SourceMod runtime bridge.

Keep secrets such as `PANEL_PASSWORD`, `PANEL_OIDC_CLIENT_SECRET`, `RCON_PASSWORD`, and `SV_PASSWORD` in the environment, not runtime settings or checked-in configuration. The runtime configuration API does not expose secrets. SourceMod admins remain managed through `config/admins_simple.ini` and `SM_ADMINS`; third-party plugin configs and other static files remain managed in their existing host directories, not by runtime settings.

The map catalog and map change commands are handled natively in `l4d2-panel` (Go). The Maps page combines name/source search with an **All maps**, **Built-in**, **Downloaded**, or **Other loose maps** filter. Known official campaign map names found as loose files in the base game, `left4dead2_dlc*`, or `update/maps` directories are labeled built-in, including DLC and update campaigns. Maps found inside installed add-on VPKs, including panel-downloaded Workshop VPKs after they are loaded, are labeled downloaded. Other loose maps are listed separately because their origin is unknown; they may be manually installed or official maps not in the known-name list. Classification of loose files is based on the filename, not file contents or verified provenance, so a replacement using an official name is indistinguishable from the original. Duplicate map names are matched case-insensitively and retain the first discovered source.

The map catalog groups known built-in maps by campaign and downloaded maps by their VPK source, which may contain more than one campaign; VPKs remain separate groups even when their displayed titles match. For Workshop-backed maps, the panel looks up the Steam Workshop title asynchronously and stores it in a persistent cache. Until a title is available, a group with a common numbered chapter pattern such as `hehe39_1`, `hehe39_2`, and `hehe39_3` displays the common base `hehe39`; when the pattern is uncertain or there is only one map, it displays the VPK filename instead. These fallbacks work without network access. Other loose maps are grouped separately. Expand a group to choose a map; chapter names sort naturally, and a collapsed group indicates when it contains the current map. Search also matches group titles and sources and opens matching groups; clearing the search restores the previous expansion state.

The **Server** view (`#server`) displays live RCON status & engine telemetry (`fps`, CPU, network KB/s, connects, map changes, engine uptime), runtime difficulty/gamemode/mods/bridge summary, lifetime totals from `/data/rankings.db`, and the live online player list (enriched from SourceMod `sm_panel_players` when available, with RCON `status` fallback excluding client IP addresses), while the interactive console lives on the **Console** (`#console`) and **Commands** (`#commands`) tabs.

On the Commands page, the live console stays above the catalog as you scroll (except on short screens or while editing an argument). On narrow screens, select a command to expand its arguments and actions in the list; select it again to collapse it. Argument drafts remain available when switching commands or resizing the page.
On narrow screens, use **Filter** in the live console to reveal or hide the output filter; **Filter active** indicates that the displayed output is filtered even when the field is closed. The filter is shared with the Console page.

Commands submitted through the commands page wait for an exact, complete line matching the submitted command in the game process's PTY output, then keep the execution busy for another 1.5 seconds so subsequent output can appear in the console stream. A second commands-page execution or external console submission is rejected while this is pending. The command execution API returns 204 after the window, 409 if busy or the game stops, and 504 if no matching line arrives within 5 seconds; disconnecting the client does not end the pending window early. Internal bridge traffic and server output may still interleave. Echo matching is only a heuristic, not confirmation that the command succeeded or that following console lines belong to it; unrelated identical output can match, and builds that do not emit the command as an exact line will time out even if it executed. The PTY's terminal echo is disabled and the panel does not fabricate an echo for this check.

## Admin Setup

Add SteamIDs either in `config/admins_simple.ini`:

```ini
"STEAM_1:0:12345678" "99:z"
```

or via `SM_ADMINS` in `.env` (comma- or space-separated, granted `99:z` root access):

```dotenv
SM_ADMINS=STEAM_1:0:12345678,[U:1:24691356]
```

You can also manage admins directly in the dashboard under **Config** → **SourceMod admins**:
- **Assigning admins:** Pick from currently online human players, search connected user history (`/data/rankings.db`), or enter a SteamID manually (`STEAM_1:Y:Z`, `STEAM_0:Y:Z`, `[U:1:Z]`, or SteamID64). All formats are normalized to canonical `STEAM_1:Y:Z` because SourceMod's `admins_simple.ini` treats raw numeric SteamID64s as display names rather than Steam identities.
- **Precedence:** Manual entries in `config/admins_simple.ini` (and other non-managed file entries) take top priority and appear read-only. Panel-managed admins (persisted in SQLite `/data/rankings.db`) override matching `SM_ADMINS` defaults. `SM_ADMINS` env entries (`99:z`) appear read-only unless overridden by a panel entry.
- **Live sync:** Saving or removing a panel admin updates `admins_simple.ini` immediately when `addons/sourcemod/configs` exists and runs `sm_reloadadmins` if the server is running; otherwise changes apply on the next server start.

## Checking `sm plugins list`, Console & RCON

- **Why `docker attach` does not send console commands:** `l4d2-panel` (Go) runs as `PID 1` and directly executes `srcds_linux` (working directory `/server`) over pipes. Container `stdin` is not wired as an interactive TTY to `srcds_linux`.
- **Viewing console output:** `srcds_linux` stdout/stderr is captured into the dashboard's live **Console** (`#console`) and **Commands** (`#commands`) tabs (`docker compose logs -f l4d2` shows `l4d2-panel` process logs, and in-game log files are stored separately in the `l4d2_logs` volume at `/server/left4dead2/logs`).
- **Server status queries:** `l4d2-panel` queries game server status (hostname, map, player counts) solely via Source RCON over TCP on the configured `BIND_IP` and `PORT` (using `127.0.0.1` for the default wildcard bind). If `RCON_PASSWORD` is unset in `.env`, a random 16-byte hex password is generated internally for supervisor queries. Provisioning the password requires SourceMod and the panel bridge to start successfully.
- **Running `sm plugins list` / admin commands:** Set a strong `RCON_PASSWORD` in `.env`, then connect via in-game developer console or an authenticated RCON client over TCP `27015`:
  ```text
  rcon_password <your_password>
  rcon meta list
  rcon sm plugins list
  ```
- **Operational limitation:** Runtime stdin pipe command delivery (`quit`, `changelevel`) to `srcds_linux` has not been verified against a live L4D2 container in this environment; some Source Dedicated Server builds behave differently when `stdin` is a pipe rather than a PTY.

## Player Rankings & Custom Stats Plugin

The dashboard includes a self-contained SQLite leaderboard stored at `/data/rankings.db` (WAL mode, persisted in the `l4d2_data` Docker volume). It uses a custom thin plugin (`plugins/l4d2_panel_bridge.sp`) and does **not** import legacy external MySQL stats schemas (such as `Jackzmc/l4d2-stats-plugin` or `l4d2_simpleplayerstats`).

- **SourceMod compilation:** During `docker build`, when `INSTALL_SOURCEMOD=true`, `l4d2_panel_bridge.sp` is compiled with SourceMod's bundled `spcomp64` (or `spcomp`) into `/server/left4dead2/addons/sourcemod/plugins/l4d2_panel_bridge.smx`.
- **Transport:** The plugin performs no SQL, extensions, or network I/O. It buffers player counters and emits these stats `PrintToServer` lines:
  - `[L4D2STATS/2] mapstart <session> <hex-utf8-map>`
  - `[L4D2STATS/2] seen <session> <steam64> <hex-utf8-name>` (no flag)
  - `[L4D2STATS/2] flush <session> <steam64> <hex-utf8-name> <values>`, where `values` contains 19 comma-separated counters in order: common, headshots, smoker, boomer, hunter, spitter, jockey, charger, tank, witch, medkits, pills, adrenaline, defibs, incaps, deaths, friendly-fire damage, revives, and finales. Witch kills have their own field.
  - An unavailable player name is represented by `-`. Neither the v1 format nor v2 per-event formats are accepted. Existing stored database data remains intact, and database migrations are retained.
  - The Go supervisor filters stats lines out of the dashboard log view and writes batches asynchronously from a bounded `2048`-event queue (`dropped_events` is reported if the queue ever overflows).
- **Tracked events & point rules:**
  - `seen` (authorized non-bot player): upserts player record, latest UTF-8 display name, and `last_seen` timestamp (`0` pts)
  - `common` (`infected_death` by an authenticated human survivor): `+1` pt (`+1` headshot bonus)
  - `special` (`player_death` for team 3 Special Infected / Tank, or `witch_killed`, by an authenticated human survivor): `+5` pts (`+1` headshot bonus on `player_death`)
  - `revive` (`revive_success` with `ledge_hang == 0`, by an authenticated human survivor): `+5` pts
  - `finale` (`finale_win` awarded to surviving authenticated human survivors): `+25` pts
  - `friendly-fire damage` (`player_hurt` positive `dmg_health` by an authenticated human survivor against another survivor, including bots): records the reported health damage, with no point penalty. Self-damage, world/enemy damage, bot attackers and zero-damage events are excluded. Only damage reported by the game in this event is collected.
  - The public leaderboard's **Friendly fire damage** column follows the selected map and campaign filters. Previously unrecorded damage cannot be recovered.
  - In-game chat groups qualifying hits by attacker and victim, announcing their names and total damage after 5 seconds without another hit by that attacker on that victim. Each new hit extends the wait. Set `l4d2_panel_ff_notice_delay 10` in the dashboard **Console** or an admin server console to change the delay live; `0` disables notices without disabling stat collection. To persist it, set the ConVar in `mods/cfg/sourcemod/l4d2_panel_bridge.cfg` using the deployment's cfg overlay, or in the generated `cfg/sourcemod/l4d2_panel_bridge.cfg` using the panel Files editor where available. Changing the delay or ending the map discards pending notices; a client disconnecting discards notices involving that client.
- **Limitations:**
  - Only authenticated non-bot players with a valid SteamID64 are scored (bots and `ledge_hang` pull-ups are excluded).
  - `witch_killed` does not emit a headshot field in L4D2 game events, so headshot bonuses apply only to `infected_death` and `player_death`.
  - No per-weapon breakdown or RCON-based stat queries are implemented.
- **Bridge metadata:** `l4d2_panel_bridge.sp` (`v1.4.0`) also includes SteamID64 on `sm_panel_players` for authorized human players.

## Pinning Versions

In `.env`:
- Pin the L4D2 base image tag (e.g. `L4D2_TAG=2243-20261125`).
- Pin Metamod:Source / SourceMod branches via `MMS_BRANCH` / `SM_BRANCH`, or exact tarballs via `MMS_URL` / `SM_URL`.
- Rebuild with `docker compose build --no-cache`.
