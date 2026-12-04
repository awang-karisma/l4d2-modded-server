package panel

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	oidcTransactionTTL = 10 * time.Minute
	oidcSessionTTL     = 8 * time.Hour
	oidcMaxEntries     = 1024
)

type panelAuth struct {
	basicDigest [32]byte
	oidc        *oidcLogin
}

type authStatusResponse struct {
	Mode          string `json:"mode"`
	Authenticated bool   `json:"authenticated"`
}

type oidcTransaction struct {
	nonce     string
	verifier  string
	expiresAt time.Time
}

type oidcSession struct {
	expiresAt  time.Time
	revokedCtx context.Context
	revoke     context.CancelFunc
}

type discoveryAttempt struct {
	done chan struct{}
	cfg  *oauth2.Config
	ver  *oidc.IDTokenVerifier
	err  error
}

type oidcLogin struct {
	issuer            string
	clientID          string
	clientSecret      string
	scheme            string
	origin            string
	originAuthority   string
	redirectURI       string
	secureCookie      bool
	stateCookieName   string
	sessionCookieName string
	allowedSubjects   map[string]struct{}
	client            *http.Client

	mu          sync.Mutex
	discovering *discoveryAttempt
	oauthConfig *oauth2.Config
	verifier    *oidc.IDTokenVerifier

	txMu sync.Mutex
	txs  map[string]oidcTransaction

	sessMu   sync.Mutex
	sessions map[string]*oidcSession
}

func newBasicAuth(password string) *panelAuth {
	return &panelAuth{basicDigest: sha256.Sum256([]byte(password))}
}

func newAuthHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func loadPanelAuth(getenv func(string) string, client *http.Client) (*panelAuth, string, error) {
	issuer := getenv("PANEL_OIDC_ISSUER")
	clientID := getenv("PANEL_OIDC_CLIENT_ID")
	clientSecret := getenv("PANEL_OIDC_CLIENT_SECRET")
	rawSubjects := getenv("PANEL_OIDC_ALLOWED_SUBJECTS")
	rawOrigin := getenv("PANEL_OIDC_ORIGIN")

	if issuer == "" && clientID == "" && clientSecret == "" && rawSubjects == "" && rawOrigin == "" {
		if password := getenv("PANEL_PASSWORD"); password != "" {
			return newBasicAuth(password), "", nil
		}
		generated, err := randomToken()
		if err != nil {
			return nil, "", fmt.Errorf("generate panel password: %w", err)
		}
		return newBasicAuth(generated), generated, nil
	}

	if err := validateOIDCIssuer(issuer); err != nil {
		return nil, "", err
	}
	if clientID == "" {
		return nil, "", errors.New("missing PANEL_OIDC_CLIENT_ID")
	}
	if strings.TrimSpace(clientID) == "" {
		return nil, "", errors.New("invalid PANEL_OIDC_CLIENT_ID")
	}
	if clientSecret == "" {
		return nil, "", errors.New("missing PANEL_OIDC_CLIENT_SECRET")
	}
	if strings.TrimSpace(clientSecret) == "" {
		return nil, "", errors.New("invalid PANEL_OIDC_CLIENT_SECRET")
	}
	subjects, err := parseAllowedSubjects(rawSubjects)
	if err != nil {
		return nil, "", err
	}
	scheme, origin, originAuthority, err := parseOIDCOrigin(rawOrigin)
	if err != nil {
		return nil, "", err
	}
	if client == nil {
		client = newAuthHTTPClient()
	}

	secureCookie := scheme == "https"
	stateCookieName := "l4d2_panel_oidc"
	sessionCookieName := "l4d2_panel_session"
	if secureCookie {
		stateCookieName = "__Host-l4d2_panel_oidc"
		sessionCookieName = "__Host-l4d2_panel_session"
	}

	return &panelAuth{
		oidc: &oidcLogin{
			issuer:            issuer,
			clientID:          clientID,
			clientSecret:      clientSecret,
			scheme:            scheme,
			origin:            origin,
			originAuthority:   originAuthority,
			redirectURI:       origin + "/auth/callback",
			secureCookie:      secureCookie,
			stateCookieName:   stateCookieName,
			sessionCookieName: sessionCookieName,
			allowedSubjects:   subjects,
			client:            client,
			txs:               make(map[string]oidcTransaction),
			sessions:          make(map[string]*oidcSession),
		},
	}, "", nil
}

func validateOIDCIssuer(issuer string) error {
	if issuer == "" {
		return errors.New("missing PANEL_OIDC_ISSUER")
	}
	if strings.TrimSpace(issuer) != issuer || strings.ContainsAny(issuer, "?#\\") {
		return errors.New("invalid PANEL_OIDC_ISSUER")
	}
	if !strings.HasPrefix(issuer, "https://") {
		return errors.New("invalid PANEL_OIDC_ISSUER")
	}
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil || !validAuthority(u.Host) {
		return errors.New("invalid PANEL_OIDC_ISSUER")
	}
	return nil
}

func parseAllowedSubjects(raw string) (map[string]struct{}, error) {
	if raw == "" {
		return nil, errors.New("missing PANEL_OIDC_ALLOWED_SUBJECTS")
	}
	parts := strings.Split(raw, ",")
	subjects := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		sub := strings.TrimSpace(part)
		if sub == "" {
			return nil, errors.New("invalid PANEL_OIDC_ALLOWED_SUBJECTS")
		}
		subjects[sub] = struct{}{}
	}
	return subjects, nil
}

func parseOIDCOrigin(raw string) (scheme, origin, authority string, err error) {
	if raw == "" {
		return "", "", "", errors.New("missing PANEL_OIDC_ORIGIN")
	}
	if strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "?#\\") {
		return "", "", "", errors.New("invalid PANEL_OIDC_ORIGIN")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", errors.New("invalid PANEL_OIDC_ORIGIN")
	}
	if u.Path != "" && u.Path != "/" {
		return "", "", "", errors.New("invalid PANEL_OIDC_ORIGIN")
	}
	if u.RawPath != "" && u.RawPath != "/" {
		return "", "", "", errors.New("invalid PANEL_OIDC_ORIGIN")
	}
	if !validAuthority(u.Host) {
		return "", "", "", errors.New("invalid PANEL_OIDC_ORIGIN")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !loopbackHost(u.Host) {
			return "", "", "", errors.New("invalid PANEL_OIDC_ORIGIN")
		}
	default:
		return "", "", "", errors.New("invalid PANEL_OIDC_ORIGIN")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		authority = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	} else {
		authority = host
	}
	return u.Scheme, u.Scheme + "://" + authority, authority, nil
}

func randomToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func validProviderEndpointURL(raw string) bool {
	if raw == "" || strings.TrimSpace(raw) != raw || strings.Contains(raw, "#") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Opaque == "" && u.User == nil && u.Fragment == "" && validAuthority(u.Host)
}

func (o *oidcLogin) ensureDiscovered(ctx context.Context) (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	o.mu.Lock()
	if o.oauthConfig != nil && o.verifier != nil {
		cfg, ver := o.oauthConfig, o.verifier
		o.mu.Unlock()
		return cfg, ver, nil
	}
	if attempt := o.discovering; attempt != nil {
		o.mu.Unlock()
		select {
		case <-attempt.done:
			return attempt.cfg, attempt.ver, attempt.err
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	attempt := &discoveryAttempt{done: make(chan struct{})}
	o.discovering = attempt
	o.mu.Unlock()

	go func() {
		cfg, ver, err := o.discover()
		o.mu.Lock()
		if err == nil {
			o.oauthConfig = cfg
			o.verifier = ver
		}
		o.discovering = nil
		o.mu.Unlock()
		attempt.cfg = cfg
		attempt.ver = ver
		attempt.err = err
		close(attempt.done)
	}()

	select {
	case <-attempt.done:
		return attempt.cfg, attempt.ver, attempt.err
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

func (o *oidcLogin) discover() (*oauth2.Config, *oidc.IDTokenVerifier, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	oidcCtx := oidc.ClientContext(ctx, o.client)
	provider, err := oidc.NewProvider(oidcCtx, o.issuer)
	if err != nil {
		return nil, nil, errors.New("oidc discovery failed")
	}
	var meta struct {
		Issuer           string          `json:"issuer"`
		JWKSURI          string          `json:"jwks_uri"`
		TokenAuthMethods json.RawMessage `json:"token_endpoint_auth_methods_supported"`
	}
	if err := provider.Claims(&meta); err != nil {
		return nil, nil, errors.New("oidc discovery metadata invalid")
	}
	if meta.Issuer != o.issuer {
		return nil, nil, errors.New("oidc discovery issuer mismatch")
	}
	ep := provider.Endpoint()
	if !validProviderEndpointURL(ep.AuthURL) || !validProviderEndpointURL(ep.TokenURL) || !validProviderEndpointURL(meta.JWKSURI) {
		return nil, nil, errors.New("oidc discovery endpoints invalid")
	}

	authStyle := oauth2.AuthStyleInHeader
	if len(meta.TokenAuthMethods) > 0 {
		var methods []string
		if err := json.Unmarshal(meta.TokenAuthMethods, &methods); err != nil || len(methods) == 0 {
			return nil, nil, errors.New("oidc discovery token auth methods invalid")
		}
		switch {
		case slices.Contains(methods, "client_secret_basic"):
			authStyle = oauth2.AuthStyleInHeader
		case slices.Contains(methods, "client_secret_post"):
			authStyle = oauth2.AuthStyleInParams
		default:
			return nil, nil, errors.New("oidc discovery token auth methods unsupported")
		}
	}

	cfg := &oauth2.Config{
		ClientID:     o.clientID,
		ClientSecret: o.clientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:   ep.AuthURL,
			TokenURL:  ep.TokenURL,
			AuthStyle: authStyle,
		},
		RedirectURL: o.redirectURI,
		Scopes:      []string{oidc.ScopeOpenID},
	}
	verifier := provider.Verifier(&oidc.Config{ClientID: o.clientID})
	return cfg, verifier, nil
}

func (o *oidcLogin) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   o.secureCookie,
		SameSite: http.SameSiteLaxMode,
	})
}

func (o *oidcLogin) lookupSession(r *http.Request) (*oidcSession, bool) {
	c, err := r.Cookie(o.sessionCookieName)
	if err != nil || c.Value == "" {
		return nil, false
	}
	now := time.Now()
	o.sessMu.Lock()
	defer o.sessMu.Unlock()
	sess, ok := o.sessions[c.Value]
	if !ok {
		return nil, false
	}
	if !now.Before(sess.expiresAt) {
		sess.revoke()
		delete(o.sessions, c.Value)
		return nil, false
	}
	return sess, true
}

func (o *oidcLogin) sessionContext(parent context.Context, sess *oidcSession) (context.Context, func()) {
	ctx, cancelDeadline := context.WithDeadline(parent, sess.expiresAt)
	stopAfter := context.AfterFunc(sess.revokedCtx, cancelDeadline)
	return ctx, func() {
		stopAfter()
		cancelDeadline()
	}
}

func (o *oidcLogin) handleLogin(w http.ResponseWriter, r *http.Request) {
	if _, ok := o.lookupSession(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	cfg, _, err := o.ensureDiscovered(r.Context())
	if err != nil {
		http.Redirect(w, r, "/?login=unavailable", http.StatusSeeOther)
		return
	}

	state, err := randomToken()
	if err != nil {
		http.Redirect(w, r, "/?login=unavailable", http.StatusSeeOther)
		return
	}
	nonce, err := randomToken()
	if err != nil {
		http.Redirect(w, r, "/?login=unavailable", http.StatusSeeOther)
		return
	}
	pkceVerifier := oauth2.GenerateVerifier()

	var oldState string
	if c, err := r.Cookie(o.stateCookieName); err == nil {
		oldState = c.Value
	}

	now := time.Now()
	o.txMu.Lock()
	if oldState != "" {
		delete(o.txs, oldState)
	}
	for k, tx := range o.txs {
		if !now.Before(tx.expiresAt) {
			delete(o.txs, k)
		}
	}
	if len(o.txs) >= oidcMaxEntries {
		o.txMu.Unlock()
		http.Redirect(w, r, "/?login=unavailable", http.StatusSeeOther)
		return
	}
	o.txs[state] = oidcTransaction{
		nonce:     nonce,
		verifier:  pkceVerifier,
		expiresAt: now.Add(oidcTransactionTTL),
	}
	o.txMu.Unlock()

	o.setCookie(w, o.stateCookieName, state, int(oidcTransactionTTL.Seconds()))
	authURL := cfg.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(pkceVerifier))
	http.Redirect(w, r, authURL, http.StatusSeeOther)
}

func (o *oidcLogin) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	states := q["state"]
	codes := q["code"]
	errs := q["error"]
	if len(states) != 1 || states[0] == "" {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}
	hasCode := len(codes) == 1 && codes[0] != "" && len(errs) == 0
	hasErr := len(errs) == 1 && errs[0] != "" && len(codes) == 0
	if !hasCode && !hasErr {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}

	state := states[0]
	stateCookie, err := r.Cookie(o.stateCookieName)
	if err != nil || stateCookie.Value == "" || subtle.ConstantTimeCompare([]byte(stateCookie.Value), []byte(state)) != 1 {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}

	now := time.Now()
	o.txMu.Lock()
	tx, ok := o.txs[state]
	delete(o.txs, state)
	o.txMu.Unlock()

	o.setCookie(w, o.stateCookieName, "", -1)
	if !ok || !now.Before(tx.expiresAt) {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}

	if hasErr {
		if errs[0] == "access_denied" {
			http.Redirect(w, r, "/?login=cancelled", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/?login=unavailable", http.StatusSeeOther)
		return
	}

	cfg, verifier, err := o.ensureDiscovered(r.Context())
	if err != nil {
		http.Redirect(w, r, "/?login=unavailable", http.StatusSeeOther)
		return
	}

	exCtx := context.WithValue(r.Context(), oauth2.HTTPClient, o.client)
	token, err := cfg.Exchange(exCtx, codes[0], oauth2.VerifierOption(tx.verifier))
	if err != nil {
		http.Redirect(w, r, "/?login=unavailable", http.StatusSeeOther)
		return
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}
	idToken, err := verifier.Verify(oidc.ClientContext(r.Context(), o.client), rawIDToken)
	if err != nil {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}
	if idToken.Issuer != o.issuer || len(idToken.Audience) != 1 || idToken.Audience[0] != o.clientID || idToken.Subject == "" {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}
	var claims struct {
		Nonce string  `json:"nonce"`
		AZP   *string `json:"azp"`
	}
	if err := idToken.Claims(&claims); err != nil {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}
	if claims.AZP != nil && *claims.AZP != o.clientID {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(tx.nonce)) != 1 {
		http.Redirect(w, r, "/?login=invalid", http.StatusSeeOther)
		return
	}
	if _, allowed := o.allowedSubjects[idToken.Subject]; !allowed {
		http.Redirect(w, r, "/?login=denied", http.StatusSeeOther)
		return
	}

	sessionID, err := randomToken()
	if err != nil {
		http.Redirect(w, r, "/?login=unavailable", http.StatusSeeOther)
		return
	}

	var oldSessionID string
	if c, err := r.Cookie(o.sessionCookieName); err == nil {
		oldSessionID = c.Value
	}

	sessCtx, revoke := context.WithCancel(context.Background())
	now = time.Now()
	o.sessMu.Lock()
	if oldSessionID != "" {
		if old, exists := o.sessions[oldSessionID]; exists {
			old.revoke()
			delete(o.sessions, oldSessionID)
		}
	}
	for id, s := range o.sessions {
		if !now.Before(s.expiresAt) {
			s.revoke()
			delete(o.sessions, id)
		}
	}
	if len(o.sessions) >= oidcMaxEntries {
		o.sessMu.Unlock()
		revoke()
		http.Redirect(w, r, "/?login=unavailable", http.StatusSeeOther)
		return
	}
	o.sessions[sessionID] = &oidcSession{
		expiresAt:  now.Add(oidcSessionTTL),
		revokedCtx: sessCtx,
		revoke:     revoke,
	}
	o.sessMu.Unlock()

	o.setCookie(w, o.sessionCookieName, sessionID, int(oidcSessionTTL.Seconds()))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (o *oidcLogin) matchesConfiguredOrigin(raw string) bool {
	if raw == "" || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "?#\\") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" || u.User != nil || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Scheme == o.scheme && equalAuthority(u.Host, o.originAuthority)
}

func (o *oidcLogin) handleLogout(w http.ResponseWriter, r *http.Request) {
	for _, site := range r.Header.Values("Sec-Fetch-Site") {
		if site != "same-origin" {
			writeError(w, http.StatusForbidden, "cross-origin requests are not allowed")
			return
		}
	}
	origins := r.Header.Values("Origin")
	if len(origins) != 1 || !o.matchesConfiguredOrigin(origins[0]) {
		writeError(w, http.StatusForbidden, "cross-origin requests are not allowed")
		return
	}
	if c, err := r.Cookie(o.sessionCookieName); err == nil && c.Value != "" {
		o.sessMu.Lock()
		if sess, ok := o.sessions[c.Value]; ok {
			sess.revoke()
			delete(o.sessions, c.Value)
		}
		o.sessMu.Unlock()
	}
	o.setCookie(w, o.sessionCookieName, "", -1)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}
