// Package oidcauth serves the management console's multi-provider OIDC SSO
// login flows (RFC 8628 Device Authorization and Authorization Code + PKCE)
// and OIDC provider configuration endpoints.
package oidcauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"yaginx-gateway/internal/auth"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/oidc"
)

const (
	txCookieName     = "yaginx-oidc-tx"
	txCookiePath     = "/api/account/oidc"
	settingsCacheTTL = 5 * time.Second
	rateLimitMaxIPs  = 1024
	rateLimitPerMin  = 20

	defaultIdleTimeout      = 2 * time.Hour
	defaultAbsoluteTimeout  = 12 * time.Hour
	defaultRememberIdle     = 14 * 24 * time.Hour
	defaultRememberAbsolute = 30 * 24 * time.Hour
)

// Store is the minimal repository slice needed for OIDC SSO.
type Store interface {
	GetOIDCSettings(context.Context) (oidc.Settings, error)
	SetOIDCSettings(context.Context, oidc.Settings) error
	EnsureOIDCAccount(ctx context.Context, email string, autoCreate bool) (management.Account, error)
	CreateAccountSession(ctx context.Context, accountID int64, tokenHash []byte, remembered bool, userAgent, clientIP string, idleTTL, absoluteTTL time.Duration) (sessionID int64, err error)
}

type ipRateEntry struct {
	window time.Time
	count  int
}

type cachedSettings struct {
	settings  oidc.Settings
	fetchedAt time.Time
}

// Handler owns the public OIDC login routes and authenticated OIDC settings routes.
type Handler struct {
	Store            Store
	Flows            oidc.FlowStore
	Client           *oidc.Client
	Keys             func() auth.Keys
	BodyMax          int64
	IdleTimeout      time.Duration
	AbsoluteTimeout  time.Duration
	RememberIdle     time.Duration
	RememberAbsolute time.Duration

	mu       sync.Mutex
	cached   *cachedSettings
	ipLimits map[string]ipRateEntry
}

// PublicRoutes registers unauthenticated login discovery, device flow, and
// authorization_code callback endpoints.
func (h *Handler) PublicRoutes(r chi.Router) {
	r.Get("/account/auth_methods", h.AuthMethods)
	r.Post("/account/oidc/device/start", h.DeviceStart)
	r.Post("/account/oidc/device/poll", h.DevicePoll)
	r.Post("/account/oidc/authorize", h.Authorize)
	r.Get("/account/oidc/callback", h.Callback)
}

// AuthenticatedRoutes registers console OIDC configuration and live discovery
// test endpoints.
func (h *Handler) AuthenticatedRoutes(r chi.Router) {
	r.Get("/system_setting/oidc", h.GetSettings)
	r.Post("/system_setting/oidc", h.SaveSettings)
	r.Post("/system_setting/oidc/test", h.TestSettings)
}

func (h *Handler) oidcClient() *oidc.Client {
	if h.Client != nil {
		return h.Client
	}
	return oidc.NewClient()
}

func (h *Handler) allowLoopbackHTTP() bool {
	return h.Client != nil && h.Client.AllowLoopbackForTests
}

func (h *Handler) idleTTL(remember bool) time.Duration {
	if remember {
		if h.RememberIdle > 0 {
			return h.RememberIdle
		}
		return defaultRememberIdle
	}
	if h.IdleTimeout > 0 {
		return h.IdleTimeout
	}
	return defaultIdleTimeout
}

func (h *Handler) absoluteTTL(remember bool) time.Duration {
	if remember {
		if h.RememberAbsolute > 0 {
			return h.RememberAbsolute
		}
		return defaultRememberAbsolute
	}
	if h.AbsoluteTimeout > 0 {
		return h.AbsoluteTimeout
	}
	return defaultAbsoluteTimeout
}

func (h *Handler) loadSettings(ctx context.Context, bypassCache bool) (oidc.Settings, error) {
	if h.Store == nil {
		return oidc.DefaultSettings(), nil
	}
	now := time.Now().UTC()
	if !bypassCache {
		h.mu.Lock()
		if h.cached != nil && now.Sub(h.cached.fetchedAt) < settingsCacheTTL {
			s := h.cached.settings
			h.mu.Unlock()
			return s, nil
		}
		h.mu.Unlock()
	}
	s, err := h.Store.GetOIDCSettings(ctx)
	if err != nil {
		return oidc.Settings{}, err
	}
	h.mu.Lock()
	h.cached = &cachedSettings{settings: s, fetchedAt: now}
	h.mu.Unlock()
	return s, nil
}

func (h *Handler) invalidateCache() {
	h.mu.Lock()
	h.cached = nil
	h.mu.Unlock()
}

func (h *Handler) allowStartRequest(r *http.Request) bool {
	ip := remoteIP(r)
	now := time.Now().UTC()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ipLimits == nil {
		h.ipLimits = make(map[string]ipRateEntry)
	}
	entry := h.ipLimits[ip]
	if entry.window.IsZero() || now.Sub(entry.window) >= time.Minute {
		entry = ipRateEntry{window: now}
	}
	if entry.count >= rateLimitPerMin {
		h.ipLimits[ip] = entry
		return false
	}
	if len(h.ipLimits) >= rateLimitMaxIPs {
		for k, v := range h.ipLimits {
			if now.Sub(v.window) >= time.Minute {
				delete(h.ipLimits, k)
			}
		}
		if len(h.ipLimits) >= rateLimitMaxIPs {
			return false
		}
	}
	entry.count++
	h.ipLimits[ip] = entry
	return true
}

// --- Public DTOs ---

type AuthMethodProvider struct {
	ID           string   `json:"id"`
	ProviderName string   `json:"providerName"`
	Preset       string   `json:"preset,omitempty"`
	Modes        []string `json:"modes"`
}

type AuthMethodsResponse struct {
	PasswordEnabled   bool                 `json:"passwordEnabled"`
	HidePasswordLogin bool                 `json:"hidePasswordLogin"`
	Providers         []AuthMethodProvider `json:"providers"`
}

type DeviceStartRequest struct {
	ProviderID string `json:"providerId"`
	Remember   bool   `json:"remember"`
}

type DeviceStartResponse struct {
	PollID                  string `json:"pollId"`
	ProviderID              string `json:"providerId"`
	ProviderName            string `json:"providerName"`
	UserCode                string `json:"userCode"`
	VerificationURI         string `json:"verificationUri"`
	VerificationURIComplete string `json:"verificationUriComplete,omitempty"`
	ExpiresIn               int    `json:"expiresIn"`
	Interval                int    `json:"interval"`
}

type DevicePollRequest struct {
	PollID string `json:"pollId"`
}

type DevicePollResponse struct {
	Status   string                `json:"status"`
	Interval int                   `json:"interval,omitempty"`
	Login    *management.LoginResult `json:"login,omitempty"`
}

type AuthorizeRequest struct {
	ProviderID string `json:"providerId"`
	Redirect   string `json:"redirect,omitempty"`
	Remember   bool   `json:"remember"`
}

type AuthorizeResponse struct {
	AuthorizationURL string `json:"authorizationUrl"`
}

// --- Settings DTOs ---

type OIDCProviderView struct {
	ID                  string   `json:"id"`
	Preset              string   `json:"preset,omitempty"`
	Enabled             bool     `json:"enabled"`
	ProviderName        string   `json:"providerName"`
	Issuer              string   `json:"issuer"`
	ClientID            string   `json:"clientId"`
	HasClientSecret     bool     `json:"hasClientSecret"`
	Scopes              []string `json:"scopes"`
	LoginMode           string   `json:"loginMode"`
	EffectiveModes      []string `json:"effectiveModes"`
	PublicBaseURL       string   `json:"publicBaseUrl,omitempty"`
	CallbackURL         string   `json:"callbackUrl,omitempty"`
	AllowPrivateNetwork bool     `json:"allowPrivateNetwork"`
	AccessPolicy        string   `json:"accessPolicy"`
	AllowedEmails       []string `json:"allowedEmails"`
	AllowedRoles        []string `json:"allowedRoles"`
}

type OIDCSettingsView struct {
	HidePasswordLogin bool               `json:"hidePasswordLogin"`
	Providers         []OIDCProviderView `json:"providers"`
}

type OIDCProviderUpsert struct {
	ID                  string   `json:"id"`
	Preset              string   `json:"preset,omitempty"`
	Enabled             bool     `json:"enabled"`
	ProviderName        string   `json:"providerName"`
	Issuer              string   `json:"issuer"`
	ClientID            string   `json:"clientId"`
	ClientSecret        string   `json:"clientSecret,omitempty"`
	ClearClientSecret   bool     `json:"clearClientSecret,omitempty"`
	Scopes              []string `json:"scopes"`
	LoginMode           string   `json:"loginMode"`
	PublicBaseURL       string   `json:"publicBaseUrl,omitempty"`
	AllowPrivateNetwork bool     `json:"allowPrivateNetwork"`
	AccessPolicy        string   `json:"accessPolicy"`
	AllowedEmails       []string `json:"allowedEmails"`
	AllowedRoles        []string `json:"allowedRoles"`
}

type OIDCSettingsUpsertRequest struct {
	HidePasswordLogin bool                 `json:"hidePasswordLogin"`
	Providers         []OIDCProviderUpsert `json:"providers"`
}

type OIDCTestRequest struct {
	Issuer              string `json:"issuer"`
	AllowPrivateNetwork bool   `json:"allowPrivateNetwork"`
}

func toSettingsView(s oidc.Settings) OIDCSettingsView {
	providers := make([]OIDCProviderView, 0, len(s.Providers))
	for _, p := range s.Providers {
		modes := oidc.EffectiveLoginModes(p)
		if modes == nil {
			modes = []string{}
		}
		scopes := p.Scopes
		if scopes == nil {
			scopes = []string{}
		}
		emails := p.AllowedEmails
		if emails == nil {
			emails = []string{}
		}
		roles := p.AllowedRoles
		if roles == nil {
			roles = []string{}
		}
		providers = append(providers, OIDCProviderView{
			ID:                  p.ID,
			Preset:              p.Preset,
			Enabled:             p.Enabled,
			ProviderName:        p.ProviderName,
			Issuer:              p.Issuer,
			ClientID:            p.ClientID,
			HasClientSecret:     p.ClientSecret != "",
			Scopes:              scopes,
			LoginMode:           p.LoginMode,
			EffectiveModes:      modes,
			PublicBaseURL:       p.PublicBaseURL,
			CallbackURL:         oidc.CallbackURL(p),
			AllowPrivateNetwork: p.AllowPrivateNetwork,
			AccessPolicy:        p.AccessPolicy,
			AllowedEmails:       emails,
			AllowedRoles:        roles,
		})
	}
	return OIDCSettingsView{
		HidePasswordLogin: s.HidePasswordLogin,
		Providers:         providers,
	}
}

// --- Handlers ---

func (h *Handler) AuthMethods(w http.ResponseWriter, r *http.Request) {
	settings, err := h.loadSettings(r.Context(), false)
	if err != nil {
		// Degrade gracefully on login page so password break-glass still works.
		management.OK(w, AuthMethodsResponse{
			PasswordEnabled:   true,
			HidePasswordLogin: false,
			Providers:         []AuthMethodProvider{},
		})
		return
	}
	providers := make([]AuthMethodProvider, 0, len(settings.Providers))
	for _, p := range settings.Providers {
		if !p.Enabled {
			continue
		}
		modes := oidc.EffectiveLoginModes(p)
		if len(modes) == 0 {
			continue
		}
		providers = append(providers, AuthMethodProvider{
			ID:           p.ID,
			ProviderName: p.ProviderName,
			Preset:       p.Preset,
			Modes:        modes,
		})
	}
	management.OK(w, AuthMethodsResponse{
		PasswordEnabled:   true,
		HidePasswordLogin: settings.EffectiveHidePasswordLogin(),
		Providers:         providers,
	})
}

func (h *Handler) DeviceStart(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil || h.Flows == nil {
		management.Fail(w, http.StatusServiceUnavailable, "OIDC login is unavailable")
		return
	}
	if !h.allowStartRequest(r) {
		management.Fail(w, http.StatusTooManyRequests, "too many SSO login attempts, please retry in a minute")
		return
	}
	input, err := management.DecodeTypedJSONBody[DeviceStartRequest](r.Body, h.BodyMax)
	if err != nil {
		management.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	settings, err := h.loadSettings(r.Context(), false)
	if err != nil {
		management.Fail(w, http.StatusServiceUnavailable, "OIDC configuration unavailable")
		return
	}
	provider, ok := settings.FindProvider(input.ProviderID)
	if !ok || !provider.Enabled {
		management.Fail(w, http.StatusBadRequest, "requested OIDC provider is not enabled")
		return
	}
	if !containsMode(oidc.EffectiveLoginModes(provider), oidc.LoginModeDevice) {
		management.Fail(w, http.StatusBadRequest, "device authorization login is not enabled for this provider")
		return
	}

	dev, err := h.oidcClient().StartDeviceAuth(r.Context(), provider)
	if err != nil {
		management.Fail(w, http.StatusBadGateway, err.Error())
		return
	}

	pollID, err := oidc.RandomURLToken(32)
	if err != nil {
		management.Fail(w, http.StatusServiceUnavailable, "authentication unavailable")
		return
	}
	ttl := time.Duration(dev.ExpiresIn) * time.Second
	if ttl <= 0 || ttl > oidc.MaxDeviceFlowTTL {
		ttl = oidc.MaxDeviceFlowTTL
	}
	now := time.Now().UTC()
	tokenHash := oidc.HashFlowToken(pollID)
	rec := oidc.FlowRecord{
		TokenHash:       tokenHash,
		Kind:            oidc.FlowKindDevice,
		ProviderID:      provider.ID,
		DeviceCode:      dev.DeviceCode,
		Remember:        input.Remember,
		IntervalSeconds: dev.Interval,
		CreatedAt:       now,
		ExpiresAt:       now.Add(ttl),
	}
	if err := h.Flows.SaveFlow(r.Context(), rec); err != nil {
		management.Fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	setTxCookie(w, r, tokenHash, rec.ExpiresAt)
	management.OK(w, DeviceStartResponse{
		PollID:                  pollID,
		ProviderID:              provider.ID,
		ProviderName:            provider.ProviderName,
		UserCode:                dev.UserCode,
		VerificationURI:         dev.VerificationURI,
		VerificationURIComplete: dev.VerificationURIComplete,
		ExpiresIn:               int(ttl.Seconds()),
		Interval:                dev.Interval,
	})
}

func (h *Handler) DevicePoll(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil || h.Flows == nil {
		management.Fail(w, http.StatusServiceUnavailable, "OIDC login is unavailable")
		return
	}
	input, err := management.DecodeTypedJSONBody[DevicePollRequest](r.Body, h.BodyMax)
	if err != nil || strings.TrimSpace(input.PollID) == "" {
		management.Fail(w, http.StatusBadRequest, "pollId is required")
		return
	}
	tokenHash := oidc.HashFlowToken(input.PollID)
	if !verifyTxCookie(r, tokenHash) {
		management.Fail(w, http.StatusUnauthorized, "OIDC login session mismatch or expired")
		return
	}
	now := time.Now().UTC()
	flow, ok, err := h.Flows.GetFlow(r.Context(), oidc.FlowKindDevice, tokenHash, now)
	if err != nil {
		management.Fail(w, http.StatusServiceUnavailable, "authentication unavailable")
		return
	}
	if !ok {
		clearTxCookie(w, r)
		management.Fail(w, http.StatusBadRequest, "授权码已过期，请重新发起登录")
		return
	}
	if flow.PollCount >= oidc.MaxDevicePollCount {
		_ = h.Flows.DeleteFlow(r.Context(), oidc.FlowKindDevice, tokenHash)
		clearTxCookie(w, r)
		management.Fail(w, http.StatusBadRequest, "轮询次数已达上限，请重新发起登录")
		return
	}

	settings, err := h.loadSettings(r.Context(), false)
	if err != nil {
		management.Fail(w, http.StatusServiceUnavailable, "OIDC configuration unavailable")
		return
	}
	provider, ok := settings.FindProvider(flow.ProviderID)
	if !ok || !provider.Enabled {
		_ = h.Flows.DeleteFlow(r.Context(), oidc.FlowKindDevice, tokenHash)
		clearTxCookie(w, r)
		management.Fail(w, http.StatusBadRequest, "OIDC provider is no longer enabled")
		return
	}

	outcome, err := h.oidcClient().PollDeviceToken(r.Context(), provider, flow.DeviceCode)
	if err != nil {
		management.Fail(w, http.StatusBadGateway, err.Error())
		return
	}
	if outcome.Pending {
		nextInterval := flow.IntervalSeconds
		if outcome.SlowDown {
			nextInterval += 5
		}
		_ = h.Flows.UpdateDevicePoll(r.Context(), tokenHash, nextInterval, now)
		management.OK(w, DevicePollResponse{Status: "pending", Interval: nextInterval})
		return
	}
	if outcome.Expired || outcome.Denied {
		_ = h.Flows.DeleteFlow(r.Context(), oidc.FlowKindDevice, tokenHash)
		clearTxCookie(w, r)
		management.Fail(w, http.StatusBadRequest, outcome.ErrorMessage)
		return
	}

	// Atomically consume the flow so two concurrent polls cannot mint two sessions.
	consumed, ok, err := h.Flows.ConsumeFlow(r.Context(), oidc.FlowKindDevice, tokenHash, now)
	if err != nil || !ok {
		clearTxCookie(w, r)
		management.Fail(w, http.StatusBadRequest, "OIDC login session already completed or expired")
		return
	}
	clearTxCookie(w, r)

	loginResult, status, msg := h.completeOIDCLogin(w, r, provider, outcome.Tokens, "", consumed.Remember)
	if status != 0 {
		management.Fail(w, status, msg)
		return
	}
	management.OK(w, DevicePollResponse{
		Status: "authenticated",
		Login:  &loginResult,
	})
}

func (h *Handler) Authorize(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil || h.Flows == nil {
		management.Fail(w, http.StatusServiceUnavailable, "OIDC login is unavailable")
		return
	}
	if !h.allowStartRequest(r) {
		management.Fail(w, http.StatusTooManyRequests, "too many SSO login attempts, please retry in a minute")
		return
	}
	input, err := management.DecodeTypedJSONBody[AuthorizeRequest](r.Body, h.BodyMax)
	if err != nil {
		management.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	settings, err := h.loadSettings(r.Context(), false)
	if err != nil {
		management.Fail(w, http.StatusServiceUnavailable, "OIDC configuration unavailable")
		return
	}
	provider, ok := settings.FindProvider(input.ProviderID)
	if !ok || !provider.Enabled {
		management.Fail(w, http.StatusBadRequest, "requested OIDC provider is not enabled")
		return
	}
	if !containsMode(oidc.EffectiveLoginModes(provider), oidc.LoginModeAuthCode) {
		management.Fail(w, http.StatusBadRequest, "authorization_code login requires publicBaseUrl to be configured")
		return
	}

	state, err := oidc.RandomURLToken(32)
	if err != nil {
		management.Fail(w, http.StatusServiceUnavailable, "authentication unavailable")
		return
	}
	nonce, err := oidc.RandomURLToken(32)
	if err != nil {
		management.Fail(w, http.StatusServiceUnavailable, "authentication unavailable")
		return
	}
	verifier, err := oidc.RandomURLToken(48)
	if err != nil {
		management.Fail(w, http.StatusServiceUnavailable, "authentication unavailable")
		return
	}

	authURL, _, err := h.oidcClient().BuildAuthorizationURL(r.Context(), provider, state, nonce, oidc.PKCEChallengeS256(verifier))
	if err != nil {
		management.Fail(w, http.StatusBadGateway, err.Error())
		return
	}

	now := time.Now().UTC()
	tokenHash := oidc.HashFlowToken(state)
	rec := oidc.FlowRecord{
		TokenHash:    tokenHash,
		Kind:         oidc.FlowKindAuthCode,
		ProviderID:   provider.ID,
		Nonce:        nonce,
		CodeVerifier: verifier,
		RedirectPath: sanitizeRedirectPath(input.Redirect),
		Remember:     input.Remember,
		CreatedAt:    now,
		ExpiresAt:    now.Add(oidc.AuthCodeFlowTTL),
	}
	if err := h.Flows.SaveFlow(r.Context(), rec); err != nil {
		management.Fail(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	setTxCookie(w, r, tokenHash, rec.ExpiresAt)
	management.OK(w, AuthorizeResponse{AuthorizationURL: authURL})
}

func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	clearTxCookie(w, r)

	if h.Store == nil || h.Flows == nil {
		redirectLoginError(w, r, "OIDC login is unavailable")
		return
	}
	q := r.URL.Query()
	if errParam := strings.TrimSpace(q.Get("error")); errParam != "" {
		desc := strings.TrimSpace(q.Get("error_description"))
		if desc != "" {
			redirectLoginError(w, r, desc)
		} else {
			redirectLoginError(w, r, errParam)
		}
		return
	}
	code := strings.TrimSpace(q.Get("code"))
	state := strings.TrimSpace(q.Get("state"))
	if code == "" || state == "" {
		redirectLoginError(w, r, "missing OIDC authorization code or state")
		return
	}
	tokenHash := oidc.HashFlowToken(state)
	if !verifyTxCookie(r, tokenHash) {
		redirectLoginError(w, r, "OIDC login session mismatch or expired")
		return
	}
	flow, ok, err := h.Flows.ConsumeFlow(r.Context(), oidc.FlowKindAuthCode, tokenHash, time.Now().UTC())
	if err != nil || !ok {
		redirectLoginError(w, r, "OIDC login session expired, please try again")
		return
	}

	settings, err := h.loadSettings(r.Context(), false)
	if err != nil {
		redirectLoginError(w, r, "OIDC configuration unavailable")
		return
	}
	provider, ok := settings.FindProvider(flow.ProviderID)
	if !ok || !provider.Enabled {
		redirectLoginError(w, r, "OIDC provider is no longer enabled")
		return
	}

	doc, err := h.oidcClient().Discover(r.Context(), provider)
	if err != nil {
		redirectLoginError(w, r, "failed to load OIDC discovery metadata")
		return
	}
	// RFC 9207: when the IdP advertises iss parameter support, require verbatim match.
	if doc.AuthorizationResponseIssParamSupported {
		if gotIss := q.Get("iss"); gotIss != doc.Issuer {
			redirectLoginError(w, r, "OIDC issuer verification failed")
			return
		}
	}

	tokens, err := h.oidcClient().ExchangeAuthorizationCode(r.Context(), provider, code, flow.CodeVerifier)
	if err != nil {
		redirectLoginError(w, r, "failed to exchange OIDC authorization code")
		return
	}

	_, status, msg := h.completeOIDCLogin(w, r, provider, tokens, flow.Nonce, flow.Remember)
	if status != 0 {
		redirectLoginError(w, r, msg)
		return
	}

	target := "/login?sso=complete"
	if safe := sanitizeRedirectPath(flow.RedirectPath); safe != "" {
		target += "&redirect=" + url.QueryEscape(safe)
	}
	http.Redirect(w, r, target, http.StatusFound)
}

func (h *Handler) completeOIDCLogin(
	w http.ResponseWriter,
	r *http.Request,
	provider oidc.ProviderConfig,
	tokens oidc.TokenResponse,
	expectedNonce string,
	remember bool,
) (management.LoginResult, int, string) {
	identity, err := h.oidcClient().VerifyAndResolveIdentity(r.Context(), provider, tokens, expectedNonce)
	if err != nil {
		return management.LoginResult{}, http.StatusUnauthorized, err.Error()
	}
	allowed, autoCreate, reason := oidc.EvaluateAccess(provider, identity)
	if !allowed {
		return management.LoginResult{}, http.StatusForbidden, reason
	}
	acct, err := h.Store.EnsureOIDCAccount(r.Context(), identity.Email, autoCreate)
	if err != nil {
		return management.LoginResult{}, http.StatusForbidden, "账号未在本地注册或无权限访问"
	}

	secret, hash, err := newRefreshSecret()
	if err != nil {
		return management.LoginResult{}, http.StatusServiceUnavailable, "authentication unavailable"
	}
	idleTTL, absoluteTTL := h.idleTTL(remember), h.absoluteTTL(remember)
	sessionID, err := h.Store.CreateAccountSession(r.Context(), acct.ID, hash, remember, r.UserAgent(), remoteIP(r), idleTTL, absoluteTTL)
	if err != nil {
		return management.LoginResult{}, http.StatusServiceUnavailable, "authentication unavailable"
	}

	issued := time.Now()
	keys := h.Keys()
	token, err := keys.IssueIdentity(strconv.FormatInt(acct.ID, 10), acct.Email, acct.Email, strconv.FormatInt(sessionID, 10), issued)
	if err != nil {
		return management.LoginResult{}, http.StatusServiceUnavailable, "authentication unavailable"
	}
	management.SetTokenCookieForRequest(w, r, token, issued, keys.Session)
	management.SetRefreshCookieForRequest(w, r, sessionID, secret, issued.Add(idleTTL))
	return management.LoginResult{
		Token:     token,
		ExpiresIn: int(keys.Session.Seconds()),
		Name:      acct.Email,
		UserID:    acct.Email,
	}, 0, ""
}

// --- Authenticated Settings Handlers ---

func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		management.Fail(w, http.StatusNotImplemented, "OIDC settings unavailable")
		return
	}
	settings, err := h.loadSettings(r.Context(), true)
	if err != nil {
		management.FailStoreError(w, err)
		return
	}
	management.OK(w, toSettingsView(settings))
}

func (h *Handler) SaveSettings(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		management.Fail(w, http.StatusNotImplemented, "OIDC settings unavailable")
		return
	}
	input, err := management.DecodeTypedJSONBody[OIDCSettingsUpsertRequest](r.Body, h.BodyMax)
	if err != nil {
		management.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	existing, err := h.Store.GetOIDCSettings(r.Context())
	if err != nil {
		management.FailStoreError(w, err)
		return
	}

	clearSecrets := make(map[string]bool)
	incoming := oidc.Settings{
		HidePasswordLogin: input.HidePasswordLogin,
		Providers:         make([]oidc.ProviderConfig, 0, len(input.Providers)),
	}
	for _, p := range input.Providers {
		idKey := strings.ToLower(strings.TrimSpace(p.ID))
		if p.ClearClientSecret {
			clearSecrets[idKey] = true
		}
		incoming.Providers = append(incoming.Providers, oidc.ProviderConfig{
			ID:                  p.ID,
			Preset:              p.Preset,
			Enabled:             p.Enabled,
			ProviderName:        p.ProviderName,
			Issuer:              p.Issuer,
			ClientID:            p.ClientID,
			ClientSecret:        p.ClientSecret,
			Scopes:              p.Scopes,
			LoginMode:           p.LoginMode,
			PublicBaseURL:       p.PublicBaseURL,
			AllowPrivateNetwork: p.AllowPrivateNetwork,
			AccessPolicy:        p.AccessPolicy,
			AllowedEmails:       p.AllowedEmails,
			AllowedRoles:        p.AllowedRoles,
		})
	}
	merged := oidc.MergeSecrets(incoming, existing, clearSecrets)
	normalized, err := oidc.NormalizeAndValidateSettings(merged, h.allowLoopbackHTTP())
	if err != nil {
		management.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := h.Store.SetOIDCSettings(r.Context(), normalized); err != nil {
		management.FailStoreError(w, err)
		return
	}
	h.invalidateCache()
	management.OK(w, toSettingsView(normalized))
}

func (h *Handler) TestSettings(w http.ResponseWriter, r *http.Request) {
	input, err := management.DecodeTypedJSONBody[OIDCTestRequest](r.Body, h.BodyMax)
	if err != nil {
		management.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := h.oidcClient().TestProvider(r.Context(), oidc.ProviderConfig{
		Issuer:              input.Issuer,
		AllowPrivateNetwork: input.AllowPrivateNetwork,
	})
	if err != nil {
		management.Fail(w, http.StatusBadRequest, err.Error())
		return
	}
	management.OK(w, res)
}

// --- Helpers ---

func setTxCookie(w http.ResponseWriter, r *http.Request, tokenHash string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     txCookieName,
		Value:    tokenHash,
		Path:     txCookiePath,
		Secure:   management.IsHTTPSRequest(r),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
	})
}

func verifyTxCookie(r *http.Request, expectedHash string) bool {
	c, err := r.Cookie(txCookieName)
	if err != nil || c.Value == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(expectedHash)) == 1
}

func clearTxCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     txCookieName,
		Value:    "",
		Path:     txCookiePath,
		Secure:   management.IsHTTPSRequest(r),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Unix(0, 0),
		MaxAge:   -1,
	})
}

func redirectLoginError(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/login?sso_error="+url.QueryEscape(msg), http.StatusFound)
}

func sanitizeRedirectPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !strings.HasPrefix(trimmed, "/") {
		return ""
	}
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/\\") {
		return ""
	}
	for _, ch := range trimmed {
		if ch < 0x20 || ch == 0x7f || ch == '\\' {
			return ""
		}
	}
	return trimmed
}

func containsMode(modes []string, target string) bool {
	for _, m := range modes {
		if m == target {
			return true
		}
	}
	return false
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func newRefreshSecret() (string, []byte, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, err
	}
	secret := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(secret))
	return secret, sum[:], nil
}
