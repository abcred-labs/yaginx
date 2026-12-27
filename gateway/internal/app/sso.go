package app

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
	"yaginx-gateway/internal/config"
	"yaginx-gateway/internal/database"
	"yaginx-gateway/internal/oidc"
	"yaginx-gateway/internal/repository"
)

const ssoUsage = `Usage:
  yaginx sso show [--config <path>] [--id <provider-id>] [--json]
  yaginx sso configure [--config <path>] [--id <provider-id>] [options]
  yaginx sso test [--config <path>] [--id <provider-id>] [--issuer <url>] [--allow-private-network]
  yaginx sso disable [--config <path>] [--id <provider-id> | --all]
  yaginx sso delete --id <provider-id> [--config <path>]

Notes:
  - Omitting --id in configure/disable defaults to the built-in "feinian-ids" provider.
  - Client secrets are never accepted as plaintext CLI flags; use --client-secret-stdin,
    the YAGINX_OIDC_CLIENT_SECRET environment variable, or --client-secret-prompt.
`

type ssoStore interface {
	GetOIDCSettings(context.Context) (oidc.Settings, error)
	SetOIDCSettings(context.Context, oidc.Settings) error
}

func runSSO(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, ssoUsage)
		return 2
	}
	switch args[0] {
	case "show":
		return runSSOShow(ctx, args[1:], stdout, stderr)
	case "configure":
		return runSSOConfigure(ctx, args[1:], stdout, stderr)
	case "test":
		return runSSOTest(ctx, args[1:], stdout, stderr)
	case "disable":
		return runSSODisable(ctx, args[1:], stdout, stderr)
	case "delete":
		return runSSODelete(ctx, args[1:], stdout, stderr)
	case "help", "--help", "-h":
		fmt.Fprint(stdout, ssoUsage)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown sso subcommand %q\n\n%s", args[0], ssoUsage)
		return 2
	}
}

func withSSOStore(ctx context.Context, cfgPath string, stderr io.Writer, fn func(ssoStore) int) int {
	cfg, err := config.LoadRuntime(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "load configuration: %v\n", err)
		return 1
	}
	if cfg.IsSQLite() {
		db, err := database.OpenSQLite(ctx, cfg.SQLitePath())
		if err != nil {
			fmt.Fprintf(stderr, "open sqlite database: %v\n", err)
			return 1
		}
		defer db.Close()
		return fn(repository.NewSQLite(db))
	}
	poolOptions, err := runtimePoolOptions(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "database configuration: %v\n", err)
		return 1
	}
	pool, err := database.NewRuntimePool(ctx, cfg.DatabaseDSN(), poolOptions)
	if err != nil {
		fmt.Fprintf(stderr, "database pool: %v\n", err)
		return 1
	}
	defer pool.Close()
	return fn(repository.New(pool))
}

func runSSOShow(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sso show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := configPath(fs)
	id := fs.String("id", "", "filter to a single provider id")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return withSSOStore(ctx, *path, stderr, func(store ssoStore) int {
		settings, err := store.GetOIDCSettings(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "load OIDC settings: %v\n", err)
			return 1
		}
		type providerOut struct {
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
		list := make([]providerOut, 0, len(settings.Providers))
		for _, p := range settings.Providers {
			if *id != "" && !strings.EqualFold(p.ID, strings.TrimSpace(*id)) {
				continue
			}
			list = append(list, providerOut{
				ID:                  p.ID,
				Preset:              p.Preset,
				Enabled:             p.Enabled,
				ProviderName:        p.ProviderName,
				Issuer:              p.Issuer,
				ClientID:            p.ClientID,
				HasClientSecret:     p.ClientSecret != "",
				Scopes:              p.Scopes,
				LoginMode:           p.LoginMode,
				EffectiveModes:      oidc.EffectiveLoginModes(p),
				PublicBaseURL:       p.PublicBaseURL,
				CallbackURL:         oidc.CallbackURL(p),
				AllowPrivateNetwork: p.AllowPrivateNetwork,
				AccessPolicy:        p.AccessPolicy,
				AllowedEmails:       p.AllowedEmails,
				AllowedRoles:        p.AllowedRoles,
			})
		}
		if *id != "" && len(list) == 0 {
			fmt.Fprintf(stderr, "OIDC provider %q not found\n", *id)
			return 1
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(struct {
				HidePasswordLogin bool          `json:"hidePasswordLogin"`
				Providers         []providerOut `json:"providers"`
			}{
				HidePasswordLogin: settings.HidePasswordLogin,
				Providers:         list,
			})
			return 0
		}
		fmt.Fprintf(stdout, "hidePasswordLogin: %v\n", settings.HidePasswordLogin)
		for _, p := range list {
			fmt.Fprintf(stdout, "- %s (%s) enabled=%v mode=%s effective=%v issuer=%s clientId=%s secret=%v policy=%s\n",
				p.ID, p.ProviderName, p.Enabled, p.LoginMode, p.EffectiveModes, p.Issuer, p.ClientID, p.HasClientSecret, p.AccessPolicy)
			if p.CallbackURL != "" {
				fmt.Fprintf(stdout, "  callbackUrl: %s\n", p.CallbackURL)
			}
			if len(p.AllowedEmails) > 0 {
				fmt.Fprintf(stdout, "  allowedEmails: %s\n", strings.Join(p.AllowedEmails, ", "))
			}
			if len(p.AllowedRoles) > 0 {
				fmt.Fprintf(stdout, "  allowedRoles: %s\n", strings.Join(p.AllowedRoles, ", "))
			}
		}
		return 0
	})
}

func runSSOConfigure(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sso configure", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := configPath(fs)
	id := fs.String("id", oidc.PresetFeinianIDS, "provider id (default: feinian-ids)")
	providerName := fs.String("provider-name", "", "display name shown on login button")
	issuer := fs.String("issuer", "", "OIDC issuer URL")
	clientID := fs.String("client-id", "", "OAuth2 client_id")
	loginMode := fs.String("login-mode", "", "auto | device | auth_code | both")
	publicBaseURL := fs.String("public-base-url", "", "fixed management base URL for auth_code callbacks")
	scopes := fs.String("scopes", "", "comma-separated scopes")
	accessPolicy := fs.String("access-policy", "", "existing_only | allowlist | any_authenticated")
	allowedEmails := fs.String("allowed-emails", "", "comma-separated allowed emails")
	allowedRoles := fs.String("allowed-roles", "", "comma-separated allowed roles")
	enabledStr := fs.String("enabled", "", "true | false")
	allowPrivateStr := fs.String("allow-private-network", "", "true | false")
	hidePasswordStr := fs.String("hide-password-login", "", "true | false")
	secretStdin := fs.Bool("client-secret-stdin", false, "read client_secret from stdin")
	secretPrompt := fs.Bool("client-secret-prompt", false, "prompt interactively for client_secret")
	clearSecret := fs.Bool("clear-client-secret", false, "clear stored client_secret (switch to Public Client)")
	verify := fs.Bool("verify", false, "test live OIDC Discovery before saving")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	targetID := strings.ToLower(strings.TrimSpace(*id))
	if targetID == "" {
		targetID = oidc.PresetFeinianIDS
	}

	return withSSOStore(ctx, *path, stderr, func(store ssoStore) int {
		settings, err := store.GetOIDCSettings(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "load OIDC settings: %v\n", err)
			return 1
		}

		idx := -1
		for i, p := range settings.Providers {
			if strings.EqualFold(p.ID, targetID) {
				idx = i
				break
			}
		}
		var current oidc.ProviderConfig
		if idx >= 0 {
			current = settings.Providers[idx]
		} else if targetID == oidc.PresetFeinianIDS {
			current = oidc.DefaultFeinianIDSProvider()
		} else {
			current = oidc.DefaultCustomProvider(targetID)
		}

		if *providerName != "" {
			current.ProviderName = *providerName
		}
		if *issuer != "" {
			current.Issuer = *issuer
		}
		if *clientID != "" {
			current.ClientID = *clientID
		}
		if *loginMode != "" {
			current.LoginMode = *loginMode
		}
		if fsVisited(fs, "public-base-url") {
			current.PublicBaseURL = *publicBaseURL
		}
		if *scopes != "" {
			current.Scopes = splitCSV(*scopes)
		}
		if *accessPolicy != "" {
			current.AccessPolicy = *accessPolicy
		}
		if fsVisited(fs, "allowed-emails") {
			current.AllowedEmails = splitCSV(*allowedEmails)
		}
		if fsVisited(fs, "allowed-roles") {
			current.AllowedRoles = splitCSV(*allowedRoles)
		}
		if *enabledStr != "" {
			v, err := parseBoolFlag("enabled", *enabledStr)
			if err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 2
			}
			current.Enabled = v
		}
		if *allowPrivateStr != "" {
			v, err := parseBoolFlag("allow-private-network", *allowPrivateStr)
			if err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 2
			}
			current.AllowPrivateNetwork = v
		}
		if *hidePasswordStr != "" {
			v, err := parseBoolFlag("hide-password-login", *hidePasswordStr)
			if err != nil {
				fmt.Fprintf(stderr, "%v\n", err)
				return 2
			}
			settings.HidePasswordLogin = v
		}

		if *clearSecret {
			current.ClientSecret = ""
		} else if *secretStdin {
			raw, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
			if err != nil {
				fmt.Fprintf(stderr, "read client secret from stdin: %v\n", err)
				return 1
			}
			current.ClientSecret = strings.TrimSpace(string(raw))
		} else if *secretPrompt {
			if !term.IsTerminal(int(os.Stdin.Fd())) {
				fmt.Fprintln(stderr, "--client-secret-prompt requires an interactive terminal")
				return 1
			}
			fmt.Fprint(stderr, "OIDC client secret: ")
			raw, err := term.ReadPassword(int(os.Stdin.Fd()))
			fmt.Fprintln(stderr)
			if err != nil {
				fmt.Fprintf(stderr, "read client secret: %v\n", err)
				return 1
			}
			current.ClientSecret = strings.TrimSpace(string(raw))
		} else if envSecret := strings.TrimSpace(os.Getenv("YAGINX_OIDC_CLIENT_SECRET")); envSecret != "" {
			current.ClientSecret = envSecret
		}

		if idx >= 0 {
			settings.Providers[idx] = current
		} else {
			settings.Providers = append(settings.Providers, current)
		}

		normalized, err := oidc.NormalizeAndValidateSettings(settings, false)
		if err != nil {
			fmt.Fprintf(stderr, "validation failed: %v\n", err)
			return 1
		}

		if *verify {
			p, _ := normalized.FindProvider(targetID)
			res, err := oidc.NewClient().TestProvider(ctx, p)
			if err != nil {
				fmt.Fprintf(stderr, "OIDC discovery verification failed: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "discovery ok: issuer=%s deviceFlow=%v authCode=%v userInfo=%v\n",
				res.Issuer, res.SupportsDeviceFlow, res.SupportsAuthCode, res.HasUserInfo)
		}

		if err := store.SetOIDCSettings(ctx, normalized); err != nil {
			fmt.Fprintf(stderr, "save OIDC settings: %v\n", err)
			return 1
		}
		p, _ := normalized.FindProvider(targetID)
		fmt.Fprintf(stdout, "saved OIDC provider %q (enabled=%v effectiveModes=%v)\n", p.ID, p.Enabled, oidc.EffectiveLoginModes(p))
		return 0
	})
}

func runSSOTest(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sso test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := configPath(fs)
	id := fs.String("id", oidc.PresetFeinianIDS, "provider id to test")
	issuer := fs.String("issuer", "", "override issuer URL (no database needed when set)")
	allowPrivate := fs.Bool("allow-private-network", false, "allow private RFC1918/ULA network issuer")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*issuer) != "" {
		res, err := oidc.NewClient().TestProvider(ctx, oidc.ProviderConfig{
			Issuer:              *issuer,
			AllowPrivateNetwork: *allowPrivate,
		})
		if err != nil {
			fmt.Fprintf(stderr, "discovery failed: %v\n", err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	}
	return withSSOStore(ctx, *path, stderr, func(store ssoStore) int {
		settings, err := store.GetOIDCSettings(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "load OIDC settings: %v\n", err)
			return 1
		}
		p, ok := settings.FindProvider(*id)
		if !ok {
			fmt.Fprintf(stderr, "OIDC provider %q not found\n", *id)
			return 1
		}
		if *allowPrivate {
			p.AllowPrivateNetwork = true
		}
		res, err := oidc.NewClient().TestProvider(ctx, p)
		if err != nil {
			fmt.Fprintf(stderr, "discovery failed: %v\n", err)
			return 1
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return 0
	})
}

func runSSODisable(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sso disable", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := configPath(fs)
	id := fs.String("id", oidc.PresetFeinianIDS, "provider id to disable")
	all := fs.Bool("all", false, "disable all configured OIDC providers")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return withSSOStore(ctx, *path, stderr, func(store ssoStore) int {
		settings, err := store.GetOIDCSettings(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "load OIDC settings: %v\n", err)
			return 1
		}
		changed := 0
		for i := range settings.Providers {
			if *all || strings.EqualFold(settings.Providers[i].ID, strings.TrimSpace(*id)) {
				settings.Providers[i].Enabled = false
				changed++
			}
		}
		if changed == 0 {
			fmt.Fprintf(stderr, "OIDC provider %q not found\n", *id)
			return 1
		}
		if *all {
			settings.HidePasswordLogin = false
		}
		if err := store.SetOIDCSettings(ctx, settings); err != nil {
			fmt.Fprintf(stderr, "save OIDC settings: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "disabled %d OIDC provider(s)\n", changed)
		return 0
	})
}

func runSSODelete(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sso delete", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := configPath(fs)
	id := fs.String("id", "", "provider id to delete (required)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	targetID := strings.TrimSpace(*id)
	if targetID == "" {
		fmt.Fprintln(stderr, "--id is required")
		return 2
	}
	return withSSOStore(ctx, *path, stderr, func(store ssoStore) int {
		settings, err := store.GetOIDCSettings(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "load OIDC settings: %v\n", err)
			return 1
		}
		next := make([]oidc.ProviderConfig, 0, len(settings.Providers))
		removed := false
		for _, p := range settings.Providers {
			if strings.EqualFold(p.ID, targetID) {
				removed = true
				continue
			}
			next = append(next, p)
		}
		if !removed {
			fmt.Fprintf(stderr, "OIDC provider %q not found\n", targetID)
			return 1
		}
		settings.Providers = next
		if err := store.SetOIDCSettings(ctx, settings); err != nil {
			fmt.Fprintf(stderr, "save OIDC settings: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "deleted OIDC provider %q\n", targetID)
		return 0
	})
}

func fsVisited(fs *flag.FlagSet, name string) bool {
	visited := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			visited = true
		}
	})
	return visited
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func parseBoolFlag(name, raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes":
		return true, nil
	case "false", "0", "no":
		return false, nil
	default:
		return false, fmt.Errorf("invalid boolean for --%s: %q", name, raw)
	}
}
