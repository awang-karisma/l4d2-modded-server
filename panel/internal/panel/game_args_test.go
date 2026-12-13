package panel

import (
	"reflect"
	"testing"
)

func TestGameArgPlan(t *testing.T) {
	cfg := gameConfigSnapshot{Values: map[string]string{"start_map": "c2m1_highway", "gamemode": "coop", "maxplayers": "8", "extra_args": `-port 27017 -strictportbind +map c1m1_hotel +hostname "My Server" +fixture_empty ""`}}
	plan, err := buildGameArgs(launchConfig{bindIP: "0.0.0.0", port: "27015"}, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Overrides) != 3 {
		t.Fatalf("overrides: %+v", plan.Overrides)
	}
	want := []string{"-game", "left4dead2", "-strictportbind", "-ip", "0.0.0.0", "-port", "27017", "+clientport", "27005", "-maxplayers", "8", "+mp_gamemode", "coop", "+log", "on", "+map", "c1m1_hotel", "+hostname", "My Server", "+fixture_empty", ""}
	if !reflect.DeepEqual(plan.Args, want) {
		t.Fatalf("got %#v", plan.Args)
	}
	for _, raw := range []string{`-port 1 -port 2`, `-port +map`, `"unterminated`, `test | cat`, `trailing\`} {
		cfg.Values["extra_args"] = raw
		if _, err := buildGameArgs(launchConfig{}, cfg, false); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
	for _, raw := range []string{`$HOME`, `$(touch fixture-shell-ran)`, "`echo literal`", `-PORT 123`, `-port=123`} {
		args, err := parseExtraArgs(raw)
		if err != nil || len(args) == 0 {
			t.Fatalf("literal input %q: %q %v", raw, args, err)
		}
	}
	cfg.Values["extra_args"] = `+motdfile custom.txt`
	plan, err = buildGameArgs(launchConfig{}, cfg, true)
	if err != nil || plan.GeneratedMOTD || len(plan.Overrides) != 1 {
		t.Fatalf("custom MOTD: %+v %v", plan, err)
	}
	cfg.Values["extra_args"] = `+motdfile l4d2-panel-motd.txt`
	plan, err = buildGameArgs(launchConfig{}, cfg, true)
	if err != nil || !plan.GeneratedMOTD {
		t.Fatalf("identical MOTD override: %+v %v", plan, err)
	}
	cfg.Values["extra_args"] = `+sv_password 'test password' +fixture_empty ""`
	plan, err = buildGameArgs(launchConfig{}, cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	redacted := redactGameArgs(plan.Args, argvSecrets(plan.Args)...)
	for _, arg := range redacted {
		if arg == "test password" {
			t.Fatal("password visible in preview")
		}
	}
	if !reflect.DeepEqual(plan.Args[len(plan.Args)-4:], []string{"+sv_password", "test password", "+fixture_empty", ""}) {
		t.Fatalf("quoting lost: %#v", plan.Args)
	}
}
