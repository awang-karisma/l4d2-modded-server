package panel

import (
	"fmt"
	"strconv"
	"strings"
)

// Only the KeyValues syntax used by adminmenu_custom.txt is editable here.
// Reject unsupported constructs instead of silently deleting them on save.
type menuKV struct {
	key, value string
	children   []menuKV
	section    bool
}

type menuKVReader struct{ rest string }

func (r *menuKVReader) token() (kind byte, value string, err error) {
	for {
		r.rest = strings.TrimLeft(r.rest, " \t\r\n")
		if !strings.HasPrefix(r.rest, "//") {
			break
		}
		_, r.rest, _ = strings.Cut(r.rest, "\n")
	}
	if r.rest == "" {
		return 0, "", nil
	}
	switch r.rest[0] {
	case '{', '}':
		kind = r.rest[0]
		r.rest = r.rest[1:]
		return kind, "", nil
	case '"':
		var out strings.Builder
		for i := 1; i < len(r.rest); i++ {
			c := r.rest[i]
			if c == '"' {
				r.rest = r.rest[i+1:]
				return 's', out.String(), nil
			}
			if c == '\\' {
				i++
				if i == len(r.rest) {
					break
				}
				c = r.rest[i]
				if c != '\\' && c != '"' {
					return 0, "", fmt.Errorf("unsupported KeyValues escape")
				}
			}
			out.WriteByte(c)
		}
		return 0, "", fmt.Errorf("unterminated KeyValues string")
	default:
		i := strings.IndexAny(r.rest, " \t\r\n{}\"")
		if i < 0 {
			i = len(r.rest)
		}
		value, r.rest = r.rest[:i], r.rest[i:]
		if strings.HasPrefix(value, "#") || strings.HasPrefix(value, "[") || strings.HasPrefix(value, "/*") {
			return 0, "", fmt.Errorf("unsupported KeyValues directive or conditional")
		}
		return 's', value, nil
	}
}

func (r *menuKVReader) section(depth int) ([]menuKV, error) {
	if depth > 5 {
		return nil, fmt.Errorf("unsupported menu nesting")
	}
	var entries []menuKV
	for {
		kind, key, err := r.token()
		if err != nil {
			return nil, err
		}
		if kind == '}' {
			return entries, nil
		}
		if kind != 's' {
			return nil, fmt.Errorf("expected menu key or closing brace")
		}
		kind, value, err := r.token()
		if err != nil {
			return nil, err
		}
		entry := menuKV{key: key, value: value, section: kind == '{'}
		switch kind {
		case '{':
			entry.children, err = r.section(depth + 1)
			if err != nil {
				return nil, err
			}
		case 's':
		default:
			return nil, fmt.Errorf("expected a value or section for %q", key)
		}
		entries = append(entries, entry)
	}
}

func parseAdminMenu(content string) ([]adminMenuCategory, error) {
	entries, err := parseMenuRoot(content, "Commands", true)
	if err != nil {
		return nil, err
	}
	return parseMenuCategories(entries, false)
}

func parseMenuRoot(content, expected string, allowEmpty bool) ([]menuKV, error) {
	r := menuKVReader{rest: strings.TrimPrefix(content, "\ufeff")}
	kind, root, err := r.token()
	if err != nil {
		return nil, err
	}
	if kind == 0 && allowEmpty {
		return nil, nil
	}
	if kind != 's' || !strings.EqualFold(root, expected) {
		return nil, fmt.Errorf("expected a %s root", expected)
	}
	if kind, _, err = r.token(); err != nil || kind != '{' {
		return nil, fmt.Errorf("expected a %s section", expected)
	}
	entries, err := r.section(1)
	if err != nil {
		return nil, err
	}
	if kind, _, err = r.token(); err != nil || kind != 0 {
		return nil, fmt.Errorf("unexpected content after %s section", expected)
	}
	return entries, nil
}

func parseMenuCategories(entries []menuKV, standalone bool) ([]adminMenuCategory, error) {
	categories := []adminMenuCategory{}
	for _, entry := range entries {
		category := adminMenuCategory{Name: entry.key}
		if !entry.section {
			return nil, fmt.Errorf("category %q must be a section", entry.key)
		}
		var haveAdmin bool
		for _, child := range entry.children {
			if !child.section {
				if haveAdmin || !strings.EqualFold(child.key, "admin") {
					return nil, fmt.Errorf("unsupported or duplicate category field %q", child.key)
				}
				category.Admin, haveAdmin = child.value, true
				continue
			}
			item, err := parseAdminMenuItem(child, standalone)
			if err != nil {
				return nil, fmt.Errorf("item %q: %w", child.key, err)
			}
			category.Items = append(category.Items, item)
		}
		categories = append(categories, category)
	}
	return categories, nil
}

func parseAdminMenuItem(entry menuKV, standalone bool) (adminMenuItem, error) {
	item := adminMenuItem{Name: entry.key}
	values, sections, err := splitMenuFields(entry.children)
	if err != nil {
		return item, err
	}
	item.Command, item.Admin, item.Execute = takeMenuField(values, "cmd"), takeMenuField(values, "admin"), takeMenuField(values, "execute")
	if standalone {
		item.Menu = takeMenuField(values, "menu")
	}
	if len(values) != 0 {
		return item, fmt.Errorf("unsupported command fields")
	}
	for i := 1; i <= len(sections); i++ {
		section, ok := sections[strconv.Itoa(i)]
		if !ok {
			return item, fmt.Errorf("argument menus must be numbered consecutively from 1")
		}
		step, err := parseAdminMenuStep(section, standalone)
		if err != nil {
			return item, err
		}
		item.Steps = append(item.Steps, step)
	}
	return item, nil
}

func parseAdminMenuStep(entries []menuKV, standalone bool) (adminMenuStep, error) {
	var step adminMenuStep
	values, sections, err := splitMenuFields(entries)
	if err != nil {
		return step, err
	}
	if len(sections) != 0 {
		return step, fmt.Errorf("argument menus cannot contain nested sections")
	}
	step.Type, step.Title = takeMenuField(values, "type"), takeMenuField(values, "title")
	step.Method, step.Path = takeMenuField(values, "method"), takeMenuField(values, "path")
	if standalone {
		step.State, step.Team = takeMenuField(values, "state"), takeMenuField(values, "team")
	}
	if step.Type == "" || step.Type == "list" {
		for i := 1; ; i++ {
			key := strconv.Itoa(i)
			value := takeMenuField(values, key)
			if value == "" {
				break
			}
			step.Options = append(step.Options, adminMenuOption{Value: value, Label: takeMenuField(values, key+"."), Admin: takeMenuField(values, key+"*")})
		}
	}
	if len(values) != 0 {
		return step, fmt.Errorf("unsupported argument menu fields or nonconsecutive list options")
	}
	return step, nil
}

func splitMenuFields(entries []menuKV) (map[string]string, map[string][]menuKV, error) {
	values := make(map[string]string)
	sections := make(map[string][]menuKV)
	for _, entry := range entries {
		key := strings.ToLower(entry.key)
		_, haveValue := values[key]
		_, haveSection := sections[key]
		if haveValue || haveSection {
			return nil, nil, fmt.Errorf("duplicate menu key %q", entry.key)
		}
		if entry.section {
			sections[key] = entry.children
		} else {
			values[key] = entry.value
		}
	}
	return values, sections, nil
}

func takeMenuField(values map[string]string, key string) string {
	value := values[key]
	delete(values, key)
	return value
}
