package panel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Avatar requests are best-effort: card rendering never waits for Steam.
const avatarCacheLimit = 256
const avatarBodyLimit = 1 << 20

type avatarEntry struct {
	image      image.Image
	digest     [32]byte
	next, used time.Time
	pending    bool
}

type avatarStore struct {
	mu      sync.Mutex
	entries map[string]*avatarEntry
	slots   chan struct{}
	client  *http.Client
}

var playerAvatars = &avatarStore{
	entries: make(map[string]*avatarEntry), slots: make(chan struct{}, 4),
	client: &http.Client{Timeout: 6 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// API requests do not redirect. CDN redirects may only go to an approved CDN.
		if len(via) >= 3 || len(via) == 0 || !validAvatarURL(via[0].URL) || !validAvatarURL(req.URL) {
			return errors.New("redirect refused")
		}
		return nil
	}},
}

func validAvatarURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "avatars.steamstatic.com", "steamcdn-a.akamaihd.net":
		return strings.HasPrefix(u.EscapedPath(), "/")
	}
	return false
}

func (s *avatarStore) get(id string) (image.Image, [32]byte) {
	var zero [32]byte
	key := os.Getenv("STEAM_WEB_API_KEY")
	if key == "" || len(id) != 17 {
		return nil, zero
	}
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return nil, zero
	}
	now := time.Now()
	s.mu.Lock()
	e := s.entries[id]
	if e == nil {
		if len(s.entries) >= avatarCacheLimit {
			var oldest string
			var t time.Time
			for k, v := range s.entries {
				if !v.pending && (oldest == "" || v.used.Before(t)) {
					oldest, t = k, v.used
				}
			}
			if oldest == "" {
				s.mu.Unlock()
				return nil, zero
			}
			delete(s.entries, oldest)
		}
		e = &avatarEntry{}
		s.entries[id] = e
	}
	e.used = now
	img, digest := e.image, e.digest
	if !e.pending && !now.Before(e.next) {
		select {
		case s.slots <- struct{}{}:
			e.pending = true
			go s.refresh(id, key, e)
		default:
			// Do not enqueue an unbounded number of goroutines.
		}
	}
	s.mu.Unlock()
	return img, digest
}

func (s *avatarStore) refresh(id, key string, e *avatarEntry) {
	defer func() { <-s.slots }()
	img, digest, err := s.fetch(id, key)
	s.mu.Lock()
	defer s.mu.Unlock()
	e.pending = false
	if err != nil {
		e.next = time.Now().Add(10 * time.Minute)
		return
	}
	e.image, e.digest = img, digest
	e.next = time.Now().Add(24 * time.Hour)
}

func (s *avatarStore) fetch(id, key string) (image.Image, [32]byte, error) {
	var zero [32]byte
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	endpoint := url.URL{Scheme: "https", Host: "api.steampowered.com", Path: "/ISteamUser/GetPlayerSummaries/v2/"}
	query := endpoint.Query()
	query.Set("key", key)
	query.Set("steamids", id)
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, zero, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, zero, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, zero, errors.New("Steam API error")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, avatarBodyLimit+1))
	resp.Body.Close()
	if err != nil || len(data) > avatarBodyLimit {
		return nil, zero, errors.New("invalid Steam response")
	}
	var result struct {
		Response struct {
			Players []struct {
				SteamID string `json:"steamid"`
				Avatar  string `json:"avatarfull"`
			} `json:"players"`
		} `json:"response"`
	}
	if json.Unmarshal(data, &result) != nil || len(result.Response.Players) != 1 || result.Response.Players[0].SteamID != id {
		return nil, zero, errors.New("invalid Steam player")
	}
	u, err := url.Parse(result.Response.Players[0].Avatar)
	if err != nil || !validAvatarURL(u) {
		return nil, zero, errors.New("invalid avatar URL")
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, zero, err
	}
	resp, err = s.client.Do(req)
	if err != nil {
		return nil, zero, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, zero, errors.New("avatar HTTP error")
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, avatarBodyLimit+1))
	if err != nil || len(data) > avatarBodyLimit {
		return nil, zero, errors.New("avatar too large")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 512 || cfg.Height > 512 {
		return nil, zero, errors.New("invalid avatar dimensions")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, zero, err
	}
	return img, sha256.Sum256(data), nil
}
