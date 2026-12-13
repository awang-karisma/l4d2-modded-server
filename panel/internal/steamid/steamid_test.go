package steamid

import "testing"

func TestParse(t *testing.T) {
	valid := []struct {
		in      string
		steam2  string
		steam64 string
	}{
		{"76561197960265729", "STEAM_1:1:0", "76561197960265729"},
		{" 76561197960265750 ", "STEAM_1:0:11", "76561197960265750"},
		{"STEAM_0:0:11", "STEAM_1:0:11", "76561197960265750"},
		{"STEAM_1:0:11", "STEAM_1:0:11", "76561197960265750"},
		{"STEAM_0:1:0", "STEAM_1:1:0", "76561197960265729"},
		{"[U:1:22]", "STEAM_1:0:11", "76561197960265750"},
		{"U:1:22", "STEAM_1:0:11", "76561197960265750"},
		{"[U:1:4294967295]", "STEAM_1:1:2147483647", "76561202255233023"},
		{"STEAM_1:1:2147483647", "STEAM_1:1:2147483647", "76561202255233023"},
		{"76561202255233023", "STEAM_1:1:2147483647", "76561202255233023"},
	}
	for _, tc := range valid {
		s2, s64, ok := Parse(tc.in)
		if !ok || s2 != tc.steam2 || s64 != tc.steam64 {
			t.Fatalf("Parse(%q) = (%q, %q, %v), want (%q, %q, true)", tc.in, s2, s64, ok, tc.steam2, tc.steam64)
		}
	}

	invalid := []string{
		"",
		"   ",
		"0",
		"BOT",
		"Ada",
		`"STEAM_1:0:11"`,
		"STEAM_1:0:11\n",
		"STEAM_1:0:0",
		"STEAM_0:0:0",
		"STEAM_2:0:11",
		"STEAM_1:2:11",
		"STEAM_1:0:2147483648",
		"[U:1:0]",
		"U:1:0",
		"[U:1:22",
		"U:1:22]",
		"U:1:4294967296",
		"76561197960265728",
		"76561202255233024",
		"7656119796026575",
	}
	for _, raw := range invalid {
		if s2, s64, ok := Parse(raw); ok {
			t.Fatalf("Parse(%q) unexpectedly succeeded: (%q, %q)", raw, s2, s64)
		}
	}
}
