package panel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPlayerCardRendering(t *testing.T) {
	t.Setenv("STEAM_WEB_API_KEY", "")
	data := cardData{SteamID: "76561198000000000", Name: "Zoë 生存者 — A very long survivor name that should fit within the space provided", MapName: "c1m1_hotel", StartedAt: 1700000000, Points: 12345, Common: 876, Special: 95, Headshots: 412, Revives: 12}
	b, tag, err := renderPlayerCard(data)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 1200 || img.Bounds().Dy() != 630 {
		t.Fatal(img.Bounds())
	}
	sum := sha256.Sum256(b)
	if tag != "\""+hex.EncodeToString(sum[:])+"\"" {
		t.Fatal("bad etag", tag)
	}
	if os.Getenv("CARD_SCREENSHOTS") != "" {
		if err := os.WriteFile("/tmp/l4d2-map-card.png", b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	data.MapName = ""
	lifetime, lifetimeTag, err := renderPlayerCard(data)
	if err != nil || lifetimeTag == tag {
		t.Fatalf("lifetime: %v", err)
	}
	if os.Getenv("CARD_SCREENSHOTS") != "" {
		if err := os.WriteFile("/tmp/l4d2-lifetime-card.png", lifetime, 0600); err != nil {
			t.Fatal(err)
		}
	}
	data.Name = "Another player"
	_, changed, err := renderPlayerCard(data)
	if err != nil || changed == lifetimeTag {
		t.Fatalf("name was not reflected: %v", err)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, got, err := renderPlayerCard(data)
			if err != nil || got != changed {
				t.Errorf("concurrent render: %v", err)
			}
		}()
	}
	wg.Wait()
}

type cardRoundTrip func(*http.Request) (*http.Response, error)

func (f cardRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestAvatarFetchValidation(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.White)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	id := "76561198000000000"
	store := &avatarStore{client: &http.Client{Transport: cardRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body []byte
		switch r.URL.Hostname() {
		case "api.steampowered.com":
			body = []byte(fmt.Sprintf(`{"response":{"players":[{"steamid":%q,"avatarfull":"https://avatars.steamstatic.com/test.png"}]}}`, id))
		case "avatars.steamstatic.com":
			body = buf.Bytes()
		default:
			t.Fatalf("unexpected host %s", r.URL.Hostname())
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
	})}}
	_, digest, err := store.fetch(id, "secret")
	if err != nil || digest != sha256.Sum256(buf.Bytes()) {
		t.Fatalf("valid avatar: %v", err)
	}
	for _, bad := range []string{"http://avatars.steamstatic.com/a", "https://avatars.steamstatic.com.evil.test/a", "https://user@avatars.steamstatic.com/a", "https://avatars.steamstatic.com:444/a"} {
		store.client.Transport = cardRoundTrip(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"response":{"players":[{"steamid":%q,"avatarfull":%q}]}}`, id, bad))), Header: make(http.Header)}, nil
		})
		if _, _, err := store.fetch(id, "secret"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestCardAvatarChangesETag(t *testing.T) {
	t.Setenv("STEAM_WEB_API_KEY", "test")
	id := "76561198000000000"
	old := playerAvatars
	playerAvatars = &avatarStore{entries: map[string]*avatarEntry{id: {next: time.Now().Add(time.Hour)}}, slots: make(chan struct{}, 4)}
	defer func() { playerAvatars = old }()
	data := cardData{SteamID: id, Name: "Survivor"}
	_, before, err := renderPlayerCard(data)
	if err != nil {
		t.Fatal(err)
	}
	avatar := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := range 16 {
		for x := range 16 {
			avatar.Set(x, y, color.White)
		}
	}
	playerAvatars.entries[id].image = avatar
	playerAvatars.entries[id].digest = sha256.Sum256([]byte("updated avatar"))
	_, after, err := renderPlayerCard(data)
	if err != nil || before == after {
		t.Fatalf("avatar did not invalidate card: %v", err)
	}
}

func TestCardRenderOverload(t *testing.T) {
	t.Setenv("STEAM_WEB_API_KEY", "")
	data := cardData{Name: "uncached overload test"}
	for range cap(cards.slots) {
		cards.slots <- struct{}{}
	}
	_, _, err := renderPlayerCard(data)
	for range cap(cards.slots) {
		<-cards.slots
	}
	if !errors.Is(err, errCardBusy) {
		t.Fatalf("want busy error, got %v", err)
	}

	raw, err := json.Marshal(struct {
		Data   cardData
		Avatar [32]byte
	}{data, [32]byte{}})
	if err != nil {
		t.Fatal(err)
	}
	key := sha256.Sum256(raw)
	f := &cardFlight{done: make(chan struct{})}
	cards.Lock()
	cards.flights[key] = f
	cards.Unlock()
	start := time.Now()
	_, _, err = renderPlayerCard(data)
	cards.Lock()
	delete(cards.flights, key)
	cards.Unlock()
	if !errors.Is(err, errCardBusy) || time.Since(start) > 2*time.Second {
		t.Fatalf("flight wait was not bounded: %v", err)
	}
}
