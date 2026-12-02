package panel

import "context"

type gameSession struct {
	ID           int64
	MapName      string
	Campaign     string
	StartedAt    int64
	EndedAt      int64
	LastActivity int64
	Active       bool
	PlayerCount  int
}

func (s *statsStore) gameSessions(ctx context.Context, limit, offset int) ([]gameSession, error) {
	activeID := s.activeGameID()
	rows, err := s.db.QueryContext(ctx, `SELECT gs.id, gs.map_name, COALESCE(c.name, ''), gs.started_at, COALESCE(gs.ended_at, 0),
		COALESCE((SELECT MAX(ps.ended_at) FROM player_sessions ps WHERE ps.game_session_id = gs.id), 0),
		(SELECT COUNT(*) FROM player_sessions ps WHERE ps.game_session_id = gs.id)
		FROM game_sessions gs
		LEFT JOIN campaign_maps cm ON cm.id = gs.map_id
		LEFT JOIN campaigns c ON c.id = cm.campaign_id
		WHERE EXISTS (SELECT 1 FROM player_sessions ps WHERE ps.game_session_id = gs.id)
		ORDER BY gs.started_at DESC, gs.id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sessions := make([]gameSession, 0)
	for rows.Next() {
		var session gameSession
		if err := rows.Scan(&session.ID, &session.MapName, &session.Campaign, &session.StartedAt, &session.EndedAt, &session.LastActivity, &session.PlayerCount); err != nil {
			return nil, err
		}
		session.Active = activeID != 0 && session.ID == activeID && session.EndedAt == 0
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}

func (s *statsStore) gameSessionDetails(ctx context.Context, id int64) (gameSession, []rankedPlayer, error) {
	var session gameSession
	err := s.db.QueryRowContext(ctx, `SELECT gs.id, gs.map_name, COALESCE(c.name, ''), gs.started_at, COALESCE(gs.ended_at, 0),
		COALESCE((SELECT MAX(ps.ended_at) FROM player_sessions ps WHERE ps.game_session_id = gs.id), 0)
		FROM game_sessions gs
		LEFT JOIN campaign_maps cm ON cm.id = gs.map_id
		LEFT JOIN campaigns c ON c.id = cm.campaign_id
		WHERE gs.id = ? AND EXISTS (SELECT 1 FROM player_sessions ps WHERE ps.game_session_id = gs.id)`, id).
		Scan(&session.ID, &session.MapName, &session.Campaign, &session.StartedAt, &session.EndedAt, &session.LastActivity)
	if err != nil {
		return gameSession{}, nil, err
	}
	activeID := s.activeGameID()
	session.Active = activeID != 0 && session.ID == activeID && session.EndedAt == 0
	rows, err := s.db.QueryContext(ctx, `SELECT steam_id, COALESCE(NULLIF(name, ''), CAST(steam_id AS TEXT)),
		points, common_kills, special_kills, headshots, revives, finales,
		smoker_kills, boomer_kills, hunter_kills, spitter_kills, jockey_kills, charger_kills, tank_kills, witch_kills,
		medkits, pills, adrenaline, defibs, incaps, deaths, ff_damage
		FROM player_sessions WHERE game_session_id = ? ORDER BY points DESC, steam_id ASC`, id)
	if err != nil {
		return gameSession{}, nil, err
	}
	defer rows.Close()
	players, err := scanRankedPlayers(rows)
	if err != nil {
		return gameSession{}, nil, err
	}
	session.PlayerCount = len(players)
	return session, players, nil
}
