package panel

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/mattn/go-shellwords"
)

var errInvalidExtraArgs = errors.New("invalid extra arguments")

type managedArgOverride struct {
	Flag      string   `json:"flag"`
	Generated []string `json:"generated"`
	Effective []string `json:"effective"`
}
type gameArgPlan struct {
	Args          []string
	Overrides     []managedArgOverride
	GeneratedMOTD bool
}
type managedArg struct {
	flag   string
	values []string
}

func parseExtraArgs(raw string) ([]string, error) {
	if len(raw) > 4096 || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return nil, errInvalidExtraArgs
	}
	parser := shellwords.Parser{ParseEnv: false, ParseBacktick: false}
	args, err := parser.Parse(raw)
	if err != nil || parser.Position != -1 {
		return nil, errInvalidExtraArgs
	}
	return args, nil
}
func buildGameArgs(launch launchConfig, cfg gameConfigSnapshot, publicMOTD bool) (gameArgPlan, error) {
	plan := gameArgPlan{Args: []string{}, Overrides: []managedArgOverride{}}
	for _, e := range gameConfigRegistry {
		if !e.runtime && e.key != "extra_args" && configIssue(e, cfg.Values[e.key]) != "" {
			return plan, errInvalidExtraArgs
		}
	}
	extras, err := parseExtraArgs(cfg.Values["extra_args"])
	if err != nil {
		return plan, err
	}
	entries := []managedArg{{"-game", []string{"left4dead2"}}, {"-strictportbind", []string{}}, {"-ip", []string{launch.bindIP}}, {"-port", []string{launch.port}}, {"+clientport", []string{env("CLIENT_PORT", "27005")}}, {"-maxplayers", []string{cfg.Values["maxplayers"]}}}
	if v := cfg.Values["tickrate"]; v != "" {
		entries = append(entries, managedArg{"-tickrate", []string{v}})
	}
	if v := cfg.Values["gamemode"]; v != "" {
		entries = append(entries, managedArg{"+mp_gamemode", []string{v}})
	}
	entries = append(entries, managedArg{"+log", []string{"on"}}, managedArg{"+map", []string{cfg.Values["start_map"]}})
	if v := cfg.Values["sv_lan"]; v == "1" || strings.EqualFold(v, "true") {
		entries = append(entries, managedArg{"+sv_lan", []string{"1"}})
	}
	if publicMOTD {
		entries = append(entries, managedArg{"+motdfile", []string{"l4d2-panel-motd.txt"}})
	}
	seen := map[string]bool{}
	replacements := map[string][]string{}
	remaining := []string{}
	for i := 0; i < len(extras); i++ {
		token := extras[i]
		index := -1
		for j, e := range entries {
			if token == e.flag {
				index = j
				break
			}
		}
		if index < 0 {
			remaining = append(remaining, token)
			continue
		}
		e := entries[index]
		if seen[token] {
			return plan, errInvalidExtraArgs
		}
		seen[token] = true
		value := []string{}
		if len(e.values) > 0 {
			if i+1 >= len(extras) || strings.HasPrefix(extras[i+1], "+") || strings.HasPrefix(extras[i+1], "-") {
				return plan, errInvalidExtraArgs
			}
			i++
			value = append(value, extras[i])
		}
		replacements[token] = value
	}
	for _, e := range entries {
		values := e.values
		if replacement, ok := replacements[e.flag]; ok {
			values = replacement
			plan.Overrides = append(plan.Overrides, managedArgOverride{e.flag, e.values, replacement})
		}
		if e.flag == "+motdfile" && !seen[e.flag] {
			plan.Args = append(plan.Args, remaining...)
			remaining = nil
		}
		plan.Args = append(plan.Args, e.flag)
		plan.Args = append(plan.Args, values...)
		if e.flag == "+motdfile" && len(values) == 1 && values[0] == "l4d2-panel-motd.txt" {
			plan.GeneratedMOTD = true
		}
	}
	plan.Args = append(plan.Args, remaining...)
	return plan, nil
}
