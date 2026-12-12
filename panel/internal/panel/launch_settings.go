package panel

import (
	"log"
	"net/http"
)

type launchArgsResponse struct {
	ExtraArgs string `json:"extra_args"`
}

func (p *panel) launchArgsGet(w http.ResponseWriter, r *http.Request) {
	if p.stats == nil {
		writeError(w, http.StatusServiceUnavailable, "launch settings unavailable")
		return
	}
	var settings launchArgsResponse
	if err := p.stats.db.QueryRowContext(r.Context(), `SELECT extra_args FROM launch_settings WHERE id=1`).Scan(&settings.ExtraArgs); err != nil {
		log.Printf("load launch arguments: %v", err)
		writeError(w, http.StatusInternalServerError, "could not read launch settings")
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (p *panel) launchArgsSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ExtraArgs *string `json:"extra_args"`
	}
	if !decodeBody(w, r, &body) {
		return
	}
	if body.ExtraArgs == nil {
		writeError(w, http.StatusBadRequest, "extra_args must be a string")
		return
	}
	if p.stats == nil {
		writeError(w, http.StatusServiceUnavailable, "launch settings unavailable")
		return
	}
	if !p.acquire(r.Context()) {
		return
	}
	defer p.release()
	var previous string
	if err := p.stats.db.QueryRowContext(r.Context(), `SELECT extra_args FROM launch_settings WHERE id=1`).Scan(&previous); err != nil {
		log.Printf("load launch arguments: %v", err)
		writeError(w, http.StatusInternalServerError, "could not read launch settings")
		return
	}
	if _, err := p.stats.db.ExecContext(r.Context(), `UPDATE launch_settings SET extra_args=? WHERE id=1`, *body.ExtraArgs); err != nil {
		log.Printf("save launch arguments: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save launch settings")
		return
	}
	if previous != *body.ExtraArgs && p.game != nil {
		status, _ := p.game.status()
		if status.State == "running" {
			p.pending = true
			p.game.broadcastMods()
		}
	}
	writeJSON(w, http.StatusOK, launchArgsResponse{ExtraArgs: *body.ExtraArgs})
}
