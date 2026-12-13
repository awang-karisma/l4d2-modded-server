package panel

import (
	"errors"
	"net/http"
)

func (p *panel) configAction(pull bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct{}
		if !decodeBody(w, r, &body) {
			return
		}
		_, child := p.game.status()
		if child == nil {
			writeError(w, 409, "game server is offline")
			return
		}
		b := child.bridge
		b.op.Lock()
		defer b.op.Unlock()
		before, err := resolveGameConfig(r.Context(), p.stats.db, nil)
		if err == nil && pull {
			result := map[string]*string{}
			for _, entry := range gameConfigRegistry {
				if !entry.runtime || entry.key == "sv_password" {
					continue
				}
				value, e := p.game.configCommand(child, "get", entry.key, "")
				if e != nil {
					err = e
					break
				}
				if !validConfigValue(value) {
					err = errors.New("invalid bridge readback")
					break
				}
				result[entry.key] = &value
			}
			if err == nil {
				p.game.mu.Lock()
				if p.game.child != child || p.game.state != "running" {
					err = errNotRunning
				} else {
					var txErr error
					tx, txErr := p.stats.db.BeginTx(r.Context(), nil)
					if txErr != nil {
						err = txErr
					} else {
						current, e := resolveGameConfig(r.Context(), tx, nil)
						if e == nil {
							for key := range result {
								if before.Values[key] != current.Values[key] || before.Sources[key] != current.Sources[key] {
									e = errors.New("configuration changed during pull")
									break
								}
							}
						}
						if e == nil {
							e = applyGameConfigPatch(r.Context(), tx, result)
						}
						if e == nil {
							current, e = resolveGameConfig(r.Context(), tx, nil)
							if e == nil && len(current.Issues) > 0 {
								e = errors.New("invalid game configuration")
							}
						}
						if e == nil {
							e = tx.Commit()
						} else {
							_ = tx.Rollback()
						}
						err = e
					}
				}
				p.game.mu.Unlock()
				if err == nil {
					b.mu.Lock()
					if b.live == nil {
						b.live = map[string]string{}
					}
					for key, value := range result {
						b.live[key] = *value
					}
					b.mu.Unlock()
				}
			}
		} else if err == nil {
			err = p.game.pushValues(child, runtimeConfigValues(before))
		}
		b.mu.Lock()
		if err != nil {
			b.lastError = err.Error()
		} else {
			b.lastError = ""
		}
		b.mu.Unlock()
		if err != nil {
			writeError(w, 409, err.Error())
			return
		}
		p.gameConfigGet(w, r)
	}
}
