#!/usr/bin/env bash
set -euo pipefail

SERVER_DIR="${SERVER_DIR:-/server}"
SERVER_DIR="${SERVER_DIR%/}"
GAME_DIR="${GAME_DIR:-${SERVER_DIR}/left4dead2}"
GAME_DIR="${GAME_DIR%/}"
MODS_DIR="${MODS_DIR:-/mods}"
MODS_DIR="${MODS_DIR%/}"
CONFIG_DIR="${CONFIG_DIR:-/config}"
CONFIG_DIR="${CONFIG_DIR%/}"
SRCDS_BIN="${SRCDS_BIN:-${SERVER_DIR}/srcds_linux}"

log() {
    printf '[l4d2-entrypoint] %s\n' "$*"
}

sanitize_cvar() {
    local val="$1"
    val="${val//$'\r'/}"
    val="${val//$'\n'/}"
    val="${val//\"/\'}"
    printf '%s' "${val}"
}

overlay_dir() {
    local src="$1"
    local dst="$2"
    [ -d "${src}" ] || return 0
    mkdir -p "${dst}"

    local file rel target_dir
    while IFS= read -r -d '' file; do
        rel="${file#"${src}/"}"
        target_dir="${dst}/$(dirname "${rel}")"
        mkdir -p "${target_dir}"
        cp -f "${file}" "${dst}/${rel}"
    done < <(find "${src}" -type f ! -name '.gitkeep' ! -name 'README.md' -print0)
}

overlay_sourcemod_dir() {
    local src="$1"
    local dst="$2"
    [ -d "${src}" ] || return 0
    mkdir -p "${dst}"

    local file rel target_dir
    while IFS= read -r -d '' file; do
        rel="${file#"${src}/"}"
        if [[ "${rel}" == plugins/disabled || "${rel}" == plugins/disabled/* ]]; then
            continue
        fi
        if [[ "${rel}" == plugins/*.smx && "${rel}" != plugins/*/* ]]; then
            continue
        fi
        target_dir="${dst}/$(dirname "${rel}")"
        mkdir -p "${target_dir}"
        cp -f "${file}" "${dst}/${rel}"
    done < <(find "${src}" \( -path "${src}/plugins/disabled" -o -path "${src}/plugins/disabled/*" \) -prune -o -type f ! -name '.gitkeep' ! -name 'README.md' -print0)
}

# 1. Sync .vpk addons from ${MODS_DIR}/addons -> ${GAME_DIR}/addons via symlinks
mkdir -p "${GAME_DIR}/addons"
if [ -d "${GAME_DIR}/addons" ]; then
    while IFS= read -r -d '' link; do
        target="$(readlink "${link}" || true)"
        if [[ "${target}" == "${MODS_DIR}/addons/"* ]]; then
            rm -f "${link}"
        fi
    done < <(find "${GAME_DIR}/addons" -maxdepth 1 -type l -print0)
fi

if [ -d "${MODS_DIR}/addons" ]; then
    shopt -s nullglob
    vpk_count=0
    for vpk in "${MODS_DIR}/addons"/*.vpk; do
        [ -f "${vpk}" ] || continue
        base="$(basename "${vpk}")"
        dst="${GAME_DIR}/addons/${base}"
        if [ -L "${dst}" ]; then
            existing_target="$(readlink "${dst}" || true)"
            if [[ "${existing_target}" != "${MODS_DIR}/addons/"* ]]; then
                log "WARNING: skipping addon ${base}; non-managed symlink exists at ${dst}"
                continue
            fi
        elif [ -e "${dst}" ]; then
            log "WARNING: skipping addon ${base}; destination already exists at ${dst}"
            continue
        fi
        ln -sfn "${vpk}" "${dst}"
        vpk_count=$((vpk_count + 1))
    done
    shopt -u nullglob
    if [ "${vpk_count}" -gt 0 ]; then
        log "Linked ${vpk_count} .vpk addon(s) from ${MODS_DIR}/addons"
    fi
fi

# 2. Sync user .smx plugins via symlinks and overlay remaining SourceMod files
if [ -d "${GAME_DIR}/addons/sourcemod" ]; then
    SM_PLUGINS_DIR="${GAME_DIR}/addons/sourcemod/plugins"
    mkdir -p "${SM_PLUGINS_DIR}"

    while IFS= read -r -d '' link; do
        target="$(readlink "${link}" || true)"
        if [[ "${target}" == "${MODS_DIR}/sourcemod/plugins/"* ]]; then
            rm -f "${link}"
        fi
    done < <(find "${SM_PLUGINS_DIR}" -maxdepth 1 -type l -print0)

    if [ -d "${MODS_DIR}/sourcemod/plugins" ]; then
        shopt -s nullglob
        smx_count=0
        for smx in "${MODS_DIR}/sourcemod/plugins"/*.smx; do
            [ -f "${smx}" ] || continue
            base="$(basename "${smx}")"
            dst="${SM_PLUGINS_DIR}/${base}"
            if [ -L "${dst}" ]; then
                existing_target="$(readlink "${dst}" || true)"
                if [[ "${existing_target}" != "${MODS_DIR}/sourcemod/plugins/"* ]]; then
                    log "WARNING: skipping plugin ${base}; non-managed symlink exists at ${dst}"
                    continue
                fi
            elif [ -e "${dst}" ]; then
                log "WARNING: skipping plugin ${base}; bundled/framework file already exists at ${dst}"
                continue
            fi
            ln -sfn "${smx}" "${dst}"
            smx_count=$((smx_count + 1))
        done
        shopt -u nullglob
        if [ "${smx_count}" -gt 0 ]; then
            log "Linked ${smx_count} .smx plugin(s) from ${MODS_DIR}/sourcemod/plugins"
        fi
    fi

    if [ -d "${MODS_DIR}/sourcemod" ]; then
        overlay_sourcemod_dir "${MODS_DIR}/sourcemod" "${GAME_DIR}/addons/sourcemod"
    fi
fi
# 3. Overlay custom cfg files (${MODS_DIR}/cfg -> ${GAME_DIR}/cfg)
mkdir -p "${GAME_DIR}/cfg"
if [ -d "${MODS_DIR}/cfg" ]; then
    overlay_dir "${MODS_DIR}/cfg" "${GAME_DIR}/cfg"
fi

# 4. Sync primary config files from ${CONFIG_DIR}
if [ -f "${CONFIG_DIR}/server.cfg" ]; then
    cp -f "${CONFIG_DIR}/server.cfg" "${GAME_DIR}/cfg/server.cfg"
fi
if [ -s "${CONFIG_DIR}/host.txt" ]; then
    cp -f "${CONFIG_DIR}/host.txt" "${GAME_DIR}/host.txt"
fi
if [ -s "${CONFIG_DIR}/motd.txt" ]; then
    cp -f "${CONFIG_DIR}/motd.txt" "${GAME_DIR}/motd.txt"
fi

# 5. Sync SourceMod admins_simple.ini and optional SM_ADMINS env var
SM_CONFIGS_DIR="${GAME_DIR}/addons/sourcemod/configs"
if [ -d "${SM_CONFIGS_DIR}" ]; then
    ADMINS_FILE="${SM_CONFIGS_DIR}/admins_simple.ini"
    if [ -f "${CONFIG_DIR}/admins_simple.ini" ]; then
        cp -f "${CONFIG_DIR}/admins_simple.ini" "${ADMINS_FILE}"
    fi
    if [ -n "${SM_ADMINS:-}" ]; then
        touch "${ADMINS_FILE}"
        if [ -s "${ADMINS_FILE}" ] && [ -n "$(tail -c 1 "${ADMINS_FILE}")" ]; then
            printf '\n' >> "${ADMINS_FILE}"
        fi
        # Replace commas with spaces and iterate over SteamIDs
        IFS=' ' read -r -a admin_ids <<< "${SM_ADMINS//,/ }"
        for raw_id in "${admin_ids[@]}"; do
            id="$(sanitize_cvar "${raw_id}")"
            [ -n "${id}" ] || continue
            if ! grep -Ev '^[[:space:]]*//' "${ADMINS_FILE}" | grep -Fq "\"${id}\""; then
                printf '"%s" "99:z"\n' "${id}" >> "${ADMINS_FILE}"
            fi
        done
    fi
fi

# 6. Generate ${GAME_DIR}/cfg/env_overrides.cfg fresh on every boot
ENV_CFG="${GAME_DIR}/cfg/env_overrides.cfg"
{
    printf '// Auto-generated on container start from environment variables.\n'
    [ -n "${HOSTNAME:-}" ]                && printf 'hostname "%s"\n' "$(sanitize_cvar "${HOSTNAME}")"
    [ -n "${RCON_PASSWORD:-}" ]           && printf 'rcon_password "%s"\n' "$(sanitize_cvar "${RCON_PASSWORD}")"
    [ -n "${SV_PASSWORD:-}" ]             && printf 'sv_password "%s"\n' "$(sanitize_cvar "${SV_PASSWORD}")"
    [ -n "${SV_REGION:-}" ]               && printf 'sv_region "%s"\n' "$(sanitize_cvar "${SV_REGION}")"
    [ -n "${SV_STEAMGROUP:-}" ]           && printf 'sv_steamgroup "%s"\n' "$(sanitize_cvar "${SV_STEAMGROUP}")"
    [ -n "${SV_STEAMGROUP_EXCLUSIVE:-}" ] && printf 'sv_steamgroup_exclusive "%s"\n' "$(sanitize_cvar "${SV_STEAMGROUP_EXCLUSIVE}")"
    [ -n "${Z_DIFFICULTY:-}" ]            && printf 'z_difficulty "%s"\n' "$(sanitize_cvar "${Z_DIFFICULTY}")"
    [ -n "${SV_GAMETYPES:-}" ]            && printf 'sv_gametypes "%s"\n' "$(sanitize_cvar "${SV_GAMETYPES}")"
    true
} > "${ENV_CFG}"

# 7. Build srcds_linux argument array safely
ARGS=(
    -game left4dead2
    -strictportbind
    -ip "${BIND_IP:-0.0.0.0}"
    -port "${PORT:-27015}"
    +clientport "${CLIENT_PORT:-27005}"
    -maxplayers "${MAXPLAYERS:-8}"
)

if [ -n "${TICKRATE:-}" ]; then
    ARGS+=(-tickrate "${TICKRATE}")
fi

if [ -n "${GAMEMODE:-}" ]; then
    ARGS+=(+mp_gamemode "${GAMEMODE}")
fi

ARGS+=(+map "${START_MAP:-c2m1_highway}")

case "${SV_LAN:-}" in
    1|[Tt][Rr][Uu][Ee])
        ARGS+=(+sv_lan 1)
        ;;
esac

if [ -n "${EXTRA_ARGS:-}" ]; then
    read -r -a extra_arr <<< "${EXTRA_ARGS}"
    ARGS+=("${extra_arr[@]}")
fi

log "Starting L4D2 server: ${SRCDS_BIN} ${ARGS[*]} $*"
exec "${SRCDS_BIN}" "${ARGS[@]}" "$@"
