package panel

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
)

type gameLaunchResponse struct {
	Binary          string               `json:"binary"`
	NextArgv        []string             `json:"next_argv"`
	RunningArgv     []string             `json:"running_argv"`
	Overrides       []managedArgOverride `json:"overrides"`
	RestartRequired bool                 `json:"restart_required"`
}
type gameConfigResponse struct {
	gameConfigSnapshot
	Live            map[string]string  `json:"live"`
	Bridge          string             `json:"bridge"`
	Error           string             `json:"error"`
	PasswordApplied bool               `json:"password_applied"`
	Launch          gameLaunchResponse `json:"launch"`
}

func redactGameArgs(args []string, secrets ...string) []string {
	if args == nil {
		return nil
	}
	out := make([]string, len(args))
	maskNext := false
	for i, arg := range args {
		if maskNext {
			out[i] = "[redacted]"
			maskNext = false
			continue
		}
		lower := strings.ToLower(arg)
		if lower == "+rcon_password" || lower == "+sv_password" {
			out[i] = arg
			maskNext = true
			continue
		}
		if j := strings.IndexByte(arg, '='); j >= 0 && (strings.EqualFold(arg[:j], "+rcon_password") || strings.EqualFold(arg[:j], "+sv_password")) {
			arg = arg[:j+1] + "[redacted]"
		}
		for _, secret := range secrets {
			if secret != "" {
				arg = strings.ReplaceAll(arg, secret, "[redacted]")
			}
		}
		out[i] = arg
	}
	return out
}

func argvSecrets(args []string) []string {
	var secrets []string
	for i, arg := range args {
		lower := strings.ToLower(arg)
		if (lower == "+sv_password" || lower == "+rcon_password") && i+1 < len(args) {
			secrets = append(secrets, args[i+1])
		}
		if j := strings.IndexByte(arg, '='); j >= 0 && (strings.EqualFold(arg[:j], "+sv_password") || strings.EqualFold(arg[:j], "+rcon_password")) {
			secrets = append(secrets, arg[j+1:])
		}
	}
	return secrets
}
func (p *panel) gameConfigResponse(ctx context.Context, cfg gameConfigSnapshot) (gameConfigResponse, error) {
	settings, err := loadPublicSettingsFrom(ctx, p.stats.db)
	if err != nil {
		return gameConfigResponse{}, err
	}
	plan, planErr := buildGameArgs(p.game.launch, cfg, settings.Enabled)
	if planErr != nil && len(cfg.Issues) == 0 {
		cfg.Issues["extra_args"] = "invalid managed argument override or launch settings"
	}
	var rawRunning []string
	var child *gameProcess
	p.game.mu.Lock()
	child = p.game.child
	if child != nil && child.cmd != nil {
		rawRunning = append([]string{}, child.cmd.Args[1:]...)
	}
	p.game.mu.Unlock()
	bridge, message, live := p.bridgeStatus()
	passwordApplied := false
	if child != nil {
		child.bridge.mu.Lock()
		passwordApplied = child.bridge.passwordApplied && child.bridge.passwordValue == cfg.Values["sv_password"]
		child.bridge.mu.Unlock()
	}
	secrets := []string{p.game.rconPassword, cfg.Values["sv_password"]}
	secrets = append(secrets, argvSecrets(plan.Args)...)
	secrets = append(secrets, argvSecrets(rawRunning)...)
	launch := gameLaunchResponse{Binary: p.game.launch.binary, Overrides: []managedArgOverride{}}
	if planErr == nil {
		launch.NextArgv = redactGameArgs(plan.Args, secrets...)
		launch.RestartRequired = rawRunning != nil && !slices.Equal(plan.Args, rawRunning)
		for _, o := range plan.Overrides {
			o.Generated = redactGameArgs(o.Generated, secrets...)
			o.Effective = redactGameArgs(o.Effective, secrets...)
			launch.Overrides = append(launch.Overrides, o)
		}
	}
	launch.RunningArgv = redactGameArgs(rawRunning, secrets...)
	if child != nil {
		for i, value := range launch.NextArgv {
			launch.NextArgv[i] = child.redactSecrets(value)
		}
		for i, value := range launch.RunningArgv {
			launch.RunningArgv[i] = child.redactSecrets(value)
		}
		for i := range launch.Overrides {
			for j, value := range launch.Overrides[i].Generated {
				launch.Overrides[i].Generated[j] = child.redactSecrets(value)
			}
			for j, value := range launch.Overrides[i].Effective {
				launch.Overrides[i].Effective[j] = child.redactSecrets(value)
			}
		}
	}
	return gameConfigResponse{gameConfigSnapshot: cfg, Live: live, Bridge: bridge, Error: message, PasswordApplied: passwordApplied, Launch: launch}, nil
}
func (p *panel) gameConfigGet(w http.ResponseWriter, r *http.Request) {
	cfg, err := resolveGameConfig(r.Context(), p.stats.db, nil)
	if err != nil {
		writeError(w, 500, "could not load configuration")
		return
	}
	response, err := p.gameConfigResponse(r.Context(), cfg)
	if err != nil {
		writeError(w, 500, "could not load configuration")
		return
	}
	writeJSON(w, 200, response)
}

type strictConfigBool bool

func (b *strictConfigBool) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "true":
		*b = true
	case "false":
		*b = false
	default:
		return errors.New("expected boolean")
	}
	return nil
}

type gameConfigRequest struct {
	Values  map[string]*string `json:"values"`
	Confirm strictConfigBool   `json:"confirm_managed_overrides"`
	Start   strictConfigBool   `json:"start"`
}

func (p *panel) gameConfigPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Values map[string]*string `json:"values"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.Values == nil {
		writeError(w, 400, "values required")
		return
	}
	cfg, err := resolveGameConfig(r.Context(), p.stats.db, body.Values)
	if errors.Is(err, errInvalidConfigKey) {
		writeError(w, 400, "invalid configuration name")
		return
	}
	if err != nil {
		writeError(w, 500, "could not load configuration")
		return
	}
	response, err := p.gameConfigResponse(r.Context(), cfg)
	if err != nil {
		writeError(w, 500, "could not load configuration")
		return
	}
	writeJSON(w, 200, response)
}
func (p *panel) setupGet(w http.ResponseWriter, r *http.Request) {
	complete, err := gameSetupComplete(r.Context(), p.stats.db)
	if err != nil {
		writeError(w, 500, "could not check game setup")
		return
	}
	writeJSON(w, 200, struct {
		Complete bool `json:"complete"`
	}{complete})
}
func (p *panel) gameConfigCommit(w http.ResponseWriter, r *http.Request, setup bool) {
	var body gameConfigRequest
	if setup {
		if !decodeBody(w, r, &body) {
			return
		}
	} else {
		var configBody struct {
			Values  map[string]*string `json:"values"`
			Confirm strictConfigBool   `json:"confirm_managed_overrides"`
		}
		if !decodeBody(w, r, &configBody) {
			return
		}
		body.Values, body.Confirm = configBody.Values, configBody.Confirm
	}
	if body.Values == nil {
		writeError(w, 400, "values required")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	tx, err := p.stats.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeError(w, 500, "could not save configuration")
		return
	}
	defer tx.Rollback()
	complete, err := gameSetupComplete(r.Context(), tx)
	if err != nil {
		writeError(w, 500, "could not check game setup")
		return
	}
	if setup && complete {
		writeError(w, 409, "game setup already complete")
		return
	}
	if !setup && !complete {
		writeError(w, 409, errSetupRequired.Error())
		return
	}
	before, err := resolveGameConfig(r.Context(), tx, nil)
	if err != nil {
		writeError(w, 500, "could not load configuration")
		return
	}
	if err = applyGameConfigPatch(r.Context(), tx, body.Values); errors.Is(err, errInvalidConfigKey) {
		writeError(w, 400, "invalid configuration name")
		return
	}
	if err != nil {
		writeError(w, 500, "could not save configuration")
		return
	}
	cfg, err := resolveGameConfig(r.Context(), tx, nil)
	if err != nil {
		writeError(w, 500, "could not load configuration")
		return
	}
	settings, err := loadPublicSettingsFrom(r.Context(), tx)
	if err != nil {
		writeError(w, 500, "could not load public settings")
		return
	}
	plan, planErr := buildGameArgs(p.game.launch, cfg, settings.Enabled)
	if planErr != nil && len(cfg.Issues) == 0 {
		cfg.Issues["extra_args"] = "invalid managed argument override"
	}
	if len(cfg.Issues) > 0 {
		writeJSON(w, 400, struct {
			Error  string            `json:"error"`
			Issues map[string]string `json:"issues"`
		}{"invalid game configuration", cfg.Issues})
		return
	}
	launchChanged := false
	for key := range body.Values {
		if e, ok := gameEntry(key); ok && !e.runtime {
			launchChanged = true
		}
	}
	if (setup || launchChanged) && len(plan.Overrides) > 0 && !bool(body.Confirm) {
		writeError(w, 409, "confirm managed launch argument overrides")
		return
	}
	if setup {
		if _, err = tx.ExecContext(r.Context(), `INSERT INTO game_setup(id) VALUES(1)`); err != nil {
			writeError(w, 500, "could not save game setup")
			return
		}
	}
	if err = tx.Commit(); err != nil {
		writeError(w, 500, "could not save configuration")
		return
	}
	changed := map[string]bool{}
	for _, entry := range gameConfigRegistry {
		if entry.runtime && before.Values[entry.key] != cfg.Values[entry.key] {
			changed[entry.key] = true
		}
	}
	p.game.queueConfig(changed)
	if setup {
		started := false
		startError := ""
		if body.Start {
			if err := p.start(); err != nil {
				startError = err.Error()
			} else {
				started = true
			}
		}
		writeJSON(w, 200, struct {
			Complete   bool   `json:"complete"`
			Started    bool   `json:"started"`
			StartError string `json:"start_error"`
		}{true, started, startError})
		return
	}
	response, err := p.gameConfigResponse(r.Context(), cfg)
	if err != nil {
		writeError(w, 500, "could not load configuration")
		return
	}
	writeJSON(w, 200, response)
}
func (p *panel) setupSave(w http.ResponseWriter, r *http.Request) { p.gameConfigCommit(w, r, true) }
func (p *panel) gameConfigSave(w http.ResponseWriter, r *http.Request) {
	p.gameConfigCommit(w, r, false)
}
