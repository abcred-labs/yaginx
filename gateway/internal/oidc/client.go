package oidc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"
	"golang.org/x/sync/singleflight"
)

const (
	discoveryCacheTTL = 10 * time.Minute
	jwksCacheTTL      = 30 * time.Minute
	jwksRefreshCool   = 60 * time.Second
	clockSkew         = 30 * time.Second
)

// Allowed asymmetric JWS algorithms for OIDC id_token verification.
// Explicitly excludes "none" and symmetric HS* algorithms.
var allowedIDTokenAlgs = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512,
	jose.PS256, jose.PS384, jose.PS512,
	jose.ES256, jose.ES384, jose.ES512,
	jose.EdDSA,
}

type cachedDiscovery struct {
	doc       DiscoveryDocument
	fetchedAt time.Time
}

type cachedJWKS struct {
	set       jose.JSONWebKeySet
	fetchedAt time.Time
}

// Client handles OIDC Discovery, JWKS caching/verification, Device Flow,
// Authorization Code PKCE exchange, and UserInfo enrichment.
type Client struct {
	AllowLoopbackForTests bool
	Now                   func() time.Time

	mu             sync.RWMutex
	discoveryCache map[string]cachedDiscovery
	jwksCache      map[string]cachedJWKS
	jwksGroup      singleflight.Group
	discoveryGroup singleflight.Group
}

// NewClient constructs a production OIDC protocol client.
func NewClient() *Client {
	return &Client{
		discoveryCache: make(map[string]cachedDiscovery),
		jwksCache:      make(map[string]cachedJWKS),
	}
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Client) httpClient(p ProviderConfig) *http.Client {
	return NewHTTPClient(p.AllowPrivateNetwork, c.AllowLoopbackForTests)
}

func discoveryURL(issuer string) string {
	return strings.TrimRight(strings.TrimSpace(issuer), "/") + "/.well-known/openid-configuration"
}

// Discover fetches and caches the OIDC Discovery document for a provider.
func (c *Client) Discover(ctx context.Context, p ProviderConfig) (DiscoveryDocument, error) {
	if err := ValidateEndpointURL(p.Issuer, c.AllowLoopbackForTests); err != nil {
		return DiscoveryDocument{}, fmt.Errorf("invalid issuer: %w", err)
	}
	cacheKey := p.ConfigHash()
	now := c.now()

	c.mu.RLock()
	if entry, ok := c.discoveryCache[cacheKey]; ok && now.Sub(entry.fetchedAt) < discoveryCacheTTL {
		c.mu.RUnlock()
		return entry.doc, nil
	}
	c.mu.RUnlock()

	val, err, _ := c.discoveryGroup.Do(cacheKey, func() (any, error) {
		doc, fetchErr := c.fetchDiscovery(ctx, p)
		if fetchErr != nil {
			return DiscoveryDocument{}, fetchErr
		}
		c.mu.Lock()
		c.discoveryCache[cacheKey] = cachedDiscovery{doc: doc, fetchedAt: c.now()}
		c.mu.Unlock()
		return doc, nil
	})
	if err != nil {
		return DiscoveryDocument{}, err
	}
	return val.(DiscoveryDocument), nil
}

func (c *Client) fetchDiscovery(ctx context.Context, p ProviderConfig) (DiscoveryDocument, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL(p.Issuer), nil)
	if err != nil {
		return DiscoveryDocument{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient(p).Do(req)
	if err != nil {
		return DiscoveryDocument{}, fmt.Errorf("fetch OIDC discovery: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return DiscoveryDocument{}, fmt.Errorf("OIDC discovery returned HTTP %d", resp.StatusCode)
	}
	if !isJSONContentType(resp.Header.Get("Content-Type")) {
		return DiscoveryDocument{}, fmt.Errorf("OIDC discovery returned non-JSON content type %q", resp.Header.Get("Content-Type"))
	}
	var doc DiscoveryDocument
	if _, err := readBoundedJSON(resp, &doc); err != nil {
		return DiscoveryDocument{}, fmt.Errorf("decode OIDC discovery: %w", err)
	}
	if strings.TrimSpace(doc.Issuer) == "" {
		return DiscoveryDocument{}, fmt.Errorf("OIDC discovery missing issuer")
	}
	// Verify every advertised endpoint URL adheres to strict scheme/hygiene rules.
	for name, endpoint := range map[string]string{
		"issuer":                        doc.Issuer,
		"jwks_uri":                      doc.JWKSURI,
		"token_endpoint":                doc.TokenEndpoint,
		"authorization_endpoint":        doc.AuthorizationEndpoint,
		"userinfo_endpoint":             doc.UserInfoEndpoint,
		"device_authorization_endpoint": doc.DeviceAuthorizationEndpoint,
	} {
		if strings.TrimSpace(endpoint) == "" {
			continue
		}
		if err := ValidateEndpointURL(endpoint, c.AllowLoopbackForTests); err != nil {
			return DiscoveryDocument{}, fmt.Errorf("invalid discovery %s: %w", name, err)
		}
	}
	if strings.TrimSpace(doc.JWKSURI) == "" || strings.TrimSpace(doc.TokenEndpoint) == "" {
		return DiscoveryDocument{}, fmt.Errorf("OIDC discovery missing required token_endpoint or jwks_uri")
	}
	return doc, nil
}

// TestProvider performs an uncached Discovery probe and reports supported modes.
func (c *Client) TestProvider(ctx context.Context, p ProviderConfig) (TestResult, error) {
	if err := ValidateEndpointURL(p.Issuer, c.AllowLoopbackForTests); err != nil {
		return TestResult{}, fmt.Errorf("invalid issuer: %w", err)
	}
	doc, err := c.fetchDiscovery(ctx, p)
	if err != nil {
		return TestResult{}, err
	}
	scopes := doc.ScopesSupported
	if scopes == nil {
		scopes = []string{}
	}
	return TestResult{
		Issuer:             doc.Issuer,
		SupportsDeviceFlow: doc.SupportsDeviceFlow(),
		SupportsAuthCode:   doc.SupportsAuthCodePKCE(),
		HasUserInfo:        strings.TrimSpace(doc.UserInfoEndpoint) != "",
		SupportsRFC9207Iss: doc.AuthorizationResponseIssParamSupported,
		ScopesSupported:    scopes,
	}, nil
}

// StartDeviceAuth initiates an RFC 8628 device authorization flow.
func (c *Client) StartDeviceAuth(ctx context.Context, p ProviderConfig) (DeviceAuthResponse, error) {
	doc, err := c.Discover(ctx, p)
	if err != nil {
		return DeviceAuthResponse{}, err
	}
	if !doc.SupportsDeviceFlow() {
		return DeviceAuthResponse{}, fmt.Errorf("OIDC provider does not support device authorization flow")
	}
	form := url.Values{}
	form.Set("client_id", p.ClientID)
	if p.ClientSecret != "" {
		form.Set("client_secret", p.ClientSecret)
	}
	form.Set("scope", strings.Join(p.Scopes, " "))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.DeviceAuthorizationEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return DeviceAuthResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient(p).Do(req)
	if err != nil {
		return DeviceAuthResponse{}, fmt.Errorf("device authorization request failed: %w", err)
	}
	defer resp.Body.Close()

	var out DeviceAuthResponse
	raw, err := readBoundedJSON(resp, &out)
	if resp.StatusCode != http.StatusOK {
		return DeviceAuthResponse{}, parseOAuthError(resp.StatusCode, raw)
	}
	if err != nil {
		return DeviceAuthResponse{}, fmt.Errorf("decode device authorization response: %w", err)
	}
	if strings.TrimSpace(out.DeviceCode) == "" || strings.TrimSpace(out.UserCode) == "" || strings.TrimSpace(out.VerificationURI) == "" {
		return DeviceAuthResponse{}, fmt.Errorf("incomplete device authorization response from IdP")
	}
	if err := ValidateVerificationURL(out.VerificationURI, c.AllowLoopbackForTests); err != nil {
		return DeviceAuthResponse{}, fmt.Errorf("invalid verification_uri: %w", err)
	}
	if strings.TrimSpace(out.VerificationURIComplete) != "" {
		if err := ValidateVerificationURL(out.VerificationURIComplete, c.AllowLoopbackForTests); err != nil {
			return DeviceAuthResponse{}, fmt.Errorf("invalid verification_uri_complete: %w", err)
		}
	}
	if out.Interval <= 0 {
		out.Interval = 5
	}
	if out.ExpiresIn <= 0 {
		out.ExpiresIn = 300
	}
	return out, nil
}

// DevicePollOutcome classifies RFC 8628 token polling states.
type DevicePollOutcome struct {
	Pending       bool
	SlowDown      bool
	Expired       bool
	Denied        bool
	Tokens        TokenResponse
	ErrorMessage  string
}

// PollDeviceToken polls the IdP token endpoint once for a device_code.
func (c *Client) PollDeviceToken(ctx context.Context, p ProviderConfig, deviceCode string) (DevicePollOutcome, error) {
	doc, err := c.Discover(ctx, p)
	if err != nil {
		return DevicePollOutcome{}, err
	}
	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
	form.Set("device_code", deviceCode)
	form.Set("client_id", p.ClientID)
	if p.ClientSecret != "" {
		form.Set("client_secret", p.ClientSecret)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return DevicePollOutcome{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient(p).Do(req)
	if err != nil {
		return DevicePollOutcome{}, fmt.Errorf("device token poll failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		var tok TokenResponse
		if _, err := readBoundedJSON(resp, &tok); err != nil {
			return DevicePollOutcome{}, fmt.Errorf("decode device token response: %w", err)
		}
		return DevicePollOutcome{Tokens: tok}, nil
	}

	var oauthErr struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	raw, _ := readBoundedJSON(resp, &oauthErr)
	switch oauthErr.Error {
	case "authorization_pending":
		return DevicePollOutcome{Pending: true}, nil
	case "slow_down":
		return DevicePollOutcome{Pending: true, SlowDown: true}, nil
	case "expired_token":
		return DevicePollOutcome{Expired: true, ErrorMessage: "授权码已过期，请重新发起登录"}, nil
	case "access_denied":
		return DevicePollOutcome{Denied: true, ErrorMessage: "用户已拒绝本次登录授权"}, nil
	default:
		return DevicePollOutcome{}, parseOAuthError(resp.StatusCode, raw)
	}
}

// BuildAuthorizationURL constructs the Authorization Code + S256 PKCE URL.
func (c *Client) BuildAuthorizationURL(ctx context.Context, p ProviderConfig, state, nonce, codeChallenge string) (string, DiscoveryDocument, error) {
	callback := CallbackURL(p)
	if callback == "" {
		return "", DiscoveryDocument{}, fmt.Errorf("publicBaseUrl is required for authorization_code flow")
	}
	doc, err := c.Discover(ctx, p)
	if err != nil {
		return "", DiscoveryDocument{}, err
	}
	if !doc.SupportsAuthCodePKCE() {
		return "", DiscoveryDocument{}, fmt.Errorf("OIDC provider does not support authorization_code with S256 PKCE")
	}
	u, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", DiscoveryDocument{}, err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", p.ClientID)
	q.Set("redirect_uri", callback)
	q.Set("scope", strings.Join(p.Scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), doc, nil
}

// ExchangeAuthorizationCode swaps an authorization code + PKCE verifier for tokens.
func (c *Client) ExchangeAuthorizationCode(ctx context.Context, p ProviderConfig, code, codeVerifier string) (TokenResponse, error) {
	callback := CallbackURL(p)
	if callback == "" {
		return TokenResponse{}, fmt.Errorf("publicBaseUrl is required for authorization_code exchange")
	}
	doc, err := c.Discover(ctx, p)
	if err != nil {
		return TokenResponse{}, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", callback)
	form.Set("client_id", p.ClientID)
	form.Set("code_verifier", codeVerifier)
	if p.ClientSecret != "" {
		form.Set("client_secret", p.ClientSecret)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return TokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient(p).Do(req)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("token exchange failed: %w", err)
	}
	defer resp.Body.Close()

	var tok TokenResponse
	raw, err := readBoundedJSON(resp, &tok)
	if resp.StatusCode != http.StatusOK {
		return TokenResponse{}, parseOAuthError(resp.StatusCode, raw)
	}
	if err != nil {
		return TokenResponse{}, fmt.Errorf("decode token response: %w", err)
	}
	return tok, nil
}

// VerifyAndResolveIdentity cryptographically verifies the id_token via JWKS,
// enforces OIDC Core claims (iss/aud/azp/exp/iat/nbf/nonce), enriches missing
// email/email_verified/roles via /userinfo (with strict sub matching), and
// returns normalized IdentityClaims.
func (c *Client) VerifyAndResolveIdentity(ctx context.Context, p ProviderConfig, tokens TokenResponse, expectedNonce string) (IdentityClaims, error) {
	if strings.TrimSpace(tokens.IDToken) == "" {
		return IdentityClaims{}, fmt.Errorf("OIDC token response did not include id_token")
	}
	doc, err := c.Discover(ctx, p)
	if err != nil {
		return IdentityClaims{}, err
	}

	payload, err := c.verifyIDTokenSignature(ctx, p, doc.JWKSURI, tokens.IDToken)
	if err != nil {
		return IdentityClaims{}, err
	}

	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return IdentityClaims{}, fmt.Errorf("decode id_token claims: %w", err)
	}
	if err := c.validateIDTokenClaims(claims, doc.Issuer, p.ClientID, expectedNonce); err != nil {
		return IdentityClaims{}, err
	}

	sub := stringClaim(claims["sub"])
	email := normalizeEmailClaim(claims["email"])
	emailVerified, hasVerified := boolClaim(claims["email_verified"])
	name := stringClaim(claims["name"])
	roles := extractRoles(claims)

	needRoles := p.AccessPolicy == AccessPolicyAllowlist && len(p.AllowedRoles) > 0 && len(roles) == 0
	needUserInfo := (email == "" || !hasVerified || needRoles) && strings.TrimSpace(doc.UserInfoEndpoint) != "" && strings.TrimSpace(tokens.AccessToken) != ""
	if needUserInfo {
		uiClaims, err := c.fetchUserInfo(ctx, p, doc.UserInfoEndpoint, tokens.AccessToken)
		if err != nil {
			return IdentityClaims{}, fmt.Errorf("fetch userinfo: %w", err)
		}
		uiSub := stringClaim(uiClaims["sub"])
		if uiSub == "" || uiSub != sub {
			return IdentityClaims{}, fmt.Errorf("userinfo sub mismatch")
		}
		if email == "" {
			email = normalizeEmailClaim(uiClaims["email"])
		}
		if !hasVerified {
			if v, ok := boolClaim(uiClaims["email_verified"]); ok {
				emailVerified = v
				hasVerified = true
			}
		}
		if name == "" {
			name = stringClaim(uiClaims["name"])
		}
		if len(roles) == 0 {
			roles = extractRoles(uiClaims)
		}
	}

	if email == "" {
		return IdentityClaims{}, fmt.Errorf("OIDC identity missing valid email claim")
	}
	if !hasVerified || !emailVerified {
		return IdentityClaims{}, fmt.Errorf("OIDC account email_verified must be true")
	}

	return IdentityClaims{
		Subject:       sub,
		Email:         email,
		EmailVerified: true,
		Name:          name,
		Roles:         roles,
		IssuedAt:      c.now(),
	}, nil
}

func (c *Client) verifyIDTokenSignature(ctx context.Context, p ProviderConfig, jwksURI, rawToken string) ([]byte, error) {
	jwsObj, err := jose.ParseSigned(rawToken, allowedIDTokenAlgs)
	if err != nil {
		return nil, fmt.Errorf("parse id_token JWS: %w", err)
	}
	if len(jwsObj.Signatures) != 1 {
		return nil, fmt.Errorf("id_token must have exactly one signature")
	}
	hdr := jwsObj.Signatures[0].Header
	if crit, ok := hdr.ExtraHeaders["crit"]; ok && crit != nil {
		return nil, fmt.Errorf("unsupported critical JWS header")
	}
	alg := hdr.Algorithm
	kid := hdr.KeyID

	jwks, err := c.getJWKS(ctx, p, jwksURI, false)
	if err != nil {
		return nil, err
	}
	if payload, ok := tryVerifyWithJWKS(jwsObj, jwks, kid, alg); ok {
		return payload, nil
	}

	// Key rotation fallback: refresh JWKS with singleflight + cooldown.
	jwks, err = c.getJWKS(ctx, p, jwksURI, true)
	if err != nil {
		return nil, err
	}
	if payload, ok := tryVerifyWithJWKS(jwsObj, jwks, kid, alg); ok {
		return payload, nil
	}
	return nil, fmt.Errorf("id_token signature verification failed (no matching JWK)")
}

func tryVerifyWithJWKS(jwsObj *jose.JSONWebSignature, set jose.JSONWebKeySet, kid, alg string) ([]byte, bool) {
	var candidates []jose.JSONWebKey
	if kid != "" {
		candidates = set.Key(kid)
	} else {
		candidates = set.Keys
	}
	for _, key := range candidates {
		if !key.Valid() {
			continue
		}
		if key.Use != "" && key.Use != "sig" {
			continue
		}
		if key.Algorithm != "" && key.Algorithm != alg {
			continue
		}
		if payload, err := jwsObj.Verify(key.Key); err == nil {
			return payload, true
		}
	}
	return nil, false
}

func (c *Client) getJWKS(ctx context.Context, p ProviderConfig, jwksURI string, forceRefresh bool) (jose.JSONWebKeySet, error) {
	cacheKey := p.ConfigHash() + ":" + jwksURI
	now := c.now()

	c.mu.RLock()
	entry, ok := c.jwksCache[cacheKey]
	c.mu.RUnlock()

	if ok {
		age := now.Sub(entry.fetchedAt)
		if !forceRefresh && age < jwksCacheTTL {
			return entry.set, nil
		}
		// Cooldown prevents DoS via forged unknown kid values.
		if forceRefresh && age < jwksRefreshCool {
			return entry.set, nil
		}
	}

	val, err, _ := c.jwksGroup.Do(cacheKey, func() (any, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
		if err != nil {
			return jose.JSONWebKeySet{}, err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := c.httpClient(p).Do(req)
		if err != nil {
			return jose.JSONWebKeySet{}, fmt.Errorf("fetch JWKS: %w", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return jose.JSONWebKeySet{}, fmt.Errorf("JWKS returned HTTP %d", resp.StatusCode)
		}
		var set jose.JSONWebKeySet
		if _, err := readBoundedJSON(resp, &set); err != nil {
			return jose.JSONWebKeySet{}, fmt.Errorf("decode JWKS: %w", err)
		}
		c.mu.Lock()
		c.jwksCache[cacheKey] = cachedJWKS{set: set, fetchedAt: c.now()}
		c.mu.Unlock()
		return set, nil
	})
	if err != nil {
		return jose.JSONWebKeySet{}, err
	}
	return val.(jose.JSONWebKeySet), nil
}

func (c *Client) validateIDTokenClaims(claims map[string]any, expectedIssuer, clientID, expectedNonce string) error {
	// Strict verbatim comparison preserves trailing slashes (e.g. OpenIddict).
	if iss := stringClaim(claims["iss"]); iss != expectedIssuer {
		return fmt.Errorf("id_token issuer mismatch: got %q, want %q", iss, expectedIssuer)
	}
	if sub := stringClaim(claims["sub"]); sub == "" {
		return fmt.Errorf("id_token missing sub claim")
	}

	auds := stringSliceClaim(claims["aud"])
	if !slices.Contains(auds, clientID) {
		return fmt.Errorf("id_token audience does not contain client_id")
	}
	if len(auds) > 1 {
		if azp := stringClaim(claims["azp"]); azp != clientID {
			return fmt.Errorf("id_token azp must equal client_id when multiple audiences are present")
		}
	}

	now := c.now()
	exp, ok := unixTimeClaim(claims["exp"])
	if !ok {
		return fmt.Errorf("id_token missing exp claim")
	}
	if now.After(exp.Add(clockSkew)) {
		return fmt.Errorf("id_token has expired")
	}
	if iat, ok := unixTimeClaim(claims["iat"]); ok && iat.After(now.Add(clockSkew)) {
		return fmt.Errorf("id_token iat is in the future")
	}
	if nbf, ok := unixTimeClaim(claims["nbf"]); ok && now.Before(nbf.Add(-clockSkew)) {
		return fmt.Errorf("id_token is not yet valid")
	}
	if expectedNonce != "" {
		if nonce := stringClaim(claims["nonce"]); nonce != expectedNonce {
			return fmt.Errorf("id_token nonce mismatch")
		}
	}
	return nil
}

func (c *Client) fetchUserInfo(ctx context.Context, p ProviderConfig, endpoint, accessToken string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := c.httpClient(p).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("userinfo returned HTTP %d", resp.StatusCode)
	}
	if !isJSONContentType(resp.Header.Get("Content-Type")) {
		return nil, fmt.Errorf("userinfo returned non-JSON content type %q", resp.Header.Get("Content-Type"))
	}
	var out map[string]any
	if _, err := readBoundedJSON(resp, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func parseOAuthError(status int, raw []byte) error {
	var body struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	_ = json.Unmarshal(raw, &body)
	if body.Error != "" && body.Description != "" {
		return fmt.Errorf("OIDC error %s: %s", body.Error, body.Description)
	}
	if body.Error != "" {
		return fmt.Errorf("OIDC error %s (HTTP %d)", body.Error, status)
	}
	return fmt.Errorf("OIDC endpoint returned HTTP %d", status)
}

func stringClaim(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func boolClaim(v any) (bool, bool) {
	switch val := v.(type) {
	case bool:
		return val, true
	case string:
		if strings.EqualFold(val, "true") {
			return true, true
		}
		if strings.EqualFold(val, "false") {
			return false, true
		}
	}
	return false, false
}

func unixTimeClaim(v any) (time.Time, bool) {
	switch val := v.(type) {
	case float64:
		return time.Unix(int64(val), 0).UTC(), true
	case json.Number:
		if n, err := val.Int64(); err == nil {
			return time.Unix(n, 0).UTC(), true
		}
	}
	return time.Time{}, false
}

func stringSliceClaim(v any) []string {
	switch val := v.(type) {
	case string:
		if s := strings.TrimSpace(val); s != "" {
			return []string{s}
		}
	case []any:
		out := make([]string, 0, len(val))
		for _, item := range val {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		return normalizeStringList(val, false)
	}
	return nil
}

// extractRoles merges OpenIddict / ASP.NET Core Identity singular or plural
// "role", standard "roles", and "groups" claims into a deduplicated slice.
func extractRoles(claims map[string]any) []string {
	var merged []string
	for _, key := range []string{"role", "roles", "groups"} {
		merged = append(merged, stringSliceClaim(claims[key])...)
	}
	return normalizeStringList(merged, false)
}

func normalizeEmailClaim(v any) string {
	raw := strings.ToLower(stringClaim(v))
	if raw == "" {
		return ""
	}
	addr, err := mail.ParseAddress(raw)
	if err != nil || !strings.EqualFold(addr.Address, raw) {
		return ""
	}
	return raw
}

// ErrFlowNotFound is returned when a pending OIDC flow is missing or expired.
var ErrFlowNotFound = errors.New("oidc flow not found or expired")
