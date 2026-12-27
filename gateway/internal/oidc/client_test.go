package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

type mockOIDCServer struct {
	server           *httptest.Server
	key              *rsa.PrivateKey
	kid              string
	trailingSlashIss bool
	userInfoSub      string
	userInfoEmail    string
	userInfoVerified bool
	userInfoRole     any
	devicePolls      int
	jwksFetches      int
	badVerifURI      string
}

func newMockOIDCServer(t *testing.T, trailingSlash bool) *mockOIDCServer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	m := &mockOIDCServer{
		key:              key,
		kid:              "k1",
		trailingSlashIss: trailingSlash,
		userInfoSub:      "user-1",
		userInfoEmail:    "Admin@Example.Test",
		userInfoVerified: true,
		userInfoRole:     "gateway-admin",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                   m.issuer(),
			"authorization_endpoint":                   m.server.URL + "/connect/authorize",
			"token_endpoint":                           m.server.URL + "/connect/token",
			"userinfo_endpoint":                        m.server.URL + "/connect/userinfo",
			"device_authorization_endpoint":            m.server.URL + "/connect/device",
			"jwks_uri":                                 m.server.URL + "/.well-known/jwks",
			"grant_types_supported":                    []string{"urn:ietf:params:oauth:grant-type:device_code", "authorization_code"},
			"scopes_supported":                         []string{"openid", "email", "profile", "roles"},
			"code_challenge_methods_supported":         []string{"S256"},
			"authorization_response_iss_parameter_supported": true,
		})
	})
	mux.HandleFunc("/.well-known/jwks", func(w http.ResponseWriter, r *http.Request) {
		m.jwksFetches++
		w.Header().Set("Content-Type", "application/json")
		jwk := jose.JSONWebKey{Key: &m.key.PublicKey, KeyID: m.kid, Algorithm: string(jose.RS256), Use: "sig"}
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{jwk}})
	})
	mux.HandleFunc("/connect/device", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		verif := m.server.URL + "/device"
		if m.badVerifURI != "" {
			verif = m.badVerifURI
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_code":               "dev-code-123",
			"user_code":                 "ABCD-EFGH",
			"verification_uri":          verif,
			"verification_uri_complete": verif + "?user_code=ABCD-EFGH",
			"expires_in":                300,
			"interval":                  1,
		})
	})
	mux.HandleFunc("/connect/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		if r.FormValue("grant_type") == "urn:ietf:params:oauth:grant-type:device_code" {
			m.devicePolls++
			if m.devicePolls == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
				return
			}
			if m.devicePolls == 2 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "slow_down"})
				return
			}
		}
		idToken := m.signIDToken(t, map[string]any{
			"iss": m.issuer(),
			"sub": "user-1",
			"aud": "yaginx-console",
			"exp": time.Now().Add(5 * time.Minute).Unix(),
			"iat": time.Now().Unix(),
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "opaque-reference-token",
			"token_type":   "Bearer",
			"id_token":     idToken,
			"expires_in":   300,
		})
	})
	mux.HandleFunc("/connect/userinfo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sub":            m.userInfoSub,
			"email":          m.userInfoEmail,
			"email_verified": m.userInfoVerified,
			"name":           "Ops Admin",
			"role":           m.userInfoRole,
		})
	})
	m.server = httptest.NewServer(mux)
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockOIDCServer) issuer() string {
	if m.trailingSlashIss {
		return m.server.URL + "/"
	}
	return m.server.URL
}

func (m *mockOIDCServer) signIDToken(t *testing.T, claims map[string]any) string {
	t.Helper()
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: m.key, KeyID: m.kid, Algorithm: string(jose.RS256), Use: "sig"}},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := signer.Sign(raw)
	if err != nil {
		t.Fatal(err)
	}
	s, err := obj.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDeviceFlowWithTrailingSlashIssuerAndUserInfoEnrichment(t *testing.T) {
	mock := newMockOIDCServer(t, true)
	client := NewClient()
	client.AllowLoopbackForTests = true

	p := ProviderConfig{
		ID:           "feinian-ids",
		Enabled:      true,
		ProviderName: "Feinian IDS",
		Issuer:       mock.server.URL, // without trailing slash; discovery returns with trailing slash
		ClientID:     "yaginx-console",
		Scopes:       []string{"openid", "email", "profile", "roles"},
		LoginMode:    LoginModeDevice,
		AccessPolicy: AccessPolicyAllowlist,
		AllowedRoles: []string{"gateway-admin"},
	}

	testRes, err := client.TestProvider(context.Background(), p)
	if err != nil {
		t.Fatalf("TestProvider failed: %v", err)
	}
	if !testRes.SupportsDeviceFlow || !testRes.SupportsAuthCode || !testRes.SupportsRFC9207Iss {
		t.Fatalf("unexpected TestResult: %+v", testRes)
	}

	dev, err := client.StartDeviceAuth(context.Background(), p)
	if err != nil {
		t.Fatalf("StartDeviceAuth failed: %v", err)
	}
	if dev.UserCode != "ABCD-EFGH" {
		t.Fatalf("unexpected user_code %q", dev.UserCode)
	}

	out1, err := client.PollDeviceToken(context.Background(), p, dev.DeviceCode)
	if err != nil || !out1.Pending || out1.SlowDown {
		t.Fatalf("expected pending on poll 1, got %+v err=%v", out1, err)
	}
	out2, err := client.PollDeviceToken(context.Background(), p, dev.DeviceCode)
	if err != nil || !out2.Pending || !out2.SlowDown {
		t.Fatalf("expected slow_down on poll 2, got %+v err=%v", out2, err)
	}
	out3, err := client.PollDeviceToken(context.Background(), p, dev.DeviceCode)
	if err != nil || out3.Pending || out3.Tokens.IDToken == "" {
		t.Fatalf("expected token on poll 3, got %+v err=%v", out3, err)
	}

	identity, err := client.VerifyAndResolveIdentity(context.Background(), p, out3.Tokens, "")
	if err != nil {
		t.Fatalf("VerifyAndResolveIdentity failed: %v", err)
	}
	if identity.Email != "admin@example.test" || !identity.EmailVerified {
		t.Fatalf("unexpected identity: %+v", identity)
	}
	allowed, autoCreate, reason := EvaluateAccess(p, identity)
	if !allowed || !autoCreate || reason != "" {
		t.Fatalf("expected allowlist role match, got allowed=%v autoCreate=%v reason=%q", allowed, autoCreate, reason)
	}
}

func TestSecurityRejections(t *testing.T) {
	mock := newMockOIDCServer(t, true)
	client := NewClient()
	client.AllowLoopbackForTests = true

	p := ProviderConfig{
		ID:           "test-idp",
		Enabled:      true,
		ProviderName: "Test",
		Issuer:       mock.server.URL,
		ClientID:     "yaginx-console",
		Scopes:       []string{"openid", "email"},
		LoginMode:    LoginModeDevice,
		AccessPolicy: AccessPolicyAnyAuthenticated,
	}

	t.Run("rejects unverified email", func(t *testing.T) {
		mock.userInfoVerified = false
		t.Cleanup(func() { mock.userInfoVerified = true })
		tok := TokenResponse{
			AccessToken: "opaque",
			IDToken: mock.signIDToken(t, map[string]any{
				"iss": mock.issuer(), "sub": "user-1", "aud": "yaginx-console",
				"exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(),
			}),
		}
		if _, err := client.VerifyAndResolveIdentity(context.Background(), p, tok, ""); err == nil || !strings.Contains(err.Error(), "email_verified") {
			t.Fatalf("expected email_verified error, got %v", err)
		}
	})

	t.Run("rejects userinfo sub mismatch", func(t *testing.T) {
		mock.userInfoSub = "other-user"
		t.Cleanup(func() { mock.userInfoSub = "user-1" })
		tok := TokenResponse{
			AccessToken: "opaque",
			IDToken: mock.signIDToken(t, map[string]any{
				"iss": mock.issuer(), "sub": "user-1", "aud": "yaginx-console",
				"exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(),
			}),
		}
		if _, err := client.VerifyAndResolveIdentity(context.Background(), p, tok, ""); err == nil || !strings.Contains(err.Error(), "sub mismatch") {
			t.Fatalf("expected sub mismatch error, got %v", err)
		}
	})

	t.Run("rejects multi-aud without matching azp", func(t *testing.T) {
		tok := TokenResponse{
			AccessToken: "opaque",
			IDToken: mock.signIDToken(t, map[string]any{
				"iss": mock.issuer(), "sub": "user-1", "aud": []string{"yaginx-console", "other-app"},
				"exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(),
			}),
		}
		if _, err := client.VerifyAndResolveIdentity(context.Background(), p, tok, ""); err == nil || !strings.Contains(err.Error(), "azp") {
			t.Fatalf("expected azp error, got %v", err)
		}
	})

	t.Run("rejects HS256 symmetric algorithm confusion", func(t *testing.T) {
		hsSigner, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.HS256, Key: []byte("super-secret-symmetric-key-123456")}, nil)
		if err != nil {
			t.Fatal(err)
		}
		obj, _ := hsSigner.Sign([]byte(`{"iss":"` + mock.issuer() + `","sub":"user-1","aud":"yaginx-console"}`))
		compact, _ := obj.CompactSerialize()
		if _, err := client.VerifyAndResolveIdentity(context.Background(), p, TokenResponse{IDToken: compact}, ""); err == nil {
			t.Fatalf("expected HS256 id_token to be rejected")
		}
	})

	t.Run("rejects javascript verification_uri", func(t *testing.T) {
		mock.badVerifURI = "javascript:alert(1)"
		t.Cleanup(func() { mock.badVerifURI = "" })
		if _, err := client.StartDeviceAuth(context.Background(), p); err == nil {
			t.Fatalf("expected javascript: verification_uri to be rejected")
		}
	})

	t.Run("blocks IMDS and private IPs unless explicitly enabled", func(t *testing.T) {
		if err := checkTargetIP(netip.MustParseAddr("169.254.169.254"), true, true); err == nil {
			t.Fatalf("IMDS IPv4 must always be blocked")
		}
		if err := checkTargetIP(netip.MustParseAddr("fd00:ec2::254"), true, true); err == nil {
			t.Fatalf("IMDS IPv6 must always be blocked")
		}
		if err := checkTargetIP(netip.MustParseAddr("10.11.12.18"), false, false); err == nil {
			t.Fatalf("RFC1918 must be blocked when allowPrivateNetwork=false")
		}
		if err := checkTargetIP(netip.MustParseAddr("10.11.12.18"), true, false); err != nil {
			t.Fatalf("RFC1918 should be allowed when allowPrivateNetwork=true: %v", err)
		}
	})
}

func TestDefaultSettingsAndMultiProviderValidation(t *testing.T) {
	def := DefaultSettings()
	if len(def.Providers) != 1 || def.Providers[0].ID != PresetFeinianIDS || def.Providers[0].Enabled {
		t.Fatalf("unexpected DefaultSettings: %+v", def)
	}
	if _, err := NormalizeAndValidateSettings(def, false); err != nil {
		t.Fatalf("DefaultSettings must validate cleanly: %v", err)
	}

	// MergeSecrets preserves per-provider secret unless explicitly cleared.
	existing := Settings{
		Providers: []ProviderConfig{
			{ID: "feinian-ids", ClientSecret: "sec-1"},
			{ID: "keycloak", ClientSecret: "sec-2"},
		},
	}
	incoming := Settings{
		Providers: []ProviderConfig{
			{ID: "feinian-ids", ClientSecret: ""},
			{ID: "keycloak", ClientSecret: ""},
		},
	}
	merged := MergeSecrets(incoming, existing, map[string]bool{"keycloak": true})
	if merged.Providers[0].ClientSecret != "sec-1" || merged.Providers[1].ClientSecret != "" {
		t.Fatalf("unexpected merged secrets: %+v", merged.Providers)
	}

	// AuthCode without publicBaseUrl must fail validation when enabled.
	invalid := Settings{
		Providers: []ProviderConfig{{
			ID:           "custom",
			Enabled:      true,
			Issuer:       "https://idp.example.test",
			ClientID:     "cid",
			LoginMode:    LoginModeAuthCode,
			AccessPolicy: AccessPolicyExistingOnly,
		}},
	}
	if _, err := NormalizeAndValidateSettings(invalid, false); err == nil {
		t.Fatalf("expected auth_code without publicBaseUrl to fail validation")
	}
}
