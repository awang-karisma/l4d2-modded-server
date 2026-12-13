package panel

import (
	"context"
	"database/sql"
	"testing"
)

func completeGameSetup(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec(`INSERT OR IGNORE INTO game_setup(id) VALUES(1)`); err != nil {
		t.Fatal(err)
	}
}
func setGameOverrides(t *testing.T, db *sql.DB, values map[string]string) {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	patch := map[string]*string{}
	for key, value := range values {
		v := value
		patch[key] = &v
	}
	if err = applyGameConfigPatch(context.Background(), tx, patch); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
