ARG L4D2_TAG=latest

FROM node:22-bookworm AS frontend-builder

WORKDIR /src/panel/frontend
RUN corepack enable && corepack prepare pnpm@12.23.0 --activate
COPY panel/frontend/package.json panel/frontend/pnpm-lock.yaml panel/frontend/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY panel/frontend/ ./
RUN pnpm build

FROM golang:1.25-bookworm AS panel-builder

WORKDIR /src/panel
COPY panel/go.mod panel/go.sum ./
RUN go mod download
COPY panel/ ./
COPY --from=frontend-builder /src/panel/internal/panel/web/dist ./internal/panel/web/dist
RUN CGO_ENABLED=0 go build -o /out/l4d2-panel ./cmd/l4d2-panel

FROM sourceservers/left4dead2:${L4D2_TAG}

ARG INSTALL_METAMOD=true
ARG INSTALL_SOURCEMOD=true
ARG MMS_BRANCH=1.12
ARG SM_BRANCH=1.12
ARG MMS_URL=""
ARG SM_URL=""
ARG L4D2_UID=1000
ARG L4D2_GID=1000

SHELL ["/bin/bash", "-euo", "pipefail", "-c"]

# Install Metamod:Source and SourceMod into /server/left4dead2
RUN if [ "${INSTALL_SOURCEMOD}" = "true" ] && [ "${INSTALL_METAMOD}" != "true" ]; then \
        echo "ERROR: INSTALL_SOURCEMOD=true requires INSTALL_METAMOD=true (SourceMod depends on Metamod:Source)." >&2; \
        exit 1; \
    fi; \
    if [ "${INSTALL_METAMOD}" = "true" ]; then \
        if [ -n "${MMS_URL}" ]; then \
            mms_url="${MMS_URL}"; \
        else \
            mms_file="$(curl -fsSL "https://mms.alliedmods.net/mmsdrop/${MMS_BRANCH}/mmsource-latest-linux")"; \
            mms_url="https://mms.alliedmods.net/mmsdrop/${MMS_BRANCH}/${mms_file}"; \
        fi; \
        echo "Installing Metamod:Source from ${mms_url}"; \
        curl -fsSL "${mms_url}" | tar -xzf - -C /server/left4dead2; \
    fi; \
    if [ "${INSTALL_SOURCEMOD}" = "true" ]; then \
        if [ -n "${SM_URL}" ]; then \
            sm_url="${SM_URL}"; \
        else \
            sm_file="$(curl -fsSL "https://sm.alliedmods.net/smdrop/${SM_BRANCH}/sourcemod-latest-linux")"; \
            sm_url="https://sm.alliedmods.net/smdrop/${SM_BRANCH}/${sm_file}"; \
        fi; \
        echo "Installing SourceMod from ${sm_url}"; \
        curl -fsSL "${sm_url}" | tar -xzf - -C /server/left4dead2; \
    fi

# Compile the bundled panel bridge and standalone menu plugin.
COPY plugins/l4d2_panel_bridge.sp plugins/l4d2_panel_menus.sp /tmp/
COPY mods/sourcemod/configs/panel_menus/rescue.txt /tmp/panel-rescue.txt
RUN if [ "${INSTALL_SOURCEMOD}" = "true" ] && [ -d /server/left4dead2/addons/sourcemod/scripting ]; then \
        spcomp_bin=""; \
        if [ -x /server/left4dead2/addons/sourcemod/scripting/spcomp64 ]; then \
            spcomp_bin="/server/left4dead2/addons/sourcemod/scripting/spcomp64"; \
        elif [ -x /server/left4dead2/addons/sourcemod/scripting/spcomp ]; then \
            spcomp_bin="/server/left4dead2/addons/sourcemod/scripting/spcomp"; \
        else \
            echo "ERROR: SourceMod compiler (spcomp/spcomp64) not found." >&2; \
            exit 1; \
        fi; \
        for plugin in l4d2_panel_bridge l4d2_panel_menus; do \
            "${spcomp_bin}" \
                -i /server/left4dead2/addons/sourcemod/scripting/include \
                -o "/server/left4dead2/addons/sourcemod/plugins/${plugin}.smx" \
                "/tmp/${plugin}.sp"; \
        done; \
        install -Dm644 /tmp/panel-rescue.txt /server/left4dead2/addons/sourcemod/configs/panel_menus/rescue.txt; \
    fi; \
    rm -f /tmp/l4d2_panel_bridge.sp /tmp/l4d2_panel_menus.sp /tmp/panel-rescue.txt

# Provision non-root l4d2 user/group with configurable UID/GID (reusing/renaming existing
# Ubuntu UID/GID 1000 safely), mirror Steam SDK symlinks, and chown writable directories.
RUN if ! [[ "${L4D2_UID}" =~ ^[0-9]+$ ]] || ! [[ "${L4D2_GID}" =~ ^[0-9]+$ ]] || [ "${L4D2_UID}" -eq 0 ] || [ "${L4D2_GID}" -eq 0 ]; then \
        echo "ERROR: L4D2_UID and L4D2_GID must be non-zero numeric IDs." >&2; \
        exit 1; \
    fi; \
    existing_group="$(getent group "${L4D2_GID}" | cut -d: -f1 || true)"; \
    if [ -n "${existing_group}" ]; then \
        if [ "${existing_group}" != "l4d2" ]; then \
            groupmod -n l4d2 "${existing_group}"; \
        fi; \
    elif getent group l4d2 >/dev/null 2>&1; then \
        groupmod -g "${L4D2_GID}" l4d2; \
    else \
        groupadd -g "${L4D2_GID}" l4d2; \
    fi; \
    existing_user="$(getent passwd "${L4D2_UID}" | cut -d: -f1 || true)"; \
    if [ -n "${existing_user}" ]; then \
        if [ "${existing_user}" != "l4d2" ]; then \
            old_home="$(getent passwd "${existing_user}" | cut -d: -f6 || true)"; \
            if [ -n "${old_home}" ] && [ -d "${old_home}" ] && [ "${old_home}" != "/home/l4d2" ] && [ ! -e /home/l4d2 ]; then \
                usermod -l l4d2 -g "${L4D2_GID}" -d /home/l4d2 -m -s /bin/bash "${existing_user}"; \
            else \
                usermod -l l4d2 -g "${L4D2_GID}" -d /home/l4d2 -s /bin/bash "${existing_user}"; \
            fi; \
        else \
            usermod -g "${L4D2_GID}" -d /home/l4d2 -s /bin/bash l4d2; \
        fi; \
    elif id l4d2 >/dev/null 2>&1; then \
        usermod -u "${L4D2_UID}" -g "${L4D2_GID}" -d /home/l4d2 -s /bin/bash l4d2; \
    else \
        useradd -m -u "${L4D2_UID}" -g "${L4D2_GID}" -s /bin/bash l4d2; \
    fi; \
    mkdir -p \
        /home/l4d2/.steam/sdk32 \
        /home/l4d2/.steam/sdk64 \
        /data \
        /server/left4dead2/addons \
        /server/left4dead2/cfg \
        /server/left4dead2/logs \
        /server/left4dead2/ems \
        /server/left4dead2/downloads \
        /tmp/dumps \
        /mods/addons \
        /mods/sourcemod \
        /mods/cfg \
        /config \
    && ln -sfn /steamcmd/linux32/steamclient.so /home/l4d2/.steam/sdk32/steamclient.so \
    && ln -sfn /steamcmd/linux64/steamclient.so /home/l4d2/.steam/sdk64/steamclient.so \
    && chown l4d2:l4d2 /server/left4dead2 \
    && chown -R l4d2:l4d2 \
        /home/l4d2 \
        /data \
        /mods \
        /server/left4dead2/addons \
        /server/left4dead2/cfg \
        /server/left4dead2/logs \
        /server/left4dead2/ems \
        /server/left4dead2/downloads \
        /tmp/dumps \
    && for f in /server/left4dead2/host.txt /server/left4dead2/motd.txt; do \
        if [ -e "$f" ]; then chown l4d2:l4d2 "$f"; fi; \
    done

COPY --from=panel-builder /out/l4d2-panel /usr/local/bin/l4d2-panel
RUN chmod 0755 /usr/local/bin/l4d2-panel

EXPOSE 27015/udp 27015/tcp 8080/tcp

ENV HOME=/home/l4d2
USER l4d2
WORKDIR /server

ENTRYPOINT ["/usr/local/bin/l4d2-panel"]
CMD []
