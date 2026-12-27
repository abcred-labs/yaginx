package oidc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	SettingKey          = "sso.oidc"
	PresetFeinianIDS    = "feinian-ids"
	PresetCustom        = "custom"
	MaxProviders        = 16
	DefaultFeinianIssuer = "https://ids.feinian.net"

	LoginModeAuto     = "auto"
	LoginModeDevice   = "device"
	LoginModeAuthCode = "auth_code"
	LoginModeBoth     = "both"

	AccessPolicyExistingOnly     = "existing_only"
	AccessPolicyAllowlist        = "allowlist"
	AccessPolicyAnyAuthenticated = "any_authenticated"

	// ManagedPasswordHashSentinel marks OIDC-provisioned accounts so password
	// login and password recovery always reject them.
	ManagedPasswordHashSentinel = "!oidc-managed!"
)

var providerIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Settings is the persisted multi-provider OIDC configuration stored under
// gateway_system_setting (setting_key = "sso.oidc").
type Settings struct {
	HidePasswordLogin bool             `json:"hidePasswordLogin"`
	Providers         []ProviderConfig `json:"providers"`
}

// ProviderConfig defines one OIDC identity provider.
type ProviderConfig struct {
	ID                  string   `json:"id"`
	Preset              string   `json:"preset,omitempty"`
	Enabled             bool     `json:"enabled"`
	ProviderName        string   `json:"providerName"`
	Issuer              string   `json:"issuer"`
	ClientID            string   `json:"clientId"`
	ClientSecret        string   `json:"clientSecret,omitempty"`
	Scopes              []string `json:"scopes"`
	LoginMode           string   `json:"loginMode"`
	PublicBaseURL       string   `json:"publicBaseUrl,omitempty"`
	AllowPrivateNetwork bool     `json:"allowPrivateNetwork"`
	AccessPolicy        string   `json:"accessPolicy"`
	AllowedEmails       []string `json:"allowedEmails"`
	AllowedRoles        []string `json:"allowedRoles"`
}

// DefaultFeinianIDSProvider returns the built-in disabled Feinian IDS preset.
// It contains no credentials, clientId, or personal emails.
func DefaultFeinianIDSProvider() ProviderConfig {
	return ProviderConfig{
		ID:            PresetFeinianIDS,
		Preset:        PresetFeinianIDS,
		Enabled:       false,
		ProviderName:  "Feinian IDS",
		Issuer:        DefaultFeinianIssuer,
		ClientID:      "",
		ClientSecret:  "",
		Scopes:        []string{"openid", "email", "profile", "roles"},
		LoginMode:     LoginModeAuto,
		PublicBaseURL: "",
		AccessPolicy:  AccessPolicyAllowlist,
		AllowedEmails: []string{},
		AllowedRoles:  []string{},
	}
}

// DefaultSettings returns the initial OIDC settings shown before the user saves
// any custom configuration: Feinian IDS pre-populated and disabled.
func DefaultSettings() Settings {
	return Settings{
		HidePasswordLogin: false,
		Providers:         []ProviderConfig{DefaultFeinianIDSProvider()},
	}
}

// DefaultCustomProvider returns a clean blank template for custom OIDC IdPs.
func DefaultCustomProvider(id string) ProviderConfig {
	return ProviderConfig{
		ID:            strings.TrimSpace(strings.ToLower(id)),
		Preset:        PresetCustom,
		Enabled:       false,
		ProviderName:  "Custom SSO",
		Issuer:        "",
		ClientID:      "",
		ClientSecret:  "",
		Scopes:        []string{"openid", "email", "profile"},
		LoginMode:     LoginModeAuto,
		PublicBaseURL: "",
		AccessPolicy:  AccessPolicyAllowlist,
		AllowedEmails: []string{},
		AllowedRoles:  []string{},
	}
}

// FindProvider locates a provider by ID (case-insensitive).
func (s Settings) FindProvider(id string) (ProviderConfig, bool) {
	needle := strings.TrimSpace(strings.ToLower(id))
	for _, p := range s.Providers {
		if strings.EqualFold(p.ID, needle) {
			return p, true
		}
	}
	return ProviderConfig{}, false
}

// HasActiveProvider reports whether at least one enabled provider has a usable
// login mode.
func (s Settings) HasActiveProvider() bool {
	for _, p := range s.Providers {
		if p.Enabled && len(EffectiveLoginModes(p)) > 0 {
			return true
		}
	}
	return false
}

// EffectiveHidePasswordLogin returns true only when hidePasswordLogin is
// requested AND at least one enabled provider can actually sign users in.
func (s Settings) EffectiveHidePasswordLogin() bool {
	return s.HidePasswordLogin && s.HasActiveProvider()
}

// EffectiveLoginModes returns the concrete login modes ("device", "auth_code")
// enabled for a provider. When publicBaseUrl is empty, auth_code is never
// enabled to prevent Host/X-Forwarded-Host redirect_uri injection.
func EffectiveLoginModes(p ProviderConfig) []string {
	hasBase := strings.TrimSpace(p.PublicBaseURL) != ""
	switch strings.TrimSpace(strings.ToLower(p.LoginMode)) {
	case LoginModeDevice:
		return []string{LoginModeDevice}
	case LoginModeAuthCode:
		if hasBase {
			return []string{LoginModeAuthCode}
		}
		return nil
	case LoginModeBoth:
		if hasBase {
			return []string{LoginModeAuthCode, LoginModeDevice}
		}
		return []string{LoginModeDevice}
	default: // auto
		if hasBase {
			return []string{LoginModeAuthCode}
		}
		return []string{LoginModeDevice}
	}
}

// CallbackURL returns the exact OAuth2 callback URL for a provider when
// publicBaseUrl is configured, or empty string otherwise.
func CallbackURL(p ProviderConfig) string {
	base := strings.TrimRight(strings.TrimSpace(p.PublicBaseURL), "/")
	if base == "" {
		return ""
	}
	return base + "/api/account/oidc/callback"
}

// ConfigHash computes a deterministic hash of a provider's discovery/client
// configuration for cache invalidation.
func (p ProviderConfig) ConfigHash() string {
	raw, _ := json.Marshal(struct {
		ID                  string   `json:"id"`
		Issuer              string   `json:"issuer"`
		ClientID            string   `json:"clientId"`
		AllowPrivateNetwork bool     `json:"allowPrivateNetwork"`
		Scopes              []string `json:"scopes"`
	}{
		ID:                  p.ID,
		Issuer:              p.Issuer,
		ClientID:            p.ClientID,
		AllowPrivateNetwork: p.AllowPrivateNetwork,
		Scopes:              p.Scopes,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:12])
}

// MergeSecrets preserves existing per-provider ClientSecret values when the
// incoming payload leaves ClientSecret blank, unless that provider ID is
// present in clearSecretIDs.
func MergeSecrets(incoming, existing Settings, clearSecretIDs map[string]bool) Settings {
	existingMap := make(map[string]string, len(existing.Providers))
	for _, p := range existing.Providers {
		existingMap[strings.ToLower(strings.TrimSpace(p.ID))] = p.ClientSecret
	}
	out := Settings{
		HidePasswordLogin: incoming.HidePasswordLogin,
		Providers:         make([]ProviderConfig, len(incoming.Providers)),
	}
	for i, p := range incoming.Providers {
		key := strings.ToLower(strings.TrimSpace(p.ID))
		if clearSecretIDs[key] {
			p.ClientSecret = ""
		} else if p.ClientSecret == "" {
			if prev, ok := existingMap[key]; ok {
				p.ClientSecret = prev
			}
		}
		out.Providers[i] = p
	}
	return out
}

// NormalizeAndValidateSettings normalizes and validates a multi-provider OIDC
// configuration. allowLoopbackHTTP should only be true in unit tests.
func NormalizeAndValidateSettings(in Settings, allowLoopbackHTTP bool) (Settings, error) {
	if len(in.Providers) > MaxProviders {
		return Settings{}, fmt.Errorf("at most %d OIDC providers are allowed", MaxProviders)
	}
	out := Settings{
		HidePasswordLogin: in.HidePasswordLogin,
		Providers:         make([]ProviderConfig, 0, len(in.Providers)),
	}
	seenIDs := make(map[string]struct{}, len(in.Providers))
	for i, p := range in.Providers {
		norm, err := normalizeAndValidateProvider(p, allowLoopbackHTTP)
		if err != nil {
			label := strings.TrimSpace(p.ID)
			if label == "" {
				label = fmt.Sprintf("provider[%d]", i)
			}
			return Settings{}, fmt.Errorf("oidc provider %q: %w", label, err)
		}
		if _, dup := seenIDs[norm.ID]; dup {
			return Settings{}, fmt.Errorf("duplicate oidc provider id %q", norm.ID)
		}
		seenIDs[norm.ID] = struct{}{}
		out.Providers = append(out.Providers, norm)
	}
	return out, nil
}

func normalizeAndValidateProvider(in ProviderConfig, allowLoopbackHTTP bool) (ProviderConfig, error) {
	p := in
	p.ID = strings.ToLower(strings.TrimSpace(p.ID))
	if !providerIDPattern.MatchString(p.ID) {
		return ProviderConfig{}, fmt.Errorf("id must match ^[a-z0-9][a-z0-9_-]{0,63}$")
	}
	p.Preset = strings.ToLower(strings.TrimSpace(p.Preset))
	if p.Preset == "" {
		if p.ID == PresetFeinianIDS {
			p.Preset = PresetFeinianIDS
		} else {
			p.Preset = PresetCustom
		}
	}
	p.ProviderName = strings.TrimSpace(p.ProviderName)
	if p.ProviderName == "" {
		p.ProviderName = p.ID
	}
	p.Issuer = strings.TrimSpace(p.Issuer)
	p.ClientID = strings.TrimSpace(p.ClientID)
	p.ClientSecret = strings.TrimSpace(p.ClientSecret)
	p.PublicBaseURL = strings.TrimRight(strings.TrimSpace(p.PublicBaseURL), "/")

	p.LoginMode = strings.ToLower(strings.TrimSpace(p.LoginMode))
	if p.LoginMode == "" {
		p.LoginMode = LoginModeAuto
	}
	switch p.LoginMode {
	case LoginModeAuto, LoginModeDevice, LoginModeAuthCode, LoginModeBoth:
	default:
		return ProviderConfig{}, fmt.Errorf("unsupported loginMode %q", p.LoginMode)
	}

	p.AccessPolicy = strings.ToLower(strings.TrimSpace(p.AccessPolicy))
	if p.AccessPolicy == "" {
		p.AccessPolicy = AccessPolicyAllowlist
	}
	switch p.AccessPolicy {
	case AccessPolicyExistingOnly, AccessPolicyAllowlist, AccessPolicyAnyAuthenticated:
	default:
		return ProviderConfig{}, fmt.Errorf("unsupported accessPolicy %q", p.AccessPolicy)
	}

	p.Scopes = normalizeStringList(p.Scopes, false)
	if len(p.Scopes) == 0 {
		p.Scopes = []string{"openid", "email", "profile"}
	} else if !slices.Contains(p.Scopes, "openid") {
		p.Scopes = append([]string{"openid"}, p.Scopes...)
	}

	emails, err := normalizeEmails(p.AllowedEmails)
	if err != nil {
		return ProviderConfig{}, err
	}
	p.AllowedEmails = emails
	p.AllowedRoles = normalizeStringList(p.AllowedRoles, false)

	if p.Issuer != "" {
		if err := ValidateEndpointURL(p.Issuer, allowLoopbackHTTP); err != nil {
			return ProviderConfig{}, fmt.Errorf("invalid issuer: %w", err)
		}
	}
	if p.PublicBaseURL != "" {
		if err := validatePublicBaseURL(p.PublicBaseURL); err != nil {
			return ProviderConfig{}, fmt.Errorf("invalid publicBaseUrl: %w", err)
		}
	}

	if p.Enabled {
		if p.Issuer == "" {
			return ProviderConfig{}, fmt.Errorf("issuer is required when enabled")
		}
		if p.ClientID == "" {
			return ProviderConfig{}, fmt.Errorf("clientId is required when enabled")
		}
		if (p.LoginMode == LoginModeAuthCode || p.LoginMode == LoginModeBoth) && p.PublicBaseURL == "" {
			return ProviderConfig{}, fmt.Errorf("publicBaseUrl is required for loginMode %q", p.LoginMode)
		}
		if p.AccessPolicy == AccessPolicyAllowlist && len(p.AllowedEmails) == 0 && len(p.AllowedRoles) == 0 {
			return ProviderConfig{}, fmt.Errorf("allowlist policy requires at least one allowedEmail or allowedRole")
		}
	}

	return p, nil
}

func validatePublicBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("scheme must be http or https")
	}
	if u.Host == "" {
		return fmt.Errorf("host is required")
	}
	if u.User != nil {
		return fmt.Errorf("userinfo is not allowed")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("query and fragment are not allowed")
	}
	return nil
}

func normalizeEmails(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		trimmed := strings.ToLower(strings.TrimSpace(raw))
		if trimmed == "" {
			continue
		}
		addr, err := mail.ParseAddress(trimmed)
		if err != nil || !strings.EqualFold(addr.Address, trimmed) {
			return nil, fmt.Errorf("invalid allowed email %q", raw)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out, nil
}

func normalizeStringList(in []string, lower bool) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]struct{}, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if lower {
			v = strings.ToLower(v)
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

// DiscoveryDocument captures the subset of OIDC Discovery metadata used by
// Yaginx. Issuer is preserved verbatim (including any trailing slash) for strict
// id_token and RFC 9207 iss comparison.
type DiscoveryDocument struct {
	Issuer                                  string   `json:"issuer"`
	AuthorizationEndpoint                   string   `json:"authorization_endpoint"`
	TokenEndpoint                           string   `json:"token_endpoint"`
	UserInfoEndpoint                        string   `json:"userinfo_endpoint"`
	DeviceAuthorizationEndpoint             string   `json:"device_authorization_endpoint"`
	JWKSURI                                 string   `json:"jwks_uri"`
	GrantTypesSupported                     []string `json:"grant_types_supported"`
	ScopesSupported                         []string `json:"scopes_supported"`
	CodeChallengeMethodsSupported           []string `json:"code_challenge_methods_supported"`
	AuthorizationResponseIssParamSupported  bool     `json:"authorization_response_iss_parameter_supported"`
}

// SupportsDeviceFlow reports whether the discovery document advertises RFC 8628
// device authorization support.
func (d DiscoveryDocument) SupportsDeviceFlow() bool {
	if strings.TrimSpace(d.DeviceAuthorizationEndpoint) == "" {
		return false
	}
	if len(d.GrantTypesSupported) == 0 {
		return true
	}
	return slices.Contains(d.GrantTypesSupported, "urn:ietf:params:oauth:grant-type:device_code")
}

// SupportsAuthCodePKCE reports whether authorization_code with S256 PKCE is
// supported.
func (d DiscoveryDocument) SupportsAuthCodePKCE() bool {
	if strings.TrimSpace(d.AuthorizationEndpoint) == "" || strings.TrimSpace(d.TokenEndpoint) == "" {
		return false
	}
	if len(d.CodeChallengeMethodsSupported) > 0 && !slices.Contains(d.CodeChallengeMethodsSupported, "S256") {
		return false
	}
	return true
}

// TestResult summarizes a live OIDC Discovery check for the UI / CLI / Setup.
type TestResult struct {
	Issuer             string   `json:"issuer"`
	SupportsDeviceFlow bool     `json:"supportsDeviceFlow"`
	SupportsAuthCode   bool     `json:"supportsAuthCode"`
	HasUserInfo        bool     `json:"hasUserInfo"`
	SupportsRFC9207Iss bool     `json:"supportsRfc9207Iss"`
	ScopesSupported    []string `json:"scopesSupported"`
}

// DeviceAuthResponse is the provider's RFC 8628 device authorization response.
type DeviceAuthResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete,omitempty"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// TokenResponse is the OAuth2 token endpoint response.
type TokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	IDToken     string `json:"id_token"`
	ExpiresIn   int    `json:"expires_in"`
	Scope       string `json:"scope"`
}

// IdentityClaims holds the verified identity extracted from id_token and
// optionally enriched from userinfo_endpoint.
type IdentityClaims struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Roles         []string
	IssuedAt      time.Time
}

// EvaluateAccess decides whether a verified identity is permitted to sign in
// under the provider's accessPolicy.
func EvaluateAccess(p ProviderConfig, id IdentityClaims) (allowed bool, autoCreate bool, reason string) {
	if !id.EmailVerified {
		return false, false, "OIDC account email is not verified"
	}
	if strings.TrimSpace(id.Email) == "" {
		return false, false, "OIDC account email is missing"
	}
	switch p.AccessPolicy {
	case AccessPolicyExistingOnly:
		return true, false, ""
	case AccessPolicyAnyAuthenticated:
		return true, true, ""
	case AccessPolicyAllowlist:
		for _, allowedEmail := range p.AllowedEmails {
			if strings.EqualFold(allowedEmail, id.Email) {
				return true, true, ""
			}
		}
		for _, allowedRole := range p.AllowedRoles {
			for _, userRole := range id.Roles {
				if strings.EqualFold(allowedRole, userRole) {
					return true, true, ""
				}
			}
		}
		return false, false, "account is not in the configured OIDC allowlist"
	default:
		return false, false, "unsupported OIDC access policy"
	}
}
