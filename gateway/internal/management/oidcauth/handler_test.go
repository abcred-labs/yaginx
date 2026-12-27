package oidcauth

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-jose/go-jose/v4"
	"yaginx-gateway/internal/auth"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/oidc"
)

type memOIDCStore struct {
	settings  oidc.Settings
	accounts  map[string]management.Account
	nextID    int64
	sessions  int64
}

func newMemOIDCStore() *memOIDCStore {
	return &memOIDCStore{
		settings: oidc.DefaultSettings(),
		accounts: map[string]management.Account{},
		nextID:   1,
	}
}

func (m *memOIDCStore) GetOIDCSettings(context.Context) (oidc.Settings, error) {
	return m.settings, nil
}

func (m *memOIDCStore) SetOIDCSettings(_ context.Context, s oidc.Settings) error {
	m.settings = s
	return nil
}

func (m *memOIDCStore) EnsureOIDCAccount(_ context.Context, email string, autoCreate bool) (management.Account, error) {
	key := strings.ToLower(strings.TrimSpace(email))
	if a, ok := m.accounts[key]; ok {
		return a, nil
	}
	if !autoCreate {
		return management.Account{}, management.ErrNotFound
	}
	a := management.Account{ID: m.nextID, Email: key}
	m.nextID++
	m.accounts[key] = a
	return a, nil
}

func (m *memOIDCStore) CreateAccountSession(context.Context, int64, []byte, bool, string, string, time.Duration, time.Duration) (int64, error) {
	m.sessions++
	return m.sessions, nil
}

func startMockIdP(t *testing.T) (*httptest.Server, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var srv *httptest.Server
	pollCount := 0
	var lastNonce string
	sign := func(claims map[string]any) string {
		signer, err := jose.NewSigner(jose.SigningKey{
			Algorithm: jose.RS256,
			Key:       jose.JSONWebKey{Key: key, KeyID: "k1", Algorithm: string(jose.RS256), Use: "sig"},
		}, (&jose.SignerOptions{}).WithType("JWT"))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(claims)
		obj, err := signer.Sign(raw)
		if err != nil {
			t.Fatal(err)
		}
		s, _ := obj.CompactSerialize()
		return s
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                   srv.URL + "/",
			"authorization_endpoint":                   srv.URL + "/authorize",
			"token_endpoint":                           srv.URL + "/token",
			"userinfo_endpoint":                        srv.URL + "/userinfo",
			"device_authorization_endpoint":            srv.URL + "/device",
			"jwks_uri":                                 srv.URL + "/jwks",
			"grant_types_supported":                    []string{"urn:ietf:params:oauth:grant-type:device_code", "authorization_code"},
			"code_challenge_methods_supported":         []string{"S256"},
			"authorization_response_iss_parameter_supported": true,
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{
			Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: string(jose.RS256), Use: "sig"}},
		})
	})
	mux.HandleFunc("/device", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_code":               "dc-1",
			"user_code":                 "WXYZ-1234",
			"verification_uri":          srv.URL + "/verify",
			"verification_uri_complete": srv.URL + "/verify?user_code=WXYZ-1234",
			"expires_in":                300,
			"interval":                  1,
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("grant_type") == "urn:ietf:params:oauth:grant-type:device_code" {
			pollCount++
			if pollCount == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
				return
			}
		}
		claims := map[string]any{
			"iss": srv.URL + "/",
			"sub": "u-100",
			"aud": "yaginx-console",
			"exp": time.Now().Add(5 * time.Minute).Unix(),
			"iat": time.Now().Unix(),
		}
		if r.FormValue("grant_type") == "authorization_code" && lastNonce != "" {
			claims["nonce"] = lastNonce
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "opaque-tok",
			"token_type":   "Bearer",
			"id_token":     sign(claims),
			"expires_in":   300,
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sub":            "u-100",
			"email":          "ops@example.test",
			"email_verified": true,
			"role":           "yaginx-admin",
		})
	})
	mux.HandleFunc("/capture-nonce", func(w http.ResponseWriter, r *http.Request) {
		lastNonce = r.URL.Query().Get("nonce")
		w.WriteHeader(http.StatusOK)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, key
}

func TestMultiProviderDeviceAndAuthCodeFlows(t *testing.T) {
	idp, _ := startMockIdP(t)
	store := newMemOIDCStore()
	client := oidc.NewClient()
	client.AllowLoopbackForTests = true
	keys := auth.Keys{
		Current: []byte("0123456789abcdef0123456789abcdef"),
		Session: 10 * time.Minute,
	}

	h := &Handler{
		Store:  store,
		Flows:  oidc.NewMemoryFlowStore(),
		Client: client,
		Keys:   func() auth.Keys { return keys },
	}
	r := chi.NewRouter()
	r.Route("/api", func(r chi.Router) {
		h.PublicRoutes(r)
		h.AuthenticatedRoutes(r)
	})

	// 1. Default GET returns disabled Feinian IDS preset.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/system_setting/oidc", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"feinian-ids"`) {
		t.Fatalf("expected default feinian-ids preset, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Save two providers (feinian-ids + custom-idp).
	saveBody := map[string]any{
		"hidePasswordLogin": false,
		"providers": []map[string]any{
			{
				"id": "feinian-ids", "preset": "feinian-ids", "enabled": true,
				"providerName": "Feinian IDS", "issuer": idp.URL, "clientId": "yaginx-console",
				"scopes": []string{"openid", "email", "roles"}, "loginMode": "both",
				"publicBaseUrl": "https://gw.example.test", "accessPolicy": "allowlist",
				"allowedRoles": []string{"yaginx-admin"},
			},
			{
				"id": "custom-idp", "preset": "custom", "enabled": true,
				"providerName": "Custom IdP", "issuer": idp.URL, "clientId": "yaginx-console",
				"scopes": []string{"openid", "email"}, "loginMode": "device",
				"accessPolicy": "allowlist", "allowedEmails": []string{"ops@example.test"},
			},
		},
	}
	rawSave, _ := json.Marshal(saveBody)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/system_setting/oidc", bytes.NewReader(rawSave)))
	if rec.Code != http.StatusOK {
		t.Fatalf("SaveSettings failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. auth_methods exposes both enabled providers.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/account/auth_methods", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"custom-idp"`) {
		t.Fatalf("unexpected auth_methods: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Device Flow on plain HTTP LAN IP sets non-Secure cookies and completes login.
	startReq := httptest.NewRequest(http.MethodPost, "http://10.11.12.18:9090/api/account/oidc/device/start", strings.NewReader(`{"providerId":"custom-idp","remember":true}`))
	startReq.Host = "10.11.12.18:9090"
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, startReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("DeviceStart failed: %d %s", rec.Code, rec.Body.String())
	}
	var startEnv struct {
		Data DeviceStartResponse `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &startEnv)
	txCookies := rec.Result().Cookies()
	if len(txCookies) != 1 || txCookies[0].Secure {
		t.Fatalf("expected non-Secure tx cookie on plain HTTP LAN IP, got %#v", txCookies)
	}

	// Poll 1 -> pending (HTTP 200)
	pollReq1 := httptest.NewRequest(http.MethodPost, "http://10.11.12.18:9090/api/account/oidc/device/poll", strings.NewReader(`{"pollId":"`+startEnv.Data.PollID+`"}`))
	pollReq1.Host = "10.11.12.18:9090"
	pollReq1.AddCookie(txCookies[0])
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, pollReq1)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pending"`) {
		t.Fatalf("expected HTTP 200 pending, got %d %s", rec.Code, rec.Body.String())
	}

	// Poll 2 -> authenticated + cookies issued
	pollReq2 := httptest.NewRequest(http.MethodPost, "http://10.11.12.18:9090/api/account/oidc/device/poll", strings.NewReader(`{"pollId":"`+startEnv.Data.PollID+`"}`))
	pollReq2.Host = "10.11.12.18:9090"
	pollReq2.AddCookie(txCookies[0])
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, pollReq2)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"authenticated"`) {
		t.Fatalf("expected authenticated, got %d %s", rec.Code, rec.Body.String())
	}
	if store.sessions != 1 {
		t.Fatalf("expected 1 session created, got %d", store.sessions)
	}

	// 5. Auth Code PKCE + RFC 9207 iss enforcement.
	authReq := httptest.NewRequest(http.MethodPost, "https://gw.example.test/api/account/oidc/authorize", strings.NewReader(`{"providerId":"feinian-ids","redirect":"/websites"}`))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, authReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("Authorize failed: %d %s", rec.Code, rec.Body.String())
	}
	var authEnv struct {
		Data AuthorizeResponse `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &authEnv)
	authCookies := rec.Result().Cookies()
	parsedAuthURL, _ := url.Parse(authEnv.Data.AuthorizationURL)
	state := parsedAuthURL.Query().Get("state")
	nonce := parsedAuthURL.Query().Get("nonce")

	// Inform mock IdP of nonce.
	_, _ = http.Get(idp.URL + "/capture-nonce?nonce=" + url.QueryEscape(nonce))

	// Callback with matching RFC 9207 iss succeeds and redirects to /login?sso=complete.
	cbURL := "https://gw.example.test/api/account/oidc/callback?code=abc&state=" + url.QueryEscape(state) + "&iss=" + url.QueryEscape(idp.URL+"/")
	cbReq := httptest.NewRequest(http.MethodGet, cbURL, nil)
	for _, c := range authCookies {
		cbReq.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, cbReq)
	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 from callback, got %d", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.HasPrefix(loc, "/login?sso=complete") || !strings.Contains(loc, "redirect=%2Fwebsites") {
		t.Fatalf("unexpected callback redirect location: %q", loc)
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("expected Referrer-Policy: no-referrer, got %q", rec.Header().Get("Referrer-Policy"))
	}
}
