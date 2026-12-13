package panel

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
)

type launchConfig struct {
	serverDir, gameDir, modsDir, configDir, binary string
	bindIP, port                                   string
}

func readLaunchConfig() (launchConfig, error) {
	c := launchConfig{
		serverDir: env("SERVER_DIR", "/server"),
		modsDir:   env("MODS_DIR", "/mods"),
		configDir: env("CONFIG_DIR", "/config"),
		bindIP:    env("BIND_IP", "0.0.0.0"),
		port:      env("PORT", "27015"),
	}
	c.gameDir = env("GAME_DIR", filepath.Join(c.serverDir, "left4dead2"))
	c.binary = env("SRCDS_BIN", filepath.Join(c.serverDir, "srcds_linux"))
	for _, path := range []*string{&c.serverDir, &c.gameDir, &c.modsDir, &c.configDir, &c.binary} {
		absolute, err := filepath.Abs(*path)
		if err != nil {
			return launchConfig{}, err
		}
		*path = absolute
	}
	return c, nil
}

func (c launchConfig) rconTarget() string {
	host := c.bindIP
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	} else if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = "::1"
	}
	return net.JoinHostPort(host, c.port)
}

func (c launchConfig) args(extraArgs string) []string {
	args := []string{
		"-game", "left4dead2", "-strictportbind",
		"-ip", c.bindIP, "-port", c.port,
		"+clientport", env("CLIENT_PORT", "27005"),
		"-maxplayers", env("MAXPLAYERS", "8"),
	}
	if mode := os.Getenv("TICKRATE"); mode != "" {
		args = append(args, "-tickrate", mode)
	}
	if mode := os.Getenv("GAMEMODE"); mode != "" {
		args = append(args, "+mp_gamemode", mode)
	}
	args = append(args, "+log", "on")
	args = append(args, "+map", env("START_MAP", "c2m1_highway"))
	if lan := os.Getenv("SV_LAN"); lan == "1" || strings.EqualFold(lan, "true") {
		args = append(args, "+sv_lan", "1")
	}
	return append(args, strings.Fields(extraArgs)...)
}

func (c launchConfig) prepare(logs *logRing) error {
	return c.prepareWithState(logs, nil, nil)
}

func (c launchConfig) prepareWithAdmins(logs *logRing, panelAdmins []panelAdmin) error {
	return c.prepareWithState(logs, panelAdmins, nil)
}

func (c launchConfig) prepareWithState(logs *logRing, panelAdmins []panelAdmin, pluginConfigs []pluginConfigOverride) error {
	mods, err := optionalRoot(c.modsDir)
	if err != nil {
		return fmt.Errorf("open mods directory: %w", err)
	}
	if mods != nil {
		defer mods.Close()
	}
	config, err := optionalRoot(c.configDir)
	if err != nil {
		return fmt.Errorf("open config directory: %w", err)
	}
	if config != nil {
		defer config.Close()
	}
	legacy, err := optionalRegular(config, "server.cfg")
	if err != nil {
		return fmt.Errorf("check legacy server.cfg: %w", err)
	}
	if legacy != nil {
		if mods == nil {
			if err := os.MkdirAll(c.modsDir, 0755); err != nil {
				return fmt.Errorf("create mods directory for server.cfg migration: %w", err)
			}
			mods, err = os.OpenRoot(c.modsDir)
			if err != nil {
				return fmt.Errorf("open mods directory for server.cfg migration: %w", err)
			}
			defer mods.Close()
		}
		if err := migrateServerConfig(config, mods, legacy.Mode().Perm(), logs); err != nil {
			return fmt.Errorf("migrate config/server.cfg to mods/cfg/server.cfg: %w", err)
		}
	}
	if err := os.MkdirAll(c.gameDir, 0755); err != nil {
		return fmt.Errorf("create game directory: %w", err)
	}
	game, err := os.OpenRoot(c.gameDir)
	if err != nil {
		return fmt.Errorf("open game directory: %w", err)
	}
	defer game.Close()
	if err := syncModLinks(game, mods, c.modsDir, modSpecs[0], logs); err != nil {
		return fmt.Errorf("sync add-ons: %w", err)
	}
	if err := syncNativeAddons(game, mods, c.modsDir, logs); err != nil {
		return fmt.Errorf("sync native addons: %w", err)
	}
	const sourceMod = "addons/sourcemod"
	hasFramework, err := optionalDir(game, sourceMod)
	if err != nil {
		return fmt.Errorf("check SourceMod installation: %w", err)
	}
	if hasFramework {
		if err := syncModLinks(game, mods, c.modsDir, modSpecs[1], logs); err != nil {
			return fmt.Errorf("sync SourceMod plugins: %w", err)
		}
		if err := overlay(mods, "sourcemod", game, sourceMod, true); err != nil {
			return fmt.Errorf("overlay SourceMod files: %w", err)
		}
	}
	if err := game.MkdirAll("cfg", 0755); err != nil {
		return fmt.Errorf("create game cfg directory: %w", err)
	}
	if err := overlay(mods, "cfg", game, "cfg", false); err != nil {
		return fmt.Errorf("overlay game cfg files: %w", err)
	}
	for _, item := range []struct {
		name, target string
		nonEmpty     bool
	}{
		{"host.txt", "host.txt", true},
		{"motd.txt", "motd.txt", true},
	} {
		if err := syncPrimary(config, item.name, game, item.target, item.nonEmpty); err != nil {
			return fmt.Errorf("sync %s: %w", item.name, err)
		}
	}
	if hasFramework {
		if err := syncAdmins(config, game, sourceMod+"/configs", panelAdmins...); err != nil {
			return fmt.Errorf("sync SourceMod admins: %w", err)
		}
	}
	if err := syncPluginConfigs(game, hasFramework, pluginConfigs); err != nil {
		return fmt.Errorf("sync plugin configs: %w", err)
	}
	return nil
}

func migrateServerConfig(config, mods *os.Root, mode fs.FileMode, logs *logRing) error {
	if err := mods.MkdirAll("cfg", 0755); err != nil {
		return err
	}
	file, err := mods.OpenFile("cfg/server.cfg", os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if errors.Is(err, fs.ErrExist) {
		info, statErr := mods.Lstat("cfg/server.cfg")
		if statErr != nil {
			return statErr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing non-regular mods/cfg/server.cfg; legacy config/server.cfg is unchanged")
		}
		logs.add("[panel] Legacy config/server.cfg is retained but mods/cfg/server.cfg takes precedence; reconcile them if needed.")
		return nil
	}
	if err != nil {
		return err
	}
	source, err := config.Open("server.cfg")
	if err != nil {
		file.Close()
		mods.Remove("cfg/server.cfg")
		return err
	}
	_, copyErr := io.Copy(file, source)
	err = errors.Join(copyErr, source.Close(), file.Close())
	if err != nil {
		mods.Remove("cfg/server.cfg")
		return err
	}
	logs.add("[panel] Migrated config/server.cfg to mods/cfg/server.cfg; the legacy file is retained but no longer used.")
	return nil
}

func optionalRoot(path string) (*os.Root, error) {
	root, err := os.OpenRoot(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return root, err
}

func optionalDir(root *os.Root, path string) (bool, error) {
	if root == nil {
		return false, nil
	}
	info, err := root.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s is not a directory", path)
	}
	return true, nil
}
