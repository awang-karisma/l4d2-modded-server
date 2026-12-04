package panel

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPanelAuthConfig(t *testing.T) {
	mapEnv := func(m map[string]string) func(string) string {
		return func(key string) string { return m[key] }
	}

	p := &panel{game: &supervisor{state: "stopped"}, ctx: t.Context()}

	t.Run("explicit basic password", func(t *testing.T) {
		auth, gen, err := loadPanelAuth(mapEnv(map[string]string{"PANEL_PASSWORD": "explicit-secret"}), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gen != "" {
			t.Fatalf("expected empty generated password, got %q", gen)
		}
		h := p.handler(auth)

		// No credentials -> 401 Basic challenge
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/status", nil))
		if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
			t.Fatalf("unauth: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
		}

		// Wrong credentials -> 401 Basic challenge
		r := httptest.NewRequest(http.MethodGet, "/api/status", nil)
		r.SetBasicAuth("admin", "wrong")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Basic ") {
			t.Fatalf("wrong pass: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
		}

		// Explicit password -> 200
		r = httptest.NewRequest(http.MethodGet, "/api/status", nil)
		r.SetBasicAuth("admin", "explicit-secret")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("valid pass: %d %s", w.Code, w.Body.String())
		}

		// /api/auth returns basic mode when authenticated, /auth/* returns 404
		r = httptest.NewRequest(http.MethodGet, "/api/auth", nil)
		r.SetBasicAuth("admin", "explicit-secret")
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"mode":"basic"`) || !strings.Contains(w.Body.String(), `"authenticated":true`) {
			t.Fatalf("/api/auth: %d %s", w.Code, w.Body.String())
		}
		for _, authPath := range []string{"/auth", "/auth/login", "/auth/callback", "/auth/logout"} {
			w = httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, authPath, nil))
			if w.Code != http.StatusNotFound {
				t.Fatalf("Basic %s: got %d, want 404", authPath, w.Code)
			}
		}
	})

	t.Run("generated basic passwords are unique per instance", func(t *testing.T) {
		auth1, gen1, err := loadPanelAuth(mapEnv(map[string]string{}), nil)
		if err != nil || gen1 == "" {
			t.Fatalf("instance 1: err=%v gen=%q", err, gen1)
		}
		auth2, gen2, err := loadPanelAuth(mapEnv(map[string]string{}), nil)
		if err != nil || gen2 == "" {
			t.Fatalf("instance 2: err=%v gen=%q", err, gen2)
		}
		if gen1 == gen2 {
			t.Fatal("expected distinct generated passwords")
		}
		h1 := p.handler(auth1)
		h2 := p.handler(auth2)

		r := httptest.NewRequest(http.MethodGet, "/api/status", nil)
		r.SetBasicAuth("admin", gen1)
		w := httptest.NewRecorder()
		h1.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("h1 own password: %d", w.Code)
		}

		r = httptest.NewRequest(http.MethodGet, "/api/status", nil)
		r.SetBasicAuth("admin", gen2)
		w = httptest.NewRecorder()
		h1.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("h1 accepted h2 password: %d", w.Code)
		}

		r = httptest.NewRequest(http.MethodGet, "/api/status", nil)
		r.SetBasicAuth("admin", gen1)
		w = httptest.NewRecorder()
		h2.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("h2 accepted h1 password: %d", w.Code)
		}
	})

	t.Run("partial and invalid OIDC config rejected without leaking values", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			env  map[string]string
			want string
		}{
			{
				name: "partial config with valid fallback password",
				env: map[string]string{
					"PANEL_PASSWORD":    "fallback-secret",
					"PANEL_OIDC_ISSUER": "https://idp.example/realms/main",
				},
				want: "PANEL_OIDC_CLIENT_ID",
			},
			{
				name: "non-loopback HTTP origin",
				env: map[string]string{
					"PANEL_OIDC_ISSUER":           "https://idp.example",
					"PANEL_OIDC_CLIENT_ID":        "panel-client",
					"PANEL_OIDC_CLIENT_SECRET":    "super-secret-value",
					"PANEL_OIDC_ALLOWED_SUBJECTS": "op-1",
					"PANEL_OIDC_ORIGIN":           "http://panel.example",
				},
				want: "PANEL_OIDC_ORIGIN",
			},
			{
				name: "issuer with bare question mark",
				env: map[string]string{
					"PANEL_OIDC_ISSUER":           "https://idp.example?",
					"PANEL_OIDC_CLIENT_ID":        "panel-client",
					"PANEL_OIDC_CLIENT_SECRET":    "super-secret-value",
					"PANEL_OIDC_ALLOWED_SUBJECTS": "op-1",
					"PANEL_OIDC_ORIGIN":           "https://panel.example",
				},
				want: "PANEL_OIDC_ISSUER",
			},
			{
				name: "issuer with bare hash",
				env: map[string]string{
					"PANEL_OIDC_ISSUER":           "https://idp.example#",
					"PANEL_OIDC_CLIENT_ID":        "panel-client",
					"PANEL_OIDC_CLIENT_SECRET":    "super-secret-value",
					"PANEL_OIDC_ALLOWED_SUBJECTS": "op-1",
					"PANEL_OIDC_ORIGIN":           "https://panel.example",
				},
				want: "PANEL_OIDC_ISSUER",
			},
			{
				name: "empty entry in allowed subjects",
				env: map[string]string{
					"PANEL_OIDC_ISSUER":           "https://idp.example",
					"PANEL_OIDC_CLIENT_ID":        "panel-client",
					"PANEL_OIDC_CLIENT_SECRET":    "super-secret-value",
					"PANEL_OIDC_ALLOWED_SUBJECTS": "op-1, ,op-2",
					"PANEL_OIDC_ORIGIN":           "https://panel.example",
				},
				want: "PANEL_OIDC_ALLOWED_SUBJECTS",
			},
			{
				name: "whitespace-only allowed subjects",
				env: map[string]string{
					"PANEL_OIDC_ISSUER":           "https://idp.example",
					"PANEL_OIDC_CLIENT_ID":        "panel-client",
					"PANEL_OIDC_CLIENT_SECRET":    "super-secret-value",
					"PANEL_OIDC_ALLOWED_SUBJECTS": "   ",
					"PANEL_OIDC_ORIGIN":           "https://panel.example",
				},
				want: "PANEL_OIDC_ALLOWED_SUBJECTS",
			},
			{
				name: "only allowed subjects set without OIDC provider",
				env: map[string]string{
					"PANEL_OIDC_ALLOWED_SUBJECTS": "op-1",
				},
				want: "PANEL_OIDC_ISSUER",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := loadPanelAuth(mapEnv(tc.env), nil)
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error %q does not mention %q", err.Error(), tc.want)
				}
				for _, secret := range []string{"fallback-secret", "super-secret-value", "panel.example", "idp.example"} {
					if strings.Contains(err.Error(), secret) {
						t.Fatalf("error %q leaked value %q", err.Error(), secret)
					}
				}
			})
		}
	})

	t.Run("complete OIDC config ignores PANEL_PASSWORD and rejects Basic", func(t *testing.T) {
		auth, gen, err := loadPanelAuth(mapEnv(map[string]string{
			"PANEL_PASSWORD":              "fallback-secret",
			"PANEL_OIDC_ISSUER":           "https://idp.example/realm",
			"PANEL_OIDC_CLIENT_ID":        "panel-client",
			"PANEL_OIDC_CLIENT_SECRET":    " secret-with-spaces ",
			"PANEL_OIDC_ALLOWED_SUBJECTS": " op-1 , op-2 , op-1 ",
			"PANEL_OIDC_ORIGIN":           "https://PANEL.EXAMPLE:443/",
		}), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gen != "" {
			t.Fatalf("expected no generated password, got %q", gen)
		}
		if auth.oidc.origin != "https://panel.example" || auth.oidc.redirectURI != "https://panel.example/auth/callback" {
			t.Fatalf("unexpected normalized origin %q redirect %q", auth.oidc.origin, auth.oidc.redirectURI)
		}
		if auth.oidc.clientSecret != " secret-with-spaces " {
			t.Fatal("client secret was trimmed")
		}
		if len(auth.oidc.allowedSubjects) != 2 {
			t.Fatalf("expected 2 deduplicated subjects, got %+v", auth.oidc.allowedSubjects)
		}

		h := p.handler(auth)
		r := httptest.NewRequest(http.MethodGet, "https://panel.example/api/status", nil)
		r.SetBasicAuth("admin", "fallback-secret")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "" {
			t.Fatalf("OIDC /api/status with Basic: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
		}

		w = httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "https://panel.example/api/auth", nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"mode":"oidc"`) || !strings.Contains(w.Body.String(), `"authenticated":false`) {
			t.Fatalf("OIDC /api/auth: %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("complete OIDC config without allowed subjects allows any verified subject", func(t *testing.T) {
		auth, gen, err := loadPanelAuth(mapEnv(map[string]string{
			"PANEL_OIDC_ISSUER":        "https://idp.example/realm",
			"PANEL_OIDC_CLIENT_ID":     "panel-client",
			"PANEL_OIDC_CLIENT_SECRET": "secret",
			"PANEL_OIDC_ORIGIN":        "https://panel.example",
		}), nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if gen != "" || auth.oidc == nil || auth.oidc.allowedSubjects != nil {
			t.Fatalf("unexpected auth state: gen=%q oidc=%+v", gen, auth.oidc)
		}
	})
}

type oidcProviderFixture struct {
	server *httptest.Server
	key    *rsa.PrivateKey
	altKey *rsa.PrivateKey

	mu                   sync.Mutex
	discoveryDown        bool
	authMethods          []string
	authMethodsOmitted   bool
	expectedAuthStyle    string // "basic" or "post"
	overrideRedirect     string
	nextError            string
	nextSubject          string
	nextIssuer           string
	nextAudience         any
	nextAZP              *string
	overrideNonce        string
	useAltKey            bool
	omitIDToken          bool
	codes                map[string]oidcCodeRecord
	tokenEndpointCalled  int
}

type oidcCodeRecord struct {
	nonce         string
	challenge     string
	redirectURI   string
	used          bool
}

func newOIDCProviderFixture(t *testing.T, clientID, clientSecret string) *oidcProviderFixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	altKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &oidcProviderFixture{
		key:               key,
		altKey:            altKey,
		expectedAuthStyle: "basic",
		nextSubject:       "operator-1",
		codes:             make(map[string]oidcCodeRecord),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		down := f.discoveryDown
		methods := f.authMethods
		omitted := f.authMethodsOmitted
		f.mu.Unlock()
		if down {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		doc := map[string]any{
			"issuer":                                f.server.URL,
			"authorization_endpoint":                f.server.URL + "/authorize",
			"token_endpoint":                        f.server.URL + "/token",
			"jwks_uri":                              f.server.URL + "/jwks",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
		}
		if !omitted {
			if methods == nil {
				methods = []string{"client_secret_basic"}
			}
			doc["token_endpoint_auth_methods_supported"] = methods
		}
		writeJSON(w, http.StatusOK, doc)
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		pub := &f.key.PublicKey
		writeJSON(w, http.StatusOK, map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA",
				"use": "sig",
				"alg": "RS256",
				"kid": "key-1",
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != clientID || q.Get("scope") != "openid" || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("nonce") == "" {
			http.Error(w, "bad authorize request", http.StatusBadRequest)
			return
		}
		redirectURI := q.Get("redirect_uri")
		f.mu.Lock()
		if f.overrideRedirect != "" {
			redirectURI = f.overrideRedirect
		}
		errCode := f.nextError
		f.nextError = ""
		code := ""
		if errCode == "" {
			buf := make([]byte, 16)
			_, _ = rand.Read(buf)
			code = base64.RawURLEncoding.EncodeToString(buf)
			f.codes[code] = oidcCodeRecord{
				nonce:       q.Get("nonce"),
				challenge:   q.Get("code_challenge"),
				redirectURI: redirectURI,
			}
		}
		f.mu.Unlock()

		u, _ := url.Parse(redirectURI)
		outQ := u.Query()
		outQ.Set("state", q.Get("state"))
		if errCode != "" {
			outQ.Set("error", errCode)
		} else {
			outQ.Set("code", code)
		}
		u.RawQuery = outQ.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.tokenEndpointCalled++
		authStyle := f.expectedAuthStyle
		f.mu.Unlock()

		switch authStyle {
		case "basic":
			u, p, ok := r.BasicAuth()
			if !ok || u != clientID || p != clientSecret {
				http.Error(w, "bad basic client auth", http.StatusUnauthorized)
				return
			}
		case "post":
			if r.Form.Get("client_id") != clientID || r.Form.Get("client_secret") != clientSecret {
				http.Error(w, "bad post client auth", http.StatusUnauthorized)
				return
			}
		}

		code := r.Form.Get("code")
		verifier := r.Form.Get("code_verifier")
		redirectURI := r.Form.Get("redirect_uri")
		sum := sha256.Sum256([]byte(verifier))
		challenge := base64.RawURLEncoding.EncodeToString(sum[:])

		f.mu.Lock()
		rec, ok := f.codes[code]
		if ok && !rec.used && rec.redirectURI == redirectURI && rec.challenge == challenge {
			rec.used = true
			f.codes[code] = rec
		} else {
			ok = false
		}
		subject := f.nextSubject
		iss := f.nextIssuer
		if iss == "" {
			iss = f.server.URL
		}
		aud := f.nextAudience
		if aud == nil {
			aud = clientID
		}
		azp := f.nextAZP
		nonce := rec.nonce
		if f.overrideNonce != "" {
			nonce = f.overrideNonce
		}
		signingKey := f.key
		if f.useAltKey {
			signingKey = f.altKey
		}
		omitID := f.omitIDToken
		f.mu.Unlock()

		if !ok {
			http.Error(w, "invalid grant", http.StatusBadRequest)
			return
		}
		resp := map[string]any{
			"access_token": "upstream-access-token",
			"token_type":   "Bearer",
			"expires_in":   300,
		}
		if !omitID {
			claims := map[string]any{
				"iss":   iss,
				"sub":   subject,
				"aud":   aud,
				"exp":   time.Now().Add(5 * time.Minute).Unix(),
				"iat":   time.Now().Unix(),
				"nonce": nonce,
			}
			if azp != nil {
				claims["azp"] = *azp
			}
			resp["id_token"] = signTestJWT(t, signingKey, "key-1", claims)
		}
		writeJSON(w, http.StatusOK, resp)
	})
	f.server = httptest.NewTLSServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func signTestJWT(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": kid})
	payJSON, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestPanelOIDCLogin(t *testing.T) {
	const (
		clientID     = "l4d2-panel-test"
		clientSecret = "fixture-oidc-secret"
	)
	idp := newOIDCProviderFixture(t, clientID, clientSecret)
	stats, err := openStats(filepath.Join(t.TempDir(), "rankings.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer stats.close()

	game := newSupervisor(launchConfig{}, stats)
	game.logs.add("[panel] Initial OIDC backlog")
	p := &panel{game: game, stats: stats, operation: make(chan struct{}, 1), ctx: t.Context()}

	panelServer := httptest.NewUnstartedServer(nil)
	origin := "https://" + panelServer.Listener.Addr().String()
	originAuthority := panelServer.Listener.Addr().String()

	auth, gen, err := loadPanelAuth(func(key string) string {
		switch key {
		case "PANEL_PASSWORD":
			return "fallback-ignored"
		case "PANEL_OIDC_ISSUER":
			return idp.server.URL
		case "PANEL_OIDC_CLIENT_ID":
			return clientID
		case "PANEL_OIDC_CLIENT_SECRET":
			return clientSecret
		case "PANEL_OIDC_ALLOWED_SUBJECTS":
			return "operator-1"
		case "PANEL_OIDC_ORIGIN":
			return origin
		default:
			return ""
		}
	}, idp.server.Client())
	if err != nil {
		t.Fatalf("loadPanelAuth: %v", err)
	}
	if gen != "" {
		t.Fatalf("expected no generated password in OIDC mode, got %q", gen)
	}

	panelHandler := p.handler(auth)
	panelServer.Config.Handler = panelHandler
	panelServer.StartTLS()
	defer panelServer.Close()

	// Build a TLS client trusting both the test panel and test IdP certs without skipping TLS verification.
	pool := x509.NewCertPool()
	pool.AddCert(panelServer.Certificate())
	pool.AddCert(idp.server.Certificate())
	baseTransport := &http.Transport{TLSClientConfig: panelServer.Client().Transport.(*http.Transport).TLSClientConfig.Clone()}
	baseTransport.TLSClientConfig.RootCAs = pool

	newBrowserClient := func(followRedirects bool) (*http.Client, *cookiejar.Jar) {
		jar, _ := cookiejar.New(nil)
		c := &http.Client{
			Timeout:   5 * time.Second,
			Transport: baseTransport,
			Jar:       jar,
		}
		if !followRedirects {
			c.CheckRedirect = func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			}
		}
		return c, jar
	}

	// Unauthenticated checks
	anonClient, _ := newBrowserClient(false)
	for _, tc := range []struct {
		method, path string
		body         string
		status       int
	}{
		{http.MethodGet, "/api/auth", "", http.StatusOK},
		{http.MethodGet, "/api/status", "", http.StatusUnauthorized},
		{http.MethodPost, "/api/server", `{"action":"start"}`, http.StatusUnauthorized},
		{http.MethodGet, "/api/unknown", "", http.StatusUnauthorized},
		{http.MethodGet, "/api", "", http.StatusUnauthorized},
		{http.MethodGet, "/api/events", "", http.StatusUnauthorized},
		{http.MethodGet, "/api/workshop/events", "", http.StatusUnauthorized},
		{http.MethodGet, "/", "", http.StatusOK},
		{http.MethodPost, "/", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/auth", "", http.StatusNotFound},
		{http.MethodGet, "/auth/unknown", "", http.StatusNotFound},
		{http.MethodPost, "/auth/login", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/auth/callback", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/auth/logout", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/auth", "", http.StatusMethodNotAllowed},
	} {
		var bodyReader io.Reader
		if tc.body != "" {
			bodyReader = strings.NewReader(tc.body)
		}
		req, _ := http.NewRequest(tc.method, origin+tc.path, bodyReader)
		if tc.method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", origin)
			req.Header.Set("Sec-Fetch-Site", "same-origin")
		}
		res, err := anonClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != tc.status {
			t.Fatalf("%s %s: got %d, want %d (%s)", tc.method, tc.path, res.StatusCode, tc.status, raw)
		}
		if tc.status == http.StatusUnauthorized && res.Header.Get("WWW-Authenticate") != "" {
			t.Fatalf("%s %s unexpectedly sent WWW-Authenticate", tc.method, tc.path)
		}
		if tc.path == "/api/auth" && tc.method == http.MethodGet && !strings.Contains(string(raw), `"authenticated":false`) {
			t.Fatalf("expected unauthenticated /api/auth, got %s", raw)
		}
	}

	// Wrong Host (even with Forwarded headers) and encoded/unclean API aliases -> 404
	for _, tc := range []struct {
		host, rawURL string
		forwarded    bool
	}{
		{"wrong.example", origin + "/api/status", true},
		{"wrong.example", origin + "/", true},
		{originAuthority, origin + "/api%2fstatus", false},
		{originAuthority, origin + "/api/../api/status", false},
		{originAuthority, origin + "/api/status/", false},
		{originAuthority, origin + `/api\status`, false},
	} {
		req, _ := http.NewRequest(http.MethodGet, tc.rawURL, nil)
		req.Host = tc.host
		if tc.forwarded {
			req.Header.Set("X-Forwarded-Host", originAuthority)
			req.Header.Set("Forwarded", "host="+originAuthority)
		}
		res, err := anonClient.Do(req)
		if err != nil {
			t.Fatalf("alias %s: %v", tc.rawURL, err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("alias %s (host %s): got %d, want 404", tc.rawURL, tc.host, res.StatusCode)
		}
	}

	// Step-by-step login inspecting cookie attributes and full OIDC flow
	stepClient, _ := newBrowserClient(false)
	loginRes, err := stepClient.Get(origin + "/auth/login")
	if err != nil {
		t.Fatal(err)
	}
	loginRes.Body.Close()
	if loginRes.StatusCode != http.StatusSeeOther {
		t.Fatalf("/auth/login: got %d, want 303", loginRes.StatusCode)
	}
	var stateCookie *http.Cookie
	for _, c := range loginRes.Cookies() {
		if c.Name == "__Host-l4d2_panel_oidc" {
			stateCookie = c
		}
	}
	if stateCookie == nil || !stateCookie.HttpOnly || !stateCookie.Secure || stateCookie.SameSite != http.SameSiteLaxMode || stateCookie.Path != "/" || stateCookie.Domain != "" || stateCookie.MaxAge != 600 {
		t.Fatalf("unexpected state cookie: %+v", stateCookie)
	}

	authzRes, err := stepClient.Get(loginRes.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	authzRes.Body.Close()
	if authzRes.StatusCode != http.StatusFound {
		t.Fatalf("/authorize: got %d", authzRes.StatusCode)
	}

	cbRes, err := stepClient.Get(authzRes.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	cbRes.Body.Close()
	if cbRes.StatusCode != http.StatusSeeOther || cbRes.Header.Get("Location") != "/" {
		t.Fatalf("/auth/callback: %d location=%q", cbRes.StatusCode, cbRes.Header.Get("Location"))
	}
	var sessionCookie, clearedState *http.Cookie
	for _, c := range cbRes.Cookies() {
		switch c.Name {
		case "__Host-l4d2_panel_session":
			sessionCookie = c
		case "__Host-l4d2_panel_oidc":
			clearedState = c
		}
	}
	if sessionCookie == nil || !sessionCookie.HttpOnly || !sessionCookie.Secure || sessionCookie.SameSite != http.SameSiteLaxMode || sessionCookie.Path != "/" || sessionCookie.Domain != "" || sessionCookie.MaxAge != 28800 {
		t.Fatalf("unexpected session cookie: %+v", sessionCookie)
	}
	if clearedState == nil || clearedState.MaxAge != -1 {
		t.Fatalf("state cookie not cleared: %+v", clearedState)
	}

	// Authenticated /api/auth and /api/status and unknown API -> 404 JSON
	authRes, err := stepClient.Get(origin + "/api/auth")
	if err != nil {
		t.Fatal(err)
	}
	authBody, _ := io.ReadAll(authRes.Body)
	authRes.Body.Close()
	if authRes.StatusCode != http.StatusOK || !strings.Contains(string(authBody), `"mode":"oidc"`) || !strings.Contains(string(authBody), `"authenticated":true`) {
		t.Fatalf("authenticated /api/auth: %d %s", authRes.StatusCode, authBody)
	}

	statusRes, err := stepClient.Get(origin + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	statusRes.Body.Close()
	if statusRes.StatusCode != http.StatusOK {
		t.Fatalf("authenticated /api/status: %d", statusRes.StatusCode)
	}

	unknownAPI, err := stepClient.Get(origin + "/api")
	if err != nil {
		t.Fatal(err)
	}
	unknownBody, _ := io.ReadAll(unknownAPI.Body)
	unknownAPI.Body.Close()
	if unknownAPI.StatusCode != http.StatusNotFound || !strings.Contains(string(unknownBody), "API endpoint not found") {
		t.Fatalf("authenticated /api: %d %s", unknownAPI.StatusCode, unknownBody)
	}

	// Both SSE streams connect and emit initial events, then terminate upon logout revocation
	eventsRes, err := stepClient.Get(origin + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	defer eventsRes.Body.Close()
	if eventsRes.StatusCode != http.StatusOK || eventsRes.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("/api/events: %d Cache-Control=%q", eventsRes.StatusCode, eventsRes.Header.Get("Cache-Control"))
	}
	eventsScanner := bufio.NewScanner(eventsRes.Body)
	if !eventsScanner.Scan() || !strings.HasPrefix(eventsScanner.Text(), "event: status") {
		t.Fatalf("expected initial status event, got %q (err=%v)", eventsScanner.Text(), eventsScanner.Err())
	}

	wsRes, err := stepClient.Get(origin + "/api/workshop/events")
	if err != nil {
		t.Fatal(err)
	}
	defer wsRes.Body.Close()
	if wsRes.StatusCode != http.StatusOK {
		t.Fatalf("/api/workshop/events: %d", wsRes.StatusCode)
	}
	wsScanner := bufio.NewScanner(wsRes.Body)
	if !wsScanner.Scan() || !strings.HasPrefix(wsScanner.Text(), "event: snapshot") {
		t.Fatalf("expected initial workshop snapshot event, got %q (err=%v)", wsScanner.Text(), wsScanner.Err())
	}

	// Cross-origin POST /auth/logout -> 403 and session still works
	for _, tc := range []struct{ origin, site string }{
		{"", "same-origin"},
		{"https://evil.example", "cross-site"},
		{origin, "cross-site"},
		{"http://" + originAuthority, "same-origin"},
	} {
		req, _ := http.NewRequest(http.MethodPost, origin+"/auth/logout", nil)
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		if tc.site != "" {
			req.Header.Set("Sec-Fetch-Site", tc.site)
		}
		res, err := stepClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("bad logout (%q, %q): got %d, want 403", tc.origin, tc.site, res.StatusCode)
		}
	}
	stillValid, err := stepClient.Get(origin + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	stillValid.Body.Close()
	if stillValid.StatusCode != http.StatusOK {
		t.Fatalf("session lost after rejected logout: %d", stillValid.StatusCode)
	}

	// Configure public leaderboard with authenticated session, test public/MOTD isolation, then disable
	pubPayload, _ := json.Marshal(publicSettings{
		Enabled:      true,
		PanelHost:    originAuthority,
		PublicHost:   "scores.example",
		Scheme:       "https",
		MOTDHTTPHost: "motd.example",
	})
	pubReq, _ := http.NewRequest(http.MethodPost, origin+"/api/public-settings", bytes.NewReader(pubPayload))
	pubReq.Header.Set("Content-Type", "application/json")
	pubReq.Header.Set("Origin", origin)
	pubReq.Header.Set("Sec-Fetch-Site", "same-origin")
	pubRes, err := stepClient.Do(pubReq)
	if err != nil {
		t.Fatal(err)
	}
	pubRes.Body.Close()
	if pubRes.StatusCode != http.StatusOK {
		t.Fatalf("save public settings: %d", pubRes.StatusCode)
	}
	for _, host := range []string{"scores.example", "motd.example"} {
		r := httptest.NewRequest(http.MethodGet, "https://"+host+"/", nil)
		w := httptest.NewRecorder()
		panelHandler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("public %s /: %d", host, w.Code)
		}
		for _, pth := range []string{"/api/auth", "/auth/login", "/auth/callback", "/api/status"} {
			r = httptest.NewRequest(http.MethodGet, "https://"+host+pth, nil)
			w = httptest.NewRecorder()
			panelHandler.ServeHTTP(w, r)
			if w.Code != http.StatusNotFound {
				t.Fatalf("public %s %s: %d", host, pth, w.Code)
			}
		}
	}
	// Disable public settings again before continuing
	pubPayload, _ = json.Marshal(publicSettings{Enabled: false, PanelHost: originAuthority, PublicHost: "scores.example", Scheme: "https", MOTDHTTPHost: "motd.example"})
	pubReq, _ = http.NewRequest(http.MethodPost, origin+"/api/public-settings", bytes.NewReader(pubPayload))
	pubReq.Header.Set("Content-Type", "application/json")
	pubReq.Header.Set("Origin", origin)
	pubReq.Header.Set("Sec-Fetch-Site", "same-origin")
	pubRes, _ = stepClient.Do(pubReq)
	pubRes.Body.Close()

	// Watch both SSE streams terminate on same-origin logout
	eventsEnded := make(chan error, 1)
	go func() {
		for eventsScanner.Scan() {
		}
		eventsEnded <- eventsScanner.Err()
	}()
	wsEnded := make(chan error, 1)
	go func() {
		for wsScanner.Scan() {
		}
		wsEnded <- wsScanner.Err()
	}()

	logoutReq, _ := http.NewRequest(http.MethodPost, origin+"/auth/logout", nil)
	logoutReq.Header.Set("Origin", origin)
	logoutReq.Header.Set("Sec-Fetch-Site", "same-origin")
	logoutRes, err := stepClient.Do(logoutReq)
	if err != nil {
		t.Fatal(err)
	}
	logoutRes.Body.Close()
	if logoutRes.StatusCode != http.StatusSeeOther || logoutRes.Header.Get("Location") != "/" {
		t.Fatalf("logout: %d location=%q", logoutRes.StatusCode, logoutRes.Header.Get("Location"))
	}
	for _, ch := range []chan error{eventsEnded, wsEnded} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("SSE stream did not terminate after session revocation")
		}
	}

	// Old cookie explicitly replayed -> 401
	replayReq, _ := http.NewRequest(http.MethodGet, origin+"/api/status", nil)
	replayReq.AddCookie(sessionCookie)
	replayRes, err := anonClient.Do(replayReq)
	if err != nil {
		t.Fatal(err)
	}
	replayRes.Body.Close()
	if replayRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("old session cookie after logout: %d", replayRes.StatusCode)
	}

	// Negative / edge flows
	hasSessionCookie := func(res *http.Response) bool {
		for _, c := range res.Cookies() {
			if c.Name == "__Host-l4d2_panel_session" && c.Value != "" && c.MaxAge > 0 {
				return true
			}
		}
		return false
	}

	// 1. Wrong/missing state cookie and replay -> /?login=invalid without calling /token
	idp.mu.Lock()
	callsBefore := idp.tokenEndpointCalled
	idp.mu.Unlock()

	c1, _ := newBrowserClient(false)
	lr, _ := c1.Get(origin + "/auth/login")
	lr.Body.Close()
	ar, _ := c1.Get(lr.Header.Get("Location"))
	ar.Body.Close()
	cbURL := ar.Header.Get("Location")

	// Missing state cookie
	noCookieRes, _ := anonClient.Get(cbURL)
	noCookieRes.Body.Close()
	if noCookieRes.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(noCookieRes) {
		t.Fatalf("missing state cookie: %d %q", noCookieRes.StatusCode, noCookieRes.Header.Get("Location"))
	}
	// Wrong state cookie (must not consume c1's valid transaction!)
	wrongCookieReq, _ := http.NewRequest(http.MethodGet, cbURL, nil)
	wrongCookieReq.AddCookie(&http.Cookie{Name: "__Host-l4d2_panel_oidc", Value: "different-state"})
	wrongCookieRes, _ := anonClient.Do(wrongCookieReq)
	wrongCookieRes.Body.Close()
	if wrongCookieRes.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(wrongCookieRes) {
		t.Fatalf("wrong state cookie: %d %q", wrongCookieRes.StatusCode, wrongCookieRes.Header.Get("Location"))
	}
	idp.mu.Lock()
	callsAfter := idp.tokenEndpointCalled
	idp.mu.Unlock()
	if callsAfter != callsBefore {
		t.Fatalf("token endpoint was called on mismatched state cookie")
	}

	// c1's own valid callback still succeeds (wasn't consumed by attacker), and replay fails
	validCB, _ := c1.Get(cbURL)
	validCB.Body.Close()
	if validCB.Header.Get("Location") != "/" || !hasSessionCookie(validCB) {
		t.Fatalf("valid callback after unmatched probe failed: %d %q", validCB.StatusCode, validCB.Header.Get("Location"))
	}
	// Re-send same callback with the state cookie manually re-attached -> replay -> /?login=invalid
	replayCBReq, _ := http.NewRequest(http.MethodGet, cbURL, nil)
	for _, c := range lr.Cookies() {
		if c.Name == "__Host-l4d2_panel_oidc" {
			replayCBReq.AddCookie(c)
		}
	}
	replayCBRes, _ := anonClient.Do(replayCBReq)
	replayCBRes.Body.Close()
	if replayCBRes.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(replayCBRes) {
		t.Fatalf("replayed callback: %d %q", replayCBRes.StatusCode, replayCBRes.Header.Get("Location"))
	}

	// Helper to run one full redirect flow with stepClient stopping before final redirect follow
	runFlow := func() *http.Response {
		t.Helper()
		fc, _ := newBrowserClient(false)
		r1, err := fc.Get(origin + "/auth/login")
		if err != nil {
			t.Fatal(err)
		}
		r1.Body.Close()
		if r1.StatusCode != http.StatusSeeOther || !strings.HasPrefix(r1.Header.Get("Location"), idp.server.URL) {
			return r1
		}
		r2, err := fc.Get(r1.Header.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		r2.Body.Close()
		r3, err := fc.Get(r2.Header.Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		r3.Body.Close()
		return r3
	}

	// 2. Cancelled & provider errors
	idp.mu.Lock()
	idp.nextError = "access_denied"
	idp.mu.Unlock()
	if res := runFlow(); res.Header.Get("Location") != "/?login=cancelled" || hasSessionCookie(res) {
		t.Fatalf("access_denied: %q", res.Header.Get("Location"))
	}

	idp.mu.Lock()
	idp.nextError = "server_error"
	idp.mu.Unlock()
	if res := runFlow(); res.Header.Get("Location") != "/?login=unavailable" || hasSessionCookie(res) {
		t.Fatalf("server_error: %q", res.Header.Get("Location"))
	}

	// 3. Valid but unlisted subject -> /?login=denied
	idp.mu.Lock()
	idp.nextSubject = "unlisted-user"
	idp.mu.Unlock()
	if res := runFlow(); res.Header.Get("Location") != "/?login=denied" || hasSessionCookie(res) {
		t.Fatalf("unlisted subject: %q", res.Header.Get("Location"))
	}

	// 4. Token claim & signature failures -> /?login=invalid
	idp.mu.Lock()
	idp.nextSubject = "operator-1"
	idp.nextIssuer = "https://other-issuer.example"
	idp.mu.Unlock()
	if res := runFlow(); res.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(res) {
		t.Fatalf("wrong issuer: %q", res.Header.Get("Location"))
	}

	idp.mu.Lock()
	idp.nextIssuer = ""
	idp.nextAudience = []string{clientID, "other-aud"}
	idp.mu.Unlock()
	if res := runFlow(); res.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(res) {
		t.Fatalf("extra audience: %q", res.Header.Get("Location"))
	}

	wrongAZP := "other-client"
	idp.mu.Lock()
	idp.nextAudience = nil
	idp.nextAZP = &wrongAZP
	idp.mu.Unlock()
	if res := runFlow(); res.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(res) {
		t.Fatalf("wrong azp: %q", res.Header.Get("Location"))
	}

	idp.mu.Lock()
	idp.nextAZP = nil
	idp.overrideNonce = "wrong-nonce"
	idp.mu.Unlock()
	if res := runFlow(); res.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(res) {
		t.Fatalf("wrong nonce: %q", res.Header.Get("Location"))
	}

	idp.mu.Lock()
	idp.overrideNonce = ""
	idp.useAltKey = true
	idp.mu.Unlock()
	if res := runFlow(); res.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(res) {
		t.Fatalf("wrong signing key: %q", res.Header.Get("Location"))
	}
	idp.mu.Lock()
	idp.useAltKey = false
	idp.mu.Unlock()

	// 5. Expired transaction and expired session via mutex expiry mutation
	fc, _ := newBrowserClient(false)
	lr, _ = fc.Get(origin + "/auth/login")
	lr.Body.Close()
	ar, _ = fc.Get(lr.Header.Get("Location"))
	ar.Body.Close()
	auth.oidc.txMu.Lock()
	for k, tx := range auth.oidc.txs {
		tx.expiresAt = time.Now().Add(-time.Minute)
		auth.oidc.txs[k] = tx
	}
	auth.oidc.txMu.Unlock()
	expCB, _ := fc.Get(ar.Header.Get("Location"))
	expCB.Body.Close()
	if expCB.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(expCB) {
		t.Fatalf("expired transaction: %q", expCB.Header.Get("Location"))
	}

	// Expire a valid session directly
	okRes := runFlow()
	if okRes.Header.Get("Location") != "/" || !hasSessionCookie(okRes) {
		t.Fatalf("expected valid login before session expiry test: %q", okRes.Header.Get("Location"))
	}
	var expSessCookie *http.Cookie
	for _, c := range okRes.Cookies() {
		if c.Name == "__Host-l4d2_panel_session" {
			expSessCookie = c
		}
	}
	auth.oidc.sessMu.Lock()
	if s, ok := auth.oidc.sessions[expSessCookie.Value]; ok {
		s.expiresAt = time.Now().Add(-time.Minute)
	}
	auth.oidc.sessMu.Unlock()
	expReq, _ := http.NewRequest(http.MethodGet, origin+"/api/status", nil)
	expReq.AddCookie(expSessCookie)
	expStatus, _ := anonClient.Do(expReq)
	expStatus.Body.Close()
	if expStatus.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired session: got %d, want 401", expStatus.StatusCode)
	}

	// 6. Unavailable discovery on fresh instance -> /?login=unavailable, /api/status stays 401 with Basic creds, then recovers when discovery returns
	idp.mu.Lock()
	idp.discoveryDown = true
	idp.mu.Unlock()

	auth2, _, err := loadPanelAuth(func(key string) string {
		switch key {
		case "PANEL_PASSWORD":
			return "fallback-secret"
		case "PANEL_OIDC_ISSUER":
			return idp.server.URL
		case "PANEL_OIDC_CLIENT_ID":
			return clientID
		case "PANEL_OIDC_CLIENT_SECRET":
			return clientSecret
		case "PANEL_OIDC_ALLOWED_SUBJECTS":
			return "operator-1"
		case "PANEL_OIDC_ORIGIN":
			return origin
		default:
			return ""
		}
	}, idp.server.Client())
	if err != nil {
		t.Fatal(err)
	}
	panelServer.Config.Handler = p.handler(auth2)

	downRes, _ := anonClient.Get(origin + "/auth/login")
	downRes.Body.Close()
	if downRes.StatusCode != http.StatusSeeOther || downRes.Header.Get("Location") != "/?login=unavailable" {
		t.Fatalf("discovery down: %d %q", downRes.StatusCode, downRes.Header.Get("Location"))
	}
	basicAttempt, _ := http.NewRequest(http.MethodGet, origin+"/api/status", nil)
	basicAttempt.SetBasicAuth("admin", "fallback-secret")
	basicRes, _ := anonClient.Do(basicAttempt)
	basicRes.Body.Close()
	if basicRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Basic fallback during OIDC outage: %d", basicRes.StatusCode)
	}

	idp.mu.Lock()
	idp.discoveryDown = false
	idp.mu.Unlock()
	recovered := runFlow()
	if recovered.Header.Get("Location") != "/" || !hasSessionCookie(recovered) {
		t.Fatalf("recovery after discovery restored: %d %q", recovered.StatusCode, recovered.Header.Get("Location"))
	}

	// 7. Discovery token_endpoint_auth_methods_supported modes (post, omitted, empty, unsupported-only)
	testDiscoveryMode := func(methods []string, omitted bool, expectedStyle string, wantSuccess bool) {
		t.Helper()
		idp.mu.Lock()
		idp.authMethods = methods
		idp.authMethodsOmitted = omitted
		idp.expectedAuthStyle = expectedStyle
		idp.mu.Unlock()
		a, _, err := loadPanelAuth(func(key string) string {
			switch key {
			case "PANEL_OIDC_ISSUER":
				return idp.server.URL
			case "PANEL_OIDC_CLIENT_ID":
				return clientID
			case "PANEL_OIDC_CLIENT_SECRET":
				return clientSecret
			case "PANEL_OIDC_ALLOWED_SUBJECTS":
				return "operator-1"
			case "PANEL_OIDC_ORIGIN":
				return origin
			default:
				return ""
			}
		}, idp.server.Client())
		if err != nil {
			t.Fatal(err)
		}
		panelServer.Config.Handler = p.handler(a)
		res := runFlow()
		if wantSuccess {
			if res.Header.Get("Location") != "/" || !hasSessionCookie(res) {
				t.Fatalf("expected login success, got %q", res.Header.Get("Location"))
			}
		} else {
			if res.Header.Get("Location") != "/?login=unavailable" || hasSessionCookie(res) {
				t.Fatalf("expected /?login=unavailable, got %q", res.Header.Get("Location"))
			}
		}
	}

	testDiscoveryMode([]string{"client_secret_post"}, false, "post", true)
	testDiscoveryMode(nil, true, "basic", true)
	testDiscoveryMode([]string{}, false, "basic", false)
	testDiscoveryMode([]string{"private_key_jwt"}, false, "basic", false)

	// 8. Empty PANEL_OIDC_ALLOWED_SUBJECTS allows any valid authenticated OIDC subject
	idp.mu.Lock()
	idp.authMethods = nil
	idp.authMethodsOmitted = false
	idp.expectedAuthStyle = "basic"
	idp.nextSubject = "any-valid-oidc-user"
	idp.mu.Unlock()
	openAuth, _, err := loadPanelAuth(func(key string) string {
		switch key {
		case "PANEL_OIDC_ISSUER":
			return idp.server.URL
		case "PANEL_OIDC_CLIENT_ID":
			return clientID
		case "PANEL_OIDC_CLIENT_SECRET":
			return clientSecret
		case "PANEL_OIDC_ORIGIN":
			return origin
		default:
			return ""
		}
	}, idp.server.Client())
	if err != nil {
		t.Fatal(err)
	}
	panelServer.Config.Handler = p.handler(openAuth)
	if res := runFlow(); res.Header.Get("Location") != "/" || !hasSessionCookie(res) {
		t.Fatalf("empty allowed subjects should permit valid user, got %q", res.Header.Get("Location"))
	}
	idp.mu.Lock()
	idp.nextIssuer = "https://wrong-issuer.example"
	idp.mu.Unlock()
	if res := runFlow(); res.Header.Get("Location") != "/?login=invalid" || hasSessionCookie(res) {
		t.Fatalf("invalid issuer with empty allowed subjects: %q", res.Header.Get("Location"))
	}
}
