package panel

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const workshopTitlesFile = ".workshop-titles.json"
const workshopTitleCacheLimit = 4096
const workshopTitleRetry = 15 * time.Minute

type workshopTitles struct {
	mu        sync.Mutex
	persistMu sync.Mutex
	values    map[string]string
	pending   map[string]bool
	retry     map[string]time.Time
	running   bool
}

func validWorkshopTitle(title string) string {
	title = strings.TrimSpace(title)
	if title == "" || len(title) > 512 || !utf8.ValidString(title) {
		return ""
	}
	for _, r := range title {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return title
}

func workshopSourceID(source string) string {
	id, ok := strings.CutPrefix(source, "workshop-")
	if !ok {
		return ""
	}
	id, ok = strings.CutSuffix(id, ".vpk")
	if !ok {
		return ""
	}
	canonical, ok := canonicalWorkshopID(id)
	if !ok || canonical != id {
		return ""
	}
	return id
}

func (p *panel) initWorkshopTitles() {
	t := &p.titles
	t.values = make(map[string]string)
	t.pending = make(map[string]bool)
	t.retry = make(map[string]time.Time)
	root, err := os.OpenRoot(p.modsDir)
	if err != nil {
		return
	}
	defer root.Close()
	f, err := root.Open(workshopTitlesFile)
	if err != nil {
		return
	}
	defer f.Close()
	var values map[string]string
	if json.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&values) != nil || len(values) > workshopTitleCacheLimit {
		return
	}
	for id, title := range values {
		cid, ok := canonicalWorkshopID(id)
		if ok && cid == id {
			if title = validWorkshopTitle(title); title != "" {
				t.values[id] = title
			}
		}
	}
}

func (p *panel) addWorkshopTitles(items []mapItem) {
	t := &p.titles
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.values == nil {
		return
	}
	now := time.Now()
	for i := range items {
		id := workshopSourceID(items[i].Source)
		if id == "" {
			continue
		}
		if title := t.values[id]; title != "" {
			items[i].WorkshopTitle = title
		} else if len(t.pending) < workshopTitleCacheLimit && !now.Before(t.retry[id]) {
			t.pending[id] = true
		}
	}
	if len(t.pending) != 0 && !t.running {
		t.running = true
		go p.fetchWorkshopTitles()
	}
}

func (p *panel) rememberWorkshopTitle(id, title string) {
	p.rememberWorkshopTitles(map[string]string{id: title})
}

func (p *panel) cachedWorkshopTitle(id string) string {
	t := &p.titles
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.values == nil {
		return ""
	}
	return t.values[id]
}

func (p *panel) rememberWorkshopTitles(titles map[string]string) {
	t := &p.titles
	t.mu.Lock()
	changed := false
	for id, title := range titles {
		cid, ok := canonicalWorkshopID(id)
		title = validWorkshopTitle(title)
		if !ok || cid != id || title == "" || t.values == nil || (t.values[id] == "" && len(t.values) >= workshopTitleCacheLimit) {
			continue
		}
		changed = changed || t.values[id] != title
		t.values[id] = title
		delete(t.pending, id)
		delete(t.retry, id)
	}
	t.mu.Unlock()
	if changed {
		p.persistWorkshopTitles()
		if p.game != nil {
			p.game.broadcastMods()
		}
	}
}

func (p *panel) fetchWorkshopTitles() {
	t := &p.titles
	for {
		t.mu.Lock()
		ids := make([]string, 0, maxCollectionItems)
		for id := range t.pending {
			ids = append(ids, id)
			delete(t.pending, id)
			// Mark in-flight IDs as retry-delayed so listings cannot enqueue them again.
			t.retry[id] = time.Now().Add(workshopTitleRetry)
			if len(ids) == maxCollectionItems {
				break
			}
		}
		if len(ids) == 0 {
			t.running = false
			t.mu.Unlock()
			return
		}
		t.mu.Unlock()
		ctx := p.ctx
		if ctx == nil {
			ctx = context.Background()
		}
		ctx, cancel := context.WithTimeout(ctx, workshopAPITimeout)
		details, err := p.workshop.fetchPublishedDetails(ctx, ids)
		cancel()
		if err != nil {
			continue
		}
		titles := make(map[string]string, len(ids))
		for _, id := range ids {
			d, ok := details[id]
			if ok && d.Result == 1 && d.ConsumerAppID == l4d2AppID {
				titles[id] = d.Title
			}
		}
		p.rememberWorkshopTitles(titles)
	}
}

func (p *panel) persistWorkshopTitles() {
	t := &p.titles
	t.persistMu.Lock()
	defer t.persistMu.Unlock()
	t.mu.Lock()
	values := make(map[string]string, len(t.values))
	for id, title := range t.values {
		values[id] = title
	}
	t.mu.Unlock()
	data, err := json.Marshal(values)
	if err != nil {
		return
	}
	root, err := os.OpenRoot(p.modsDir)
	if err != nil {
		return
	}
	defer root.Close()
	tmp := ".workshop-titles-" + rand.Text() + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	closeErr := f.Close()
	if err == nil && closeErr == nil {
		_ = root.Rename(tmp, workshopTitlesFile)
	}
}
