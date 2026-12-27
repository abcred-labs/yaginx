package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"yaginx-gateway/internal/acme"
	"yaginx-gateway/internal/auth"
	"yaginx-gateway/internal/bootstrap"
	"yaginx-gateway/internal/certificates"
	"yaginx-gateway/internal/config"
	"yaginx-gateway/internal/core"
	"yaginx-gateway/internal/database"
	"yaginx-gateway/internal/listeners"
	"yaginx-gateway/internal/management"
	managementserver "yaginx-gateway/internal/management/server"
	"yaginx-gateway/internal/observability"
	"yaginx-gateway/internal/platform/identity"
	"yaginx-gateway/internal/proxy"
	"yaginx-gateway/internal/repository"
	"yaginx-gateway/internal/retention"
	"yaginx-gateway/internal/telemetry"
)

func runServeSQLite(ctx context.Context, path string, cfg config.RuntimeDocument, validateOnly bool, stdout, stderr io.Writer) int {
	sqlitePath := cfg.SQLitePath()
	logger := bootstrap.NewLogger(stdout, cfg.String("observability", "logLevel"), cfg.String("observability", "logFormat"))

	db, err := database.OpenSQLite(ctx, sqlitePath)
	if err != nil {
		fmt.Fprintf(stderr, "open sqlite database: %v\n", err)
		return 1
	}
	defer db.Close()

	if err := database.EnsureSQLiteMigrated(ctx, db, stdout); err != nil {
		fmt.Fprintf(stderr, "sqlite migrations: %v\n", err)
		return 1
	}

	for _, warning := range cfg.Warnings {
		fmt.Fprintf(stderr, "configuration warning: %s\n", warning)
	}

	identityValue, err := identity.LoadOrCreate(cfg.String("node", "identityFile"))
	if err != nil {
		fmt.Fprintf(stderr, "node identity: %v\n", err)
		return 1
	}

	store := repository.NewSQLite(db)
	store.SetRuntimeIdentity(identityValue.NodeID, Version, Commit)

	runtimeSetting, err := store.GetRuntimeSetting(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "load shared runtime settings: %v\n", err)
		return 1
	}
	if runtimeSetting == nil || runtimeSetting.UpdatedAt == nil {
		shared, extractErr := config.ExtractSharedRuntime(cfg.Values)
		if extractErr != nil {
			fmt.Fprintf(stderr, "extract shared runtime settings: %v\n", extractErr)
			return 1
		}
		diff, diffErr := config.DiffSharedRuntimeToKV(shared)
		if diffErr != nil {
			fmt.Fprintf(stderr, "extract shared runtime settings: %v\n", diffErr)
			return 1
		}
		if len(diff) > 0 {
			runtimeSetting, err = store.PatchRuntimeSettings(ctx, management.RuntimeSettingPatchRequest{Values: diff})
			if err != nil {
				fmt.Fprintf(stderr, "initialize shared runtime settings: %v\n", err)
				return 1
			}
		}
	}
	if runtimeSetting != nil {
		for _, warning := range runtimeSetting.Warnings {
			fmt.Fprintf(stderr, "configuration warning: %s\n", warning)
		}
		if err := config.ApplySharedRuntime(runtimeSetting.Config, cfg.Values); err != nil {
			fmt.Fprintf(stderr, "validate shared runtime settings: %v\n", err)
			return 1
		}
	}
	if err := config.MigrateFileToBootstrap(path, cfg.Values); err != nil {
		fmt.Fprintf(stderr, "migrate local configuration to bootstrap: %v\n", err)
		return 1
	}

	settings, err := parseServeSettings(cfg)
	if err != nil {
		return failServe(stderr, err)
	}
	ipProfileTimeout, err := cfg.Duration("ipLookup", "timeout")
	if err != nil {
		return failServe(stderr, err)
	}
	store.SetIPProfileTimeout(ipProfileTimeout)

	runtimeMaterial, err := store.LoadOrCreateRuntimeMaterial(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "load runtime material: %v\n", err)
		return 1
	}
	keys := auth.Keys{
		Current:  runtimeMaterial.JWTCurrent,
		Previous: runtimeMaterial.JWTPrevious,
		Issuer:   cfg.String("security", "jwtIssuer"),
		Audience: cfg.String("security", "jwtAudience"),
		Session:  time.Duration(cfg.Int("security", "sessionSeconds")) * time.Second,
	}
	var activeKeys atomic.Value
	activeKeys.Store(keys)

	snapshot, err := store.LoadProxySnapshot(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "load proxy snapshot: %v\n", err)
		return 1
	}
	entries, err := store.LoadCertificates(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "load certificates: %v\n", err)
		return 1
	}
	certificatesManager := certificates.NewManager()
	if err := certificatesManager.Replace(entries); err != nil {
		fmt.Fprintf(stderr, "validate certificates: %v\n", err)
		return 1
	}
	proxySettings, err := runtimeProxySettings(cfg)
	if err != nil {
		return failServe(stderr, err)
	}
	business, err := proxy.NewConfigured(snapshot, proxySettings)
	if err != nil {
		return failServe(stderr, fmt.Errorf("proxy settings: %w", err))
	}
	certificatesManager.SetHostFilter(business.HasHost)

	httpAddress, err := cfg.ListenerAddress("http")
	if err != nil {
		return failServe(stderr, err)
	}
	proxyHTTPAddress, err := cfg.ListenerAddress("proxyHttp")
	if err != nil {
		return failServe(stderr, err)
	}
	httpsAddress, err := cfg.ListenerAddress("https")
	if err != nil {
		return failServe(stderr, err)
	}
	proxyHTTPSAddress, err := cfg.ListenerAddress("proxyHttps")
	if err != nil {
		return failServe(stderr, err)
	}
	h3Address, err := cfg.HTTP3Address()
	if err != nil {
		return failServe(stderr, err)
	}
	adminAddress, err := cfg.ManagementAddress()
	if err != nil {
		return failServe(stderr, err)
	}

	if validateOnly {
		fmt.Fprintf(stdout, "runtime validation (sqlite): ok (sites=%d certificates=%d db=%s)\n", len(snapshot.Sites), len(entries), filepath.Clean(sqlitePath))
		return 0
	}

	lifecycle, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var restartRequested atomic.Bool
	store.SetOnRestart(func() {
		restartRequested.Store(true)
		cancel()
	})

	otlpExportTimeout, err := cfg.Duration("observability.otlp", "exportTimeout")
	if err != nil {
		return failServe(stderr, err)
	}
	tracing, err := observability.NewTracing(lifecycle, observability.OTLPSettings{
		Enabled:       cfg.Bool("observability.otlp", "enabled"),
		Endpoint:      cfg.String("observability.otlp", "endpoint"),
		Protocol:      cfg.String("observability.otlp", "protocol"),
		Insecure:      cfg.Bool("observability.otlp", "insecure"),
		SampleRatio:   cfg.Float("observability.otlp", "sampleRatio"),
		ExportTimeout: otlpExportTimeout,
	}, Version, Commit)
	if err != nil {
		return failServe(stderr, err)
	}
	defer func() {
		shutdown, stop := context.WithTimeout(context.Background(), otlpExportTimeout)
		defer stop()
		_ = tracing.Shutdown(shutdown)
	}()

	var acmeWorker atomic.Pointer[acme.Worker]
	health := newHealthState(Version, Commit, identityValue.NodeID, "active")
	health.setSnapshot(snapshot.Revision, time.Now().UTC())
	metrics := observability.NewMetrics()
	setCertificateMetrics(metrics, "sqlite", entries)

	liteCaps := management.DefaultSQLiteCapabilities()
	api := managementserver.New(managementserver.Options{
		Store:        store,
		Catalog:      store,
		Capabilities: &liteCaps,
		KeysSource:   func() auth.Keys { return activeKeys.Load().(auth.Keys) },
		BodyMax:      int64(cfg.Int("admin", "apiBodyMaxBytes")),
		ActiveProxyRequests: metrics.ActiveProxyRequests,
		RuntimeSnapshot: func() management.GatewayRuntimeSnapshot {
			snap := metrics.RuntimeSnapshot()
			queues := make(map[string]management.GatewayRuntimeQueue, len(snap.Queues))
			for name, queue := range snap.Queues {
				queues[name] = management.GatewayRuntimeQueue{Depth: queue.Depth, BatchDepth: queue.BatchDepth, Dropped: queue.Dropped}
			}
			return management.GatewayRuntimeSnapshot{
				AsOf: snap.AsOf, HeapAllocBytes: snap.HeapAllocBytes, HeapInuseBytes: snap.HeapInuseBytes,
				ResidentBytes: snap.ResidentBytes, Goroutines: snap.Goroutines, ActiveRequests: snap.ActiveRequests, Queues: queues,
			}
		},
		ObserveManagementRequest: metrics.ObserveManagementRequest,
		Logger:                   logger,
		SessionIdleTimeout:       time.Duration(cfg.Int("security", "idleTimeoutSeconds")) * time.Second,
		SessionAbsoluteTimeout:   time.Duration(cfg.Int("security", "absoluteSeconds")) * time.Second,
		SessionRememberIdle:      time.Duration(cfg.Int("security", "rememberIdleSeconds")) * time.Second,
		SessionRememberAbsolute:  time.Duration(cfg.Int("security", "rememberAbsoluteSeconds")) * time.Second,
		ACME:                     acmeTrigger{store: store, worker: func() *acme.Worker { return acmeWorker.Load() }},
	})

	memoryKV := acme.NewMemoryKVStore()
	clusterID := identity.ClusterID("sqlite:" + filepath.Clean(sqlitePath) + ":" + identityValue.NodeID)

	admin := http.NewServeMux()
	admin.HandleFunc(cfg.String("observability", "livePath"), health.live)
	admin.HandleFunc(cfg.String("observability", "readyPath"), health.readyHandler)
	admin.HandleFunc("/healthz", health.live)
	admin.HandleFunc("/readyz", health.readyHandler)
	admin.Handle(cfg.String("observability", "metricsPath"), promhttp.HandlerFor(metrics.Registry, promhttp.HandlerOpts{}))
	admin.Handle("/api/key_value/", management.KeyValueHandler(memoryKV))
	admin.HandleFunc("/api/identity", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]any{"service": "yaginx", "clusterId": clusterID, "nodeId": identityValue.NodeID, "version": 1})
	})
	admin.Handle("/api/", api)
	admin.Handle("/mcp", management.MCPHandler(nil, func(requestContext context.Context, candidate string) bool {
		return store.ValidateAPIToken(requestContext, candidate)
	}))
	admin.HandleFunc("/.well-known/mcp.json", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_ = json.NewEncoder(w).Encode(map[string]any{"mcpServers": map[string]any{"yaginx": map[string]string{"url": scheme + "://" + r.Host + "/mcp"}}})
	})
	registerLoopbackProfiles(admin)
	admin.HandleFunc("/yaginx_console/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	admin.Handle("/", spaStaticWithCache(cfg.String("admin", "uiDirectory"), cfg.String("admin", "indexCacheControl"), cfg.String("admin", "hashedAssetCacheControl")))

	guardedAdmin, err := managementCIDRGuardWithLogger(cfg.Strings("management", "allowedCIDRs"), admin, logger)
	if err != nil {
		return failServe(stderr, fmt.Errorf("management.allowedCIDRs: %w", err))
	}
	guardedAdmin = tracing.Handler("management", guardedAdmin)
	adminServer := &http.Server{Addr: adminAddress, Handler: guardedAdmin, ReadHeaderTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	go func() {
		if err := adminServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("management listener stopped", "error", err)
		}
	}()

	// Low-frequency (30s) batched IP blacklist hit flusher without config reload.
	blacklistQueue := telemetry.NewQueue(10000)
	go func() {
		blacklistQueue.RunWithRetries(lifecycle, 30*time.Second, 1000, telemetry.BlacklistHitSink{Store: store}, 3)
	}()
	business.Record = func(event telemetry.Event) {
		metrics.ObserveProxy(event)
		if event.BlacklistRuleID != 0 {
			blacklistQueue.Record(event)
		}
	}

	go retention.AccountSessions{Store: store, Logger: logger}.Run(lifecycle)

	h3IdleTimeout, err := cfg.Duration("listeners.http3", "maxIdleTimeout")
	if err != nil {
		_ = adminServer.Shutdown(context.Background())
		return failServe(stderr, err)
	}
	coreListeners := core.ListenerPlan{
		HTTP: httpAddress, ProxyHTTP: proxyHTTPAddress, HTTPS: httpsAddress, ProxyHTTPS: proxyHTTPSAddress, HTTP3: h3Address,
		TrustedCIDRs: cfg.Strings("listeners.proxyProtocol", "trustedCIDRs"), RequireProxyProtocol: cfg.Bool("listeners.proxyProtocol", "requiredOnProxyListeners"),
		HeaderTimeout: settings.ProxyHeaderTimeout.String(), HTTP3MaxIdleTimeout: h3IdleTimeout.String(),
	}
	if err := persistRuntimeLKG(cfg.String("node", "snapshotFile"), snapshot, entries); err != nil {
		logger.Error("persist initial LKG snapshot", "error", err)
	}
	if err := persistCoreRuntime(snapshot, entries, coreListeners, proxySettings); err != nil {
		logger.Warn("persist initial core runtime", "error", err)
	}

	if cfg.Bool("acme", "enabled") {
		acmeScanInterval, e := cfg.Duration("acme", "scanIntervalMinimum")
		if e != nil {
			_ = adminServer.Shutdown(context.Background())
			return failServe(stderr, e)
		}
		acmeRenewBefore, e := cfg.Duration("acme", "renewBefore")
		if e != nil {
			_ = adminServer.Shutdown(context.Background())
			return failServe(stderr, e)
		}
		acmeLockRetry, e := cfg.Duration("acme", "lockRetryBase")
		if e != nil {
			_ = adminServer.Shutdown(context.Background())
			return failServe(stderr, e)
		}
		acmeLockJitter, e := cfg.Duration("acme", "lockRetryJitterMaximum")
		if e != nil {
			_ = adminServer.Shutdown(context.Background())
			return failServe(stderr, e)
		}
		acmeTemporaryMaximum, e := cfg.Duration("acme", "temporaryRetryMaximum")
		if e != nil {
			_ = adminServer.Shutdown(context.Background())
			return failServe(stderr, e)
		}
		acmeKeyValueTimeout, e := cfg.Duration("acme", "keyValueRequestTimeout")
		if e != nil {
			_ = adminServer.Shutdown(context.Background())
			return failServe(stderr, e)
		}
		keyValueBaseURL, kvErr := cfg.LocalACMEKeyValueBaseURL()
		if kvErr != nil {
			_ = adminServer.Shutdown(context.Background())
			return failServe(stderr, kvErr)
		}
		provider := acme.KeyValueProvider{
			BaseURL: keyValueBaseURL,
			SetPath: cfg.String("acme", "keyValueSetPath"),
			GetPath: cfg.String("acme", "keyValueGetPath"),
			Client: &http.Client{
				Timeout:       acmeKeyValueTimeout,
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
			},
		}
		business.ACMEChallenge = provider.Resolve
		worker, workerErr := acme.NewWorkerWithStore(store, acme.NewMemoryLocker(), identityValue.NodeID, acme.Settings{
			DirectoryURL:        cfg.String("acme", "directoryURL"),
			Email:               cfg.String("acme", "email"),
			ScanInterval:        acmeScanInterval,
			RenewBefore:         acmeRenewBefore,
			LockRetryBase:       acmeLockRetry,
			LockRetryJitter:     acmeLockJitter,
			TemporaryRetryMax:   acmeTemporaryMaximum,
			Provider:            provider,
			ObserveAttempt:      metrics.ObserveACMEAttempt,
			ObserveLockConflict: metrics.ObserveACMELockConflict,
		}, logger)
		if workerErr != nil {
			_ = adminServer.Shutdown(context.Background())
			return failServe(stderr, workerErr)
		}
		acmeWorker.Store(worker)
	}

	// In-process debounced reload on SQLite commit.
	reloadCh := make(chan struct{}, 1)
	var reloadMu sync.Mutex
	reload := func() {
		reloadMu.Lock()
		defer reloadMu.Unlock()
		started := time.Now()
		candidate, err := store.LoadProxySnapshot(lifecycle)
		if err != nil {
			logger.Error("retain LKG after sqlite proxy reload failure", "error", err)
			metrics.ObserveConfigRefresh("full", "failure", time.Since(started).Seconds())
			return
		}
		nextEntries, err := store.LoadCertificates(lifecycle)
		if err != nil {
			logger.Error("retain LKG after sqlite certificate reload failure", "error", err)
			metrics.ObserveConfigRefresh("full", "failure", time.Since(started).Seconds())
			return
		}
		if err := certificatesManager.Replace(nextEntries); err != nil {
			logger.Error("retain LKG after sqlite certificate validation failure", "error", err)
			metrics.ObserveConfigRefresh("full", "failure", time.Since(started).Seconds())
			return
		}
		setCertificateMetrics(metrics, "sqlite", nextEntries)
		if material, matErr := store.LoadRuntimeMaterial(lifecycle); matErr == nil {
			activeKeys.Store(auth.Keys{
				Current: material.JWTCurrent, Previous: material.JWTPrevious,
				Issuer: cfg.String("security", "jwtIssuer"), Audience: cfg.String("security", "jwtAudience"),
				Session: time.Duration(cfg.Int("security", "sessionSeconds")) * time.Second,
			})
		}
		business.Replace(candidate)
		health.setSnapshot(candidate.Revision, time.Now().UTC())
		metrics.SetConfigRevision(candidate.Revision, candidate.Revision)
		metrics.ObserveConfigRefresh("full", "success", time.Since(started).Seconds())
		if err := persistRuntimeLKG(cfg.String("node", "snapshotFile"), candidate, nextEntries); err != nil {
			logger.Error("persist LKG snapshot", "error", err)
		}
		if err := persistCoreRuntime(candidate, nextEntries, coreListeners, proxySettings); err != nil {
			logger.Error("retain prior core runtime after reload failure", "error", err)
		}
	}
	store.SetOnMutate(func(_ int64) {
		select {
		case reloadCh <- struct{}{}:
		default:
		}
	})
	go func() {
		debounce := settings.NotifyDebounce
		if debounce <= 0 {
			debounce = 100 * time.Millisecond
		}
		for {
			select {
			case <-lifecycle.Done():
				return
			case <-reloadCh:
			}
			timer := time.NewTimer(debounce)
			for {
				select {
				case <-lifecycle.Done():
					timer.Stop()
					return
				case <-reloadCh:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(debounce)
				case <-timer.C:
					reload()
					goto nextReload
				}
			}
		nextReload:
		}
	}()

	running, err := listeners.Start(listeners.Config{
		HTTP: httpAddress, ProxyHTTP: proxyHTTPAddress, HTTPS: httpsAddress, ProxyHTTPS: proxyHTTPSAddress, HTTP3: h3Address,
		TrustedCIDRs: cfg.Strings("listeners.proxyProtocol", "trustedCIDRs"), RequireProxyProtocol: cfg.Bool("listeners.proxyProtocol", "requiredOnProxyListeners"),
		HeaderTimeout: settings.ProxyHeaderTimeout, ActivityTimeout: proxySettings.ActivityTimeout, HTTP3MaxIdleTimeout: h3IdleTimeout,
		MaxConcurrentRequests: proxySettings.MaxConcurrentRequests, MaxRequestHeaderBytes: proxySettings.MaxRequestHeaderBytes, MaxRequestBodyBytes: proxySettings.MaxRequestBodyBytes,
		TLS: certificatesManager.TLSConfig(), Handler: business, Logger: logger,
		TrackRequest: metrics.TrackProxyRequest, ObserveConcurrentRejection: metrics.ObserveConcurrentRejection,
		ObserveTLSHandshakeRejection: metrics.ObserveTLSHandshakeRejection, Instrument: tracing.Handler,
	})
	if err != nil {
		_ = adminServer.Shutdown(context.Background())
		fmt.Fprintf(stderr, "start business listeners: %v\n", err)
		return 1
	}
	health.setReady([]string{httpAddress, proxyHTTPAddress, httpsAddress, proxyHTTPSAddress})
	if worker := acmeWorker.Load(); worker != nil {
		go worker.Run(lifecycle)
	}
	logger.Info("gateway listeners started (sqlite lite mode)", "node", identityValue.NodeID, "management", adminAddress, "sqlite", filepath.Clean(sqlitePath))

	<-lifecycle.Done()
	shutdownCtx, stop := context.WithTimeout(context.Background(), settings.ShutdownGracePeriod)
	defer stop()
	_ = running.Close(shutdownCtx)
	_ = adminServer.Shutdown(shutdownCtx)
	if restartRequested.Load() {
		return 75
	}
	return 0
}
