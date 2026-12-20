package panel

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const adminMenuPath = "addons/sourcemod/configs/adminmenu_custom.txt"

type adminMenuCategory struct {
	Name  string          `json:"name"`
	Admin string          `json:"admin"`
	Items []adminMenuItem `json:"items"`
}

type adminMenuItem struct {
	Name    string          `json:"name"`
	Command string          `json:"command"`
	Admin   string          `json:"admin"`
	Execute string          `json:"execute"`
	Steps   []adminMenuStep `json:"steps"`
	Menu    string          `json:"menu,omitempty"`
}

type adminMenuStep struct {
	Type    string            `json:"type"`
	Title   string            `json:"title"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Options []adminMenuOption `json:"options"`
	State   string            `json:"state,omitempty"`
	Team    string            `json:"team,omitempty"`
}

type adminMenuOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Admin string `json:"admin"`
}

func defaultAdminMenu() []adminMenuCategory {
	return []adminMenuCategory{{Name: "L4D2 Tools", Items: []adminMenuItem{{
		Name: "Respawn player", Command: "sm_respawn #1", Admin: "sm_respawn", Execute: "player",
		Steps: []adminMenuStep{{Type: "player", Title: "Select a player", Method: "userid"}},
	}}}}
}

var (
	menuAccessName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.+-]*$`)
	menuParameter  = regexp.MustCompile(`[#@][0-9]+`)
)

func menuText(s string, limit int) bool {
	return len(s) <= limit && strings.IndexFunc(s, unicode.IsControl) < 0
}

func menuAccess(s string) bool {
	return s == "" || len(s) <= 29 && menuAccessName.MatchString(s)
}

func renderAdminMenu(categories []adminMenuCategory) (string, error) {
	return renderMenuCategories(categories, nil)
}

func renderMenuCategories(categories []adminMenuCategory, standalone *panelMenuFile) (string, error) {
	var out strings.Builder
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace
	line := func(depth int, s string) { out.WriteString(strings.Repeat("\t", depth) + s + "\n") }
	open := func(depth int, s string) { line(depth, `"`+quote(s)+`"`); line(depth, "{") }
	field := func(depth int, key, val string) {
		if val != "" {
			line(depth, `"`+key+`" "`+quote(val)+`"`)
		}
	}
	if standalone == nil {
		line(0, "// Custom SourceMod admin menu. Reload adminmenu.smx or restart to apply changes.")
	} else {
		open(0, "Menu")
		field(1, "title", standalone.Title)
		field(1, "command", standalone.Command)
		field(1, "admin", standalone.Admin)
		if standalone.Direct {
			field(1, "direct", "1")
		}
		if standalone.Enabled {
			field(1, "enabled", "1")
		} else {
			field(1, "enabled", "0")
		}
		outdent := line
		line = func(depth int, s string) { outdent(depth+1, s) }
	}
	open(0, "Commands")
	seenCategories := make(map[string]bool)
	seenItems := make(map[string]bool)
	for i, category := range categories {
		name := strings.ToLower(category.Name)
		if strings.TrimSpace(name) == "" || !menuText(category.Name, 63) || seenCategories[name] || !menuAccess(category.Admin) || len(category.Items) == 0 {
			return "", fmt.Errorf("category %d: use a unique name (up to 63 bytes), a valid access command, and at least one item", i+1)
		}
		seenCategories[name] = true
		open(1, category.Name)
		field(2, "admin", category.Admin)
		for j, item := range category.Items {
			if err := validateMenuItem(item, standalone); err != nil {
				return "", fmt.Errorf("category %d, item %d: %w", i+1, j+1, err)
			}
			name := strings.ToLower(item.Name)
			if seenItems[name] {
				return "", fmt.Errorf("category %d, item %d: item names must be unique across categories", i+1, j+1)
			}
			seenItems[name] = true
			open(2, item.Name)
			field(3, "cmd", item.Command)
			field(3, "admin", item.Admin)
			field(3, "execute", item.Execute)
			field(3, "menu", item.Menu)
			for k, step := range item.Steps {
				open(3, strconv.Itoa(k+1))
				field(4, "type", step.Type)
				field(4, "title", step.Title)
				field(4, "method", step.Method)
				field(4, "path", step.Path)
				field(4, "state", step.State)
				field(4, "team", step.Team)
				for n, option := range step.Options {
					key := strconv.Itoa(n + 1)
					field(4, key, option.Value)
					field(4, key+".", option.Label)
					field(4, key+"*", option.Admin)
				}
				line(3, "}")
			}
			line(2, "}")
		}
		line(1, "}")
	}
	line(0, "}")
	if standalone != nil {
		out.WriteString("}\n")
	}
	return out.String(), nil
}

func validateMenuItem(item adminMenuItem, standalone *panelMenuFile) error {
	if item.Menu != "" {
		if standalone == nil || !panelMenuID.MatchString(item.Menu) || item.Menu == standalone.ID || item.Command != "" || item.Execute != "" || len(item.Steps) != 0 {
			return fmt.Errorf("a submenu must link to a different standalone menu ID and cannot also run a command")
		}
		if strings.TrimSpace(item.Name) == "" || !menuText(item.Name, 63) || strings.EqualFold(item.Name, "admin") || !menuAccess(item.Admin) {
			return fmt.Errorf("use a valid submenu label and access command")
		}
		return nil
	}
	for i, step := range item.Steps {
		if step.State == "" && step.Team == "" {
			continue
		}
		if standalone == nil || (step.Type != "player" && step.Type != "groupplayer") {
			return fmt.Errorf("argument menu %d: filters require a standalone player picker", i+1)
		}
		switch step.State {
		case "", "any", "alive", "dead":
		default:
			return fmt.Errorf("argument menu %d: invalid player state", i+1)
		}
		switch step.Team {
		case "", "any", "survivor", "infected", "spectator":
		default:
			return fmt.Errorf("argument menu %d: invalid player team", i+1)
		}
	}
	return validateAdminMenuItem(item)
}

func validateAdminMenuItem(item adminMenuItem) error {
	if strings.TrimSpace(item.Name) == "" || !menuText(item.Name, 63) || strings.EqualFold(item.Name, "admin") {
		return fmt.Errorf("use a nonempty item name other than admin (up to 63 bytes)")
	}
	command, _, _ := strings.Cut(strings.TrimSpace(item.Command), " ")
	if !menuText(item.Command, 254) || !menuAccessName.MatchString(command) || strings.ContainsAny(item.Command, `;%\`) || strings.Count(item.Command, `"`)%2 != 0 {
		return fmt.Errorf("enter a single command with balanced quotes, without semicolons, percent signs, or backslashes (up to 254 bytes)")
	}
	if !menuAccess(item.Admin) || (item.Admin == "" && !menuAccess(command)) {
		return fmt.Errorf("enter a valid access command (up to 29 bytes)")
	}
	server := item.Execute == "server"
	if item.Execute != "" && item.Execute != "player" && !server {
		return fmt.Errorf("execution must be player or server")
	}
	if server && item.Admin == "" {
		return fmt.Errorf("server execution requires an explicit access command")
	}
	if len(item.Steps) > 9 {
		return fmt.Errorf("use at most nine argument menus")
	}
	var used [9]bool
	expanded := len(item.Command)
	for _, match := range menuParameter.FindAllStringIndex(item.Command, -1) {
		start, end := match[0], match[1]
		param := item.Command[start:end]
		if len(param) != 2 || param[1] < '1' || int(param[1]-'1') >= len(item.Steps) {
			return fmt.Errorf("placeholder %s needs a matching argument menu numbered 1 through 9", param)
		}
		if (start > 0 && item.Command[start-1] != ' ') || (end < len(item.Command) && item.Command[end] != ' ') || strings.Count(item.Command[:start], `"`)%2 != 0 {
			return fmt.Errorf("placeholder %s must be an unquoted, standalone argument", param)
		}
		used[param[1]-'1'] = true
		expanded += menuArgumentWidth(item.Steps[param[1]-'1']) - len(param)
		if param[0] == '#' {
			expanded += 2
		}
	}
	for i, step := range item.Steps {
		if !used[i] {
			return fmt.Errorf("argument menu %d needs a #%d or @%d placeholder in the command", i+1, i+1, i+1)
		}
		if err := validateAdminMenuStep(step, server); err != nil {
			return fmt.Errorf("argument menu %d: %w", i+1, err)
		}
	}
	if expanded > 254 {
		return fmt.Errorf("command can exceed 254 bytes after argument substitution")
	}
	return nil
}

// Account for the transient escaping SourceMod applies while replacing arguments.
func menuArgumentWidth(step adminMenuStep) int {
	switch step.Type {
	case "onoff":
		return 1
	case "player":
		switch step.Method {
		case "userid", "userid2":
			return 13
		case "clientid":
			return 3
		default:
			return 31 // SourceMod uses a 32-byte buffer for player IDs and IPs.
		}
	case "list", "":
		longest := 0
		for _, option := range step.Options {
			longest = max(longest, len(option.Value)+strings.Count(option.Value, "#")+strings.Count(option.Value, "@"))
		}
		return longest
	case "mapcycle":
		return 63
	default:
		return 62
	}
}

func validateAdminMenuStep(step adminMenuStep, server bool) error {
	if !menuText(step.Title, 31) || strings.Contains(step.Title, "%") {
		return fmt.Errorf("title must be at most 31 bytes and cannot contain percent signs")
	}
	if step.Type != "player" && step.Type != "groupplayer" && step.Method != "" ||
		step.Type != "mapcycle" && step.Path != "" || step.Type != "list" && step.Type != "" && len(step.Options) != 0 {
		return fmt.Errorf("argument menu fields do not match the selected type")
	}
	switch step.Type {
	case "player", "groupplayer":
		if server && step.Type == "groupplayer" {
			return fmt.Errorf("group selectors require player execution")
		}
		switch step.Method {
		case "userid", "userid2", "clientid", "steamid", "ip":
		default:
			return fmt.Errorf("select a player ID method; player names are not safe command substitutions")
		}
	case "mapcycle":
		if server {
			return fmt.Errorf("mapcycle selectors require player execution")
		}
		if !menuText(step.Path, 47) {
			return fmt.Errorf("mapcycle path must be at most 47 bytes")
		}
	case "group":
		if server {
			return fmt.Errorf("group selectors require player execution")
		}
	case "onoff":
	case "list", "":
		if len(step.Options) == 0 || len(step.Options) > 99 {
			return fmt.Errorf("add 1 to 99 list options")
		}
		for i, option := range step.Options {
			if strings.TrimSpace(option.Value) == "" || !menuText(option.Value, 63) || len(option.Value)+strings.Count(option.Value, "#")+strings.Count(option.Value, "@") > 63 || strings.ContainsAny(option.Value, `";%\`) || !menuText(option.Label, 63) || !menuAccess(option.Admin) {
				return fmt.Errorf("option %d: enter a safe value and label (up to 63 bytes) and a valid access command", i+1)
			}
		}
	default:
		return fmt.Errorf("unsupported argument menu type %q", step.Type)
	}
	return nil
}
