package panel

import (
	"context"
	"path/filepath"
	"testing"
)

func TestGameConfigResolution(t *testing.T) {
	t.Setenv("L4D2_HOSTNAME", "Environment")
	t.Setenv("L4D2_HOSTNAME_FORWARDED", "1")
	s, err := openStats(filepath.Join(t.TempDir(), "stats.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	ctx := context.Background()
	cfg, err := resolveGameConfig(ctx, s.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Values["hostname"] != "Environment" || cfg.Sources["hostname"] != "environment" || cfg.Values["start_map"] != "c2m1_highway" {
		t.Fatalf("unexpected resolution: %+v", cfg)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	value := ""
	if err := applyGameConfigPatch(ctx, tx, map[string]*string{"hostname": &value}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cfg, err = resolveGameConfig(ctx, s.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Values["hostname"] != "" || cfg.Sources["hostname"] != "database" {
		t.Fatalf("empty override lost: %+v", cfg)
	}
	cfg, err = resolveGameConfig(ctx, s.db, map[string]*string{"hostname": nil})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Values["hostname"] != "Environment" || cfg.Sources["hostname"] != "environment" {
		t.Fatalf("reset preview: %+v", cfg)
	}
}
