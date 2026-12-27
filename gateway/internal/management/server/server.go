// Package server assembles the management API from its domain packages. It is
// the only place that knows the full operation surface; each domain package
// knows only its own.
package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"yaginx-gateway/internal/auth"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/management/account"
	"yaginx-gateway/internal/management/acmeadmin"
	"yaginx-gateway/internal/management/analytics"
	"yaginx-gateway/internal/management/credentials"
	"yaginx-gateway/internal/management/diagnostics"
	"yaginx-gateway/internal/management/history"
	"yaginx-gateway/internal/management/ipblacklist"
	"yaginx-gateway/internal/management/nodes"
	"yaginx-gateway/internal/management/oidcauth"
	"yaginx-gateway/internal/management/settings"
	"yaginx-gateway/internal/management/systemerrors"
	"yaginx-gateway/internal/management/webdomain"
	"yaginx-gateway/internal/management/website"
	"yaginx-gateway/internal/oidc"
)

// Store is the core management repository required by every storage mode
// (both PostgreSQL Full Mode and SQLite Lite Mode). Optional multi-node,
// request-history, telemetry-analytics, and PostgreSQL-diagnostics slices are
// discovered automatically via interface assertion or supplied on Options.
type Store interface {
	account.Store
	website.Store
	webdomain.Store
	settings.Store
	credentials.Store
	ipblacklist.Store
}

type Options struct {
	Store Store
	// Optional feature slices. When nil, New attempts to assert them from Store;
	// if still absent, the corresponding routes return 501 FEATURE_REQUIRES_POSTGRES.
	Nodes               nodes.Store
	History             history.Store
	Analytics           analytics.Store
	Catalog             analytics.CatalogStore
	DiagnosticsOverview diagnostics.OverviewStore
	DiagnosticsDatabase diagnostics.DatabaseStore
	// SystemErrors is optional. A deployment whose repository does not record
	// system errors answers the search operation with 501.
	SystemErrors systemerrors.Store
	// Capabilities overrides the derived storage/feature capabilities reported
	// by GET /api/system/capabilities.
	Capabilities *management.SystemCapabilities
	Keys         auth.Keys
	KeysSource   func() auth.Keys
	BodyMax      int64
	// Refresh-session idle/absolute durations. See account.Handler for the
	// fallback defaults used when these are left zero (e.g. in tests).
	SessionIdleTimeout       time.Duration
	SessionAbsoluteTimeout   time.Duration
	SessionRememberIdle      time.Duration
	SessionRememberAbsolute  time.Duration
	ActiveProxyRequests      func() int64
	RuntimeSnapshot          func() management.GatewayRuntimeSnapshot
	ObserveManagementRequest management.ObserveRequest
	Logger                   *slog.Logger
	RecordSystemError        func(context.Context, string, string, string, string, error)
	// ACME is optional. A deployment that does not wire one up answers the
	// console's certificate-request/status operations with 501.
	ACME webdomain.ACME
	// OIDCStore / OIDCFlowStore / OIDCClient are optional; when nil, New
	// asserts Store/FlowStore from Options.Store and falls back to an
	// in-memory FlowStore (used by SQLite Lite Mode) and default OIDC client.
	OIDCStore     oidcauth.Store
	OIDCFlowStore oidc.FlowStore
	OIDCClient    *oidc.Client
}

// New builds the management API router.
func New(options Options) http.Handler {
	if options.BodyMax <= 0 {
		options.BodyMax = management.DefaultBodyMax
	}
	keys := func() auth.Keys {
		if options.KeysSource != nil {
			return options.KeysSource()
		}
		return options.Keys
	}

	nodesStore := options.Nodes
	if nodesStore == nil {
		nodesStore, _ = options.Store.(nodes.Store)
	}
	historyStore := options.History
	if historyStore == nil {
		historyStore, _ = options.Store.(history.Store)
	}
	analyticsStore := options.Analytics
	if analyticsStore == nil {
		analyticsStore, _ = options.Store.(analytics.Store)
	}
	catalogStore := options.Catalog
	if catalogStore == nil {
		catalogStore, _ = options.Store.(analytics.CatalogStore)
	}
	diagnosticsOverview := options.DiagnosticsOverview
	if diagnosticsOverview == nil {
		diagnosticsOverview, _ = options.Store.(diagnostics.OverviewStore)
	}
	diagnosticsDatabase := options.DiagnosticsDatabase
	if diagnosticsDatabase == nil {
		diagnosticsDatabase, _ = options.Store.(diagnostics.DatabaseStore)
	}

	capabilities := resolveCapabilities(options, nodesStore, historyStore, analyticsStore, diagnosticsDatabase)

	accounts := account.Handler{
		Store: options.Store, Keys: keys, BodyMax: options.BodyMax,
		IdleTimeout: options.SessionIdleTimeout, AbsoluteTimeout: options.SessionAbsoluteTimeout,
		RememberIdle: options.SessionRememberIdle, RememberAbsolute: options.SessionRememberAbsolute,
	}
	oidcStore := options.OIDCStore
	if oidcStore == nil {
		oidcStore, _ = options.Store.(oidcauth.Store)
	}
	oidcFlows := options.OIDCFlowStore
	if oidcFlows == nil {
		if fs, ok := options.Store.(oidc.FlowStore); ok {
			oidcFlows = fs
		} else {
			oidcFlows = oidc.NewMemoryFlowStore()
		}
	}
	oidcClient := options.OIDCClient
	if oidcClient == nil {
		oidcClient = oidc.NewClient()
	}
	oidcHandler := &oidcauth.Handler{
		Store: oidcStore, Flows: oidcFlows, Client: oidcClient, Keys: keys, BodyMax: options.BodyMax,
		IdleTimeout: options.SessionIdleTimeout, AbsoluteTimeout: options.SessionAbsoluteTimeout,
		RememberIdle: options.SessionRememberIdle, RememberAbsolute: options.SessionRememberAbsolute,
	}
	websites := &website.Handler{Store: options.Store, BodyMax: options.BodyMax}
	domains := webdomain.Handler{Store: options.Store, ACME: options.ACME, BodyMax: options.BodyMax}
	systemSettings := settings.Handler{Store: options.Store, BodyMax: options.BodyMax}
	apiCredentials := credentials.Handler{Store: options.Store, BodyMax: options.BodyMax}
	fleet := nodes.Handler{Store: nodesStore, BodyMax: options.BodyMax}
	blacklist := ipblacklist.Handler{Store: options.Store, BodyMax: options.BodyMax}
	requests := history.Handler{Store: historyStore, BodyMax: options.BodyMax}
	errorJournal := systemerrors.Handler{Store: options.SystemErrors, BodyMax: options.BodyMax}
	infra := diagnostics.Handler{
		OverviewStore: diagnosticsOverview,
		DatabaseStore: diagnosticsDatabase,
		Observe:       options.ObserveManagementRequest,
		Runtime:       options.RuntimeSnapshot,
	}
	traffic := analytics.Handler{
		Store:               analyticsStore,
		CatalogStore:        catalogStore,
		BodyMax:             options.BodyMax,
		ActiveProxyRequests: options.ActiveProxyRequests,
		Observe:             options.ObserveManagementRequest,
	}

	r := chi.NewRouter()
	r.Use(management.RequestJournal(options.Logger, options.RecordSystemError))
	r.Route("/api", func(r chi.Router) {
		accounts.Routes(r)
		oidcHandler.PublicRoutes(r)
		// A gateway node calls these two before it holds any console
		// credential, so they sit outside the bearer-guarded group.
		fleet.PublicRoutes(r)
		r.Group(func(r chi.Router) {
			r.Use(management.RequireBearerSource(keys))
			r.Get("/system/capabilities", func(w http.ResponseWriter, _ *http.Request) {
				management.OK(w, capabilities)
			})
			accounts.AuthenticatedRoutes(r)
			oidcHandler.AuthenticatedRoutes(r)
			websites.Routes(r)
			domains.Routes(r)
			systemSettings.Routes(r)
			if acmeStore, ok := options.Store.(acmeadmin.Store); ok {
				acmeHandler := acmeadmin.Handler{Store: acmeStore, BodyMax: options.BodyMax, ACME: options.ACME, Logger: options.Logger}
				if logStore, logOK := options.Store.(interface {
					SearchSystemErrors(context.Context, management.SystemErrorSearchQuery) (management.SystemErrorPage, error)
				}); logOK {
					acmeHandler.Logs = logStore
				}
				acmeHandler.Routes(r)
			}
			apiCredentials.Routes(r)
			fleet.Routes(r)
			blacklist.Routes(r)
			requests.Routes(r)
			errorJournal.Routes(r)
			infra.Routes(r)
			traffic.Routes(r)
		})
	})
	return r
}

func resolveCapabilities(
	options Options,
	nodesStore nodes.Store,
	historyStore history.Store,
	analyticsStore analytics.Store,
	diagnosticsDatabase diagnostics.DatabaseStore,
) management.SystemCapabilities {
	if options.Capabilities != nil {
		return *options.Capabilities
	}
	caps := management.DefaultPostgresCapabilities()
	caps.Features.MultiNode = nodesStore != nil
	caps.Features.RequestHistory = historyStore != nil
	caps.Features.Analytics = analyticsStore != nil
	caps.Features.DatabaseDiagnostics = diagnosticsDatabase != nil
	caps.Features.SystemErrors = options.SystemErrors != nil
	return caps
}
