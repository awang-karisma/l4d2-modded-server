# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

- **Server operator / admins:** Community host and delegated SourceMod admins managing the Left 4 Dead 2 dedicated server via the authenticated `l4d2-panel` dashboard (localhost, SSH tunnel, or TLS reverse proxy with HTTP Basic Auth).
- **Community players:** Players connecting to the server and viewing the separate public leaderboard, match history, shareable player cards, and in-game MOTD pages.

## Product Purpose

Provide a single-binary control plane (`l4d2-panel`) that runs `srcds_linux` as PID 1 inside Docker and gives operators real-time server telemetry, live console and command execution, Workshop/custom map and SourceMod plugin management, live CVar synchronization, admin management, and persistent SQLite player rankings without external panel databases or Node.js in production.

## Positioning

Self-contained Go supervisor and embedded SolidJS dashboard tightly coupled to a custom thin SourceMod bridge (`l4d2_panel_bridge.sp`) over PTY and RCON—replacing fragmented RCON tools, manual VPK/SMX file juggling, and external MySQL stats stacks with one deployable unit.

## Operating Context

- **Admin surface (`panel/frontend`):** SolidJS/Vite single-page app built into `panel/web/dist` and embedded in the Go binary; connects to `/api/*` and SSE streams for server status, console logs, and Workshop download queue progress.
- **Public & MOTD surfaces (`panel/templates`):** Separate server-rendered HTML templates (`/`, `/history`, `/history/<id>`) and PNG/OG player cards on dedicated public/MOTD hostnames; intentionally zero-JS for L4D2's embedded MOTD browser.
- **Persistence & bridge:** Desired settings, admin overrides, Workshop title cache, and gameplay stats live in SQLite (`/data/rankings.db`). Live server mutations and player state require `srcds_linux` and `l4d2_panel_bridge.sp` to be running and ready.

## Capabilities and Constraints

- **Managed surfaces in `panel/frontend`:** Server status/telemetry/online players, live Console, dynamic SourceMod Commands catalog, Maps & Steam Workshop queue, Mods (`.vpk` and `.smx` enable/disable with pending-restart tracking), Rankings, and Config (desired vs. live CVar push/pull, public/MOTD host settings, SourceMod admins).
- **Secrets boundary:** `PANEL_PASSWORD`, `RCON_PASSWORD`, and `SV_PASSWORD` live only in environment variables and are never stored in SQLite or returned by configuration APIs.
- **Runtime constraints:** No Node.js runtime in production; frontend assets must compile to static files under `panel/web/dist`. Mod changes and public MOTD host changes require game server restarts to take effect.

## Brand Commitments

- **Dynamic server name:** The dashboard identity/title should reflect the configured L4D2 server name (`HOSTNAME` / live `hostname` CVar in L4D2 config) rather than relying solely on a static hardcoded brand name ("Field Ledger" is currently in place in markup/title and should link to the L4D2 server name).
- **Existing mark:** Geometric ledger emblem at `panel/frontend/public/mark.svg`.

## Evidence on Hand

- Live SolidJS views in `panel/frontend/src/views/` (`Server.jsx`, `Console.jsx`, `Commands.jsx`, `Maps.jsx`, `Mods.jsx`, `Rankings.jsx`, `Config.jsx`), shared stylesheet `panel/frontend/src/style.css`, and bundled fonts (`barlow-condensed.woff2`, `plex-sans.woff2`).
- Operational and API documentation in `README.md` and Go backend handlers in `panel/*.go`.

## Product Principles

- **Operational clarity over ornament:** Show process state, bridge readiness, pending restarts, and live vs. desired drift unambiguously so admins never misread server state.
- **Direct action with explicit blast radius:** Distinguish immediate live actions (RCON commands, CVar push) from file/restart-gated changes (mods, MOTD settings).
- **Self-contained durability:** Keep all UI assets, fonts, and state self-hosted with no external CDN or runtime dependencies.
