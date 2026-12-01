package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkshopTitlesCatalogAndNotification(t *testing.T) {
	root := t.TempDir()
	game := filepath.Join(root, "game")
	mods := filepath.Join(root, "mods")
	if err := os.MkdirAll(mods, 0755); err != nil {
		t.Fatal(err)
	}
	file(t, filepath.Join(game, "addons", "workshop-123.vpk"), vpkFixture("custom_map", 1), 0600)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		started <- struct{}{}
		<-release
		_, _ = w.Write([]byte(`{"response":{"publishedfiledetails":[{"publishedfileid":"123","result":1,"consumer_app_id":550,"title":"A Campaign"}]}}`))
	}))
	defer server.Close()
	p := &panel{game: &supervisor{}, gameDir: game, modsDir: mods, ctx: context.Background(), operation: make(chan struct{}, 1)}
	p.workshop.apiBase = server.URL
	p.workshop.initClients()
	p.initWorkshopTitles()
	events, unsubscribe := p.game.subscribe()
	defer unsubscribe()
	catalog := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		p.maps(w, httptest.NewRequest(http.MethodGet, "/api/maps", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("maps: %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	first := catalog()
	if strings.Contains(first, "workshop_title") || !strings.Contains(first, `"source":"workshop-123.vpk"`) {
		t.Fatalf("unexpected fallback: %s", first)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("lookup did not start")
	}
	for range 3 {
		catalog()
	}
	if requests.Load() != 1 {
		t.Fatalf("duplicate lookups: %d", requests.Load())
	}
	close(release)
	select {
	case event := <-events:
		if event.name != "mods" || string(event.data) != "{}" {
			t.Fatalf("unexpected event: %+v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("missing notification")
	}
	if got := catalog(); !strings.Contains(got, `"workshop_title":"A Campaign"`) {
		t.Fatalf("missing title: %s", got)
	}
	q := &panel{modsDir: mods}
	q.initWorkshopTitles()
	items := []mapItem{{Source: "workshop-123.vpk"}}
	q.addWorkshopTitles(items)
	if items[0].WorkshopTitle != "A Campaign" {
		t.Fatalf("title not persisted: %+v", items)
	}
}

func TestWorkshopTitlesFallbackOnFailure(t *testing.T) {
	var requests atomic.Int32
	done := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
		done <- struct{}{}
	}))
	defer server.Close()
	p := &panel{modsDir: t.TempDir(), ctx: context.Background()}
	p.workshop.apiBase = server.URL
	p.workshop.initClients()
	p.initWorkshopTitles()
	items := []mapItem{{Source: "workshop-123.vpk"}, {Source: "workshop-../secret.vpk"}}
	p.addWorkshopTitles(items)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("lookup did not start")
	}
	for range 10 {
		p.addWorkshopTitles(items)
	}
	if requests.Load() != 1 {
		t.Fatalf("failure retried immediately: %d", requests.Load())
	}
	data, _ := json.Marshal(items)
	if strings.Contains(string(data), "workshop_title") {
		t.Fatalf("unexpected title: %s", data)
	}
}

func TestWorkshopTitleValidation(t *testing.T) {
	for _, title := range []string{"", "name\nheader", strings.Repeat("a", 513), string([]byte{0xff})} {
		if validWorkshopTitle(title) != "" {
			t.Errorf("accepted title %q", title)
		}
	}
	for _, source := range []string{"workshop-001.vpk", "workshop-../1.vpk", "workshop-0.vpk", "workshop-1.vpk/other"} {
		if workshopSourceID(source) != "" {
			t.Errorf("accepted source %q", source)
		}
	}
}

func TestWorkshopTitlesBatchNotification(t *testing.T) {
	p := &panel{game: &supervisor{}, modsDir: t.TempDir()}
	p.initWorkshopTitles()
	events, unsubscribe := p.game.subscribe()
	defer unsubscribe()
	p.rememberWorkshopTitles(map[string]string{"1": "First", "2": "Second"})
	select {
	case event := <-events:
		if event.name != "mods" {
			t.Fatalf("unexpected event: %+v", event)
		}
	default:
		t.Fatal("missing notification")
	}
	select {
	case event := <-events:
		t.Fatalf("extra notification: %+v", event)
	default:
	}
	q := &panel{modsDir: p.modsDir}
	q.initWorkshopTitles()
	items := []mapItem{{Source: "workshop-1.vpk"}, {Source: "workshop-2.vpk"}}
	q.addWorkshopTitles(items)
	if items[0].WorkshopTitle != "First" || items[1].WorkshopTitle != "Second" {
		t.Fatalf("batch not persisted: %+v", items)
	}
}
