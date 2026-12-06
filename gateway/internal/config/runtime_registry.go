package config

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
)

// RuntimeSettingPrefix prefixes every individual shared runtime setting row in
// gateway_system_setting. All keys are lowercase snake_case segments separated
// by dots to satisfy ck_gateway_system_setting_key.
const RuntimeSettingPrefix = "runtime."

var validSystemSettingKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,127}$`)

// RuntimeSettingSpec declares a single shared runtime key stored independently
// in gateway_system_setting.
type RuntimeSettingSpec struct {
	Key       string   `json:"key"`
	Path      []string `json:"path"`
	Group     string   `json:"group"`
	ValueType string   `json:"valueType"`
	ApplyMode string   `json:"applyMode"`
	Default   any      `json:"default,omitempty"`
}

type runtimeSpecDef struct {
	key       string
	path      []string
	group     string
	valueType string
}

var runtimeSpecDefs = []runtimeSpecDef{
	// Proxy
	{key: "runtime.proxy.activity_timeout", path: []string{"proxy", "activityTimeout"}, group: "proxy", valueType: "duration"},
	{key: "runtime.proxy.response_header_timeout", path: []string{"proxy", "responseHeaderTimeout"}, group: "proxy", valueType: "duration"},
	{key: "runtime.proxy.max_concurrent_requests", path: []string{"proxy", "maxConcurrentRequests"}, group: "proxy", valueType: "integer"},
	{key: "runtime.proxy.max_request_body_bytes", path: []string{"proxy", "maxRequestBodyBytes"}, group: "proxy", valueType: "integer"},
	{key: "runtime.proxy.max_request_header_bytes", path: []string{"proxy", "maxRequestHeaderBytes"}, group: "proxy", valueType: "integer"},
	{key: "runtime.proxy.max_idle_connections_per_host", path: []string{"proxy", "maxIdleConnectionsPerHost"}, group: "proxy", valueType: "integer"},
	{key: "runtime.proxy.max_idle_connections", path: []string{"proxy", "maxIdleConnections"}, group: "advanced", valueType: "integer"},
	{key: "runtime.proxy.idle_connection_timeout", path: []string{"proxy", "idleConnectionTimeout"}, group: "advanced", valueType: "duration"},
	{key: "runtime.proxy.expect_continue_timeout", path: []string{"proxy", "expectContinueTimeout"}, group: "advanced", valueType: "duration"},
	{key: "runtime.proxy.real_ip", path: []string{"proxy", "realIP"}, group: "network", valueType: "object"},
	{key: "runtime.proxy.upstream_expect_continue", path: []string{"proxy", "upstreamExpectContinue"}, group: "advanced", valueType: "object"},
	{key: "runtime.proxy.ip_blacklist_cidrs", path: []string{"proxy", "ipBlacklistCIDRs"}, group: "advanced", valueType: "string_array"},

	// Network & listeners
	{key: "runtime.management.allowed_cidrs", path: []string{"management", "allowedCIDRs"}, group: "network", valueType: "string_array"},
	{key: "runtime.listeners.proxy_protocol.header_timeout", path: []string{"listeners", "proxyProtocol", "headerTimeout"}, group: "network", valueType: "duration"},
	{key: "runtime.listeners.proxy_protocol.trusted_cidrs", path: []string{"listeners", "proxyProtocol", "trustedCIDRs"}, group: "network", valueType: "string_array"},
	{key: "runtime.listeners.proxy_protocol.required_on_proxy_listeners", path: []string{"listeners", "proxyProtocol", "requiredOnProxyListeners"}, group: "advanced", valueType: "boolean"},

	// Collection: trafficAggregation & requestHistory
	{key: "runtime.traffic_aggregation.enabled", path: []string{"trafficAggregation", "enabled"}, group: "collection", valueType: "boolean"},
	{key: "runtime.traffic_aggregation.record_unknown_hosts", path: []string{"trafficAggregation", "recordUnknownHosts"}, group: "collection", valueType: "boolean"},
	{key: "runtime.traffic_aggregation.flush_interval", path: []string{"trafficAggregation", "flushInterval"}, group: "collection", valueType: "duration"},
	{key: "runtime.traffic_aggregation.retention_days", path: []string{"trafficAggregation", "retentionDays"}, group: "collection", valueType: "integer"},
	{key: "runtime.traffic_aggregation.queue_capacity", path: []string{"trafficAggregation", "queueCapacity"}, group: "advanced", valueType: "integer"},
	{key: "runtime.traffic_aggregation.max_queue_bytes", path: []string{"trafficAggregation", "maxQueueBytes"}, group: "advanced", valueType: "integer"},
	{key: "runtime.traffic_aggregation.batch_size", path: []string{"trafficAggregation", "batchSize"}, group: "advanced", valueType: "integer"},
	{key: "runtime.traffic_aggregation.enable_ua_parsing", path: []string{"trafficAggregation", "enableUAParsing"}, group: "advanced", valueType: "boolean"},
	{key: "runtime.traffic_aggregation.ua_cache_size", path: []string{"trafficAggregation", "uaCacheSize"}, group: "advanced", valueType: "integer"},
	{key: "runtime.traffic_aggregation.update_current_period", path: []string{"trafficAggregation", "updateCurrentPeriod"}, group: "advanced", valueType: "boolean"},
	{key: "runtime.traffic_aggregation.excluded_path_prefixes", path: []string{"trafficAggregation", "excludedPathPrefixes"}, group: "advanced", valueType: "string_array"},

	{key: "runtime.request_history.enabled", path: []string{"requestHistory", "enabled"}, group: "collection", valueType: "boolean"},
	{key: "runtime.request_history.record_mode", path: []string{"requestHistory", "recordMode"}, group: "collection", valueType: "string"},
	{key: "runtime.request_history.retention_hours", path: []string{"requestHistory", "retentionHours"}, group: "collection", valueType: "integer"},
	{key: "runtime.request_history.success_sampling_rate", path: []string{"requestHistory", "successSamplingRate"}, group: "advanced", valueType: "number"},
	{key: "runtime.request_history.body_capture_max_bytes", path: []string{"requestHistory", "bodyCaptureMaxBytes"}, group: "advanced", valueType: "integer"},
	{key: "runtime.request_history.max_header_bytes", path: []string{"requestHistory", "maxHeaderBytes"}, group: "advanced", valueType: "integer"},
	{key: "runtime.request_history.queue_capacity", path: []string{"requestHistory", "queueCapacity"}, group: "advanced", valueType: "integer"},
	{key: "runtime.request_history.max_queue_bytes", path: []string{"requestHistory", "maxQueueBytes"}, group: "advanced", valueType: "integer"},
	{key: "runtime.request_history.full_queue_behavior", path: []string{"requestHistory", "fullQueueBehavior"}, group: "advanced", valueType: "string"},
	{key: "runtime.request_history.flush_interval", path: []string{"requestHistory", "flushInterval"}, group: "advanced", valueType: "duration"},
	{key: "runtime.request_history.batch_size", path: []string{"requestHistory", "batchSize"}, group: "advanced", valueType: "integer"},
	{key: "runtime.request_history.max_flush_retry_count", path: []string{"requestHistory", "maxFlushRetryCount"}, group: "advanced", valueType: "integer"},
	{key: "runtime.request_history.retention_delete_batch_size", path: []string{"requestHistory", "retentionDeleteBatchSize"}, group: "advanced", valueType: "integer"},
	{key: "runtime.request_history.enable_ua_parsing", path: []string{"requestHistory", "enableUAParsing"}, group: "advanced", valueType: "boolean"},
	{key: "runtime.request_history.ua_cache_size", path: []string{"requestHistory", "uaCacheSize"}, group: "advanced", valueType: "integer"},
	{key: "runtime.request_history.excluded_path_prefixes", path: []string{"requestHistory", "excludedPathPrefixes"}, group: "advanced", valueType: "string_array"},
	{key: "runtime.request_history.body_capture_content_types", path: []string{"requestHistory", "bodyCaptureContentTypes"}, group: "advanced", valueType: "string_array"},

	// ACME
	{key: "runtime.acme.email", path: []string{"acme", "email"}, group: "acme", valueType: "string"},
	{key: "runtime.acme.key_value_endpoint_url", path: []string{"acme", "keyValueEndpointURL"}, group: "acme", valueType: "string"},
	{key: "runtime.acme.renew_before", path: []string{"acme", "renewBefore"}, group: "acme", valueType: "duration"},
	{key: "runtime.acme.directory_url", path: []string{"acme", "directoryURL"}, group: "advanced", valueType: "string"},
	{key: "runtime.acme.key_type", path: []string{"acme", "keyType"}, group: "advanced", valueType: "string"},
	{key: "runtime.acme.challenge_type", path: []string{"acme", "challengeType"}, group: "advanced", valueType: "string"},
	{key: "runtime.acme.order_mode", path: []string{"acme", "orderMode"}, group: "advanced", valueType: "string"},
	{key: "runtime.acme.scan_interval_minimum", path: []string{"acme", "scanIntervalMinimum"}, group: "advanced", valueType: "duration"},
	{key: "runtime.acme.scan_interval_maximum", path: []string{"acme", "scanIntervalMaximum"}, group: "advanced", valueType: "duration"},
	{key: "runtime.acme.lock_retry_base", path: []string{"acme", "lockRetryBase"}, group: "advanced", valueType: "duration"},
	{key: "runtime.acme.lock_retry_jitter_maximum", path: []string{"acme", "lockRetryJitterMaximum"}, group: "advanced", valueType: "duration"},
	{key: "runtime.acme.temporary_retry_maximum", path: []string{"acme", "temporaryRetryMaximum"}, group: "advanced", valueType: "duration"},
	{key: "runtime.acme.key_value_set_path", path: []string{"acme", "keyValueSetPath"}, group: "advanced", valueType: "string"},
	{key: "runtime.acme.key_value_get_path", path: []string{"acme", "keyValueGetPath"}, group: "advanced", valueType: "string"},
	{key: "runtime.acme.key_value_request_timeout", path: []string{"acme", "keyValueRequestTimeout"}, group: "advanced", valueType: "duration"},
	{key: "runtime.acme.follow_redirects", path: []string{"acme", "followRedirects"}, group: "advanced", valueType: "boolean"},

	// Observability / Logging
	{key: "runtime.observability.log_level", path: []string{"observability", "logLevel"}, group: "logging", valueType: "string"},
	{key: "runtime.observability.log_format", path: []string{"observability", "logFormat"}, group: "logging", valueType: "string"},
	{key: "runtime.observability.metrics_path", path: []string{"observability", "metricsPath"}, group: "advanced", valueType: "string"},
	{key: "runtime.observability.live_path", path: []string{"observability", "livePath"}, group: "advanced", valueType: "string"},
	{key: "runtime.observability.ready_path", path: []string{"observability", "readyPath"}, group: "advanced", valueType: "string"},
	{key: "runtime.observability.otlp", path: []string{"observability", "otlp"}, group: "advanced", valueType: "object"},

	// Security
	{key: "runtime.security.jwt_issuer", path: []string{"security", "jwtIssuer"}, group: "advanced", valueType: "string"},
	{key: "runtime.security.jwt_audience", path: []string{"security", "jwtAudience"}, group: "advanced", valueType: "string"},
	{key: "runtime.security.session_seconds", path: []string{"security", "sessionSeconds"}, group: "advanced", valueType: "integer"},
	{key: "runtime.security.clock_skew_seconds", path: []string{"security", "clockSkewSeconds"}, group: "advanced", valueType: "integer"},
	{key: "runtime.security.idle_timeout_seconds", path: []string{"security", "idleTimeoutSeconds"}, group: "advanced", valueType: "integer"},
	{key: "runtime.security.absolute_seconds", path: []string{"security", "absoluteSeconds"}, group: "advanced", valueType: "integer"},
	{key: "runtime.security.remember_idle_seconds", path: []string{"security", "rememberIdleSeconds"}, group: "advanced", valueType: "integer"},
	{key: "runtime.security.remember_absolute_seconds", path: []string{"security", "rememberAbsoluteSeconds"}, group: "advanced", valueType: "integer"},

	// IP Lookup
	{key: "runtime.ip_lookup.timeout", path: []string{"ipLookup", "timeout"}, group: "advanced", valueType: "duration"},
	{key: "runtime.ip_lookup.profile_url", path: []string{"ipLookup", "profileURL"}, group: "advanced", valueType: "string"},

	// Config Sync
	{key: "runtime.config_sync.channel", path: []string{"configSync", "channel"}, group: "advanced", valueType: "string"},
	{key: "runtime.config_sync.revision_poll_interval", path: []string{"configSync", "revisionPollInterval"}, group: "advanced", valueType: "duration"},
	{key: "runtime.config_sync.notify_debounce", path: []string{"configSync", "notifyDebounce"}, group: "advanced", valueType: "duration"},
	{key: "runtime.config_sync.reconnect_initial_backoff", path: []string{"configSync", "reconnectInitialBackoff"}, group: "advanced", valueType: "duration"},
	{key: "runtime.config_sync.reconnect_maximum_backoff", path: []string{"configSync", "reconnectMaximumBackoff"}, group: "advanced", valueType: "duration"},
	{key: "runtime.config_sync.event_retention", path: []string{"configSync", "eventRetention"}, group: "advanced", valueType: "duration"},
	{key: "runtime.config_sync.inactive_node_after", path: []string{"configSync", "inactiveNodeAfter"}, group: "advanced", valueType: "duration"},
	{key: "runtime.config_sync.incremental_batch_size", path: []string{"configSync", "incrementalBatchSize"}, group: "advanced", valueType: "integer"},

	// Resource Reports
	{key: "runtime.resource_reports.enabled", path: []string{"resourceReports", "enabled"}, group: "advanced", valueType: "boolean"},
	{key: "runtime.resource_reports.minutely_delay", path: []string{"resourceReports", "minutelyDelay"}, group: "advanced", valueType: "duration"},
	{key: "runtime.resource_reports.hourly_delay", path: []string{"resourceReports", "hourlyDelay"}, group: "advanced", valueType: "duration"},
	{key: "runtime.resource_reports.daily_delay", path: []string{"resourceReports", "dailyDelay"}, group: "advanced", valueType: "duration"},
	{key: "runtime.resource_reports.minutely_reconciliation_lookback", path: []string{"resourceReports", "minutelyReconciliationLookback"}, group: "advanced", valueType: "duration"},
	{key: "runtime.resource_reports.reconciliation_lookback", path: []string{"resourceReports", "reconciliationLookback"}, group: "advanced", valueType: "duration"},
	{key: "runtime.resource_reports.materialization_statement_timeout", path: []string{"resourceReports", "materializationStatementTimeout"}, group: "advanced", valueType: "duration"},
	{key: "runtime.resource_reports.contribution_retention", path: []string{"resourceReports", "contributionRetention"}, group: "advanced", valueType: "duration"},
	{key: "runtime.resource_reports.monitor_info_retention", path: []string{"resourceReports", "monitorInfoRetention"}, group: "advanced", valueType: "duration"},
	{key: "runtime.resource_reports.report_retention_days", path: []string{"resourceReports", "reportRetentionDays"}, group: "advanced", valueType: "integer"},
	{key: "runtime.resource_reports.minutely_retention_days", path: []string{"resourceReports", "minutelyRetentionDays"}, group: "advanced", valueType: "integer"},
	{key: "runtime.resource_reports.hourly_retention_days", path: []string{"resourceReports", "hourlyRetentionDays"}, group: "advanced", valueType: "integer"},
	{key: "runtime.resource_reports.daily_retention_days", path: []string{"resourceReports", "dailyRetentionDays"}, group: "advanced", valueType: "integer"},
	{key: "runtime.resource_reports.leader_lock_namespace", path: []string{"resourceReports", "leaderLockNamespace"}, group: "advanced", valueType: "string"},

	// Upgrade
	{key: "runtime.upgrade.manifest_url", path: []string{"upgrade", "manifestURL"}, group: "advanced", valueType: "string"},
	{key: "runtime.upgrade.mirror", path: []string{"upgrade", "mirror"}, group: "advanced", valueType: "string"},
	{key: "runtime.upgrade.component", path: []string{"upgrade", "component"}, group: "advanced", valueType: "string"},
	{key: "runtime.upgrade.package_name", path: []string{"upgrade", "packageName"}, group: "advanced", valueType: "string"},
	{key: "runtime.upgrade.state_directory", path: []string{"upgrade", "stateDirectory"}, group: "advanced", valueType: "string"},
	{key: "runtime.upgrade.lock_file", path: []string{"upgrade", "lockFile"}, group: "advanced", valueType: "string"},
	{key: "runtime.upgrade.download_timeout", path: []string{"upgrade", "downloadTimeout"}, group: "advanced", valueType: "duration"},
	{key: "runtime.upgrade.readiness_timeout", path: []string{"upgrade", "readinessTimeout"}, group: "advanced", valueType: "duration"},
	{key: "runtime.upgrade.supported_os", path: []string{"upgrade", "supportedOS"}, group: "advanced", valueType: "string"},
	{key: "runtime.upgrade.supported_architectures", path: []string{"upgrade", "supportedArchitectures"}, group: "advanced", valueType: "string_array"},
}

var runtimeSpecByKey map[string]runtimeSpecDef

func init() {
	runtimeSpecByKey = make(map[string]runtimeSpecDef, len(runtimeSpecDefs))
	for _, spec := range runtimeSpecDefs {
		runtimeSpecByKey[spec.Key()] = spec
	}
}

func (d runtimeSpecDef) Key() string { return d.key }

// DefaultSharedRuntime returns a fresh copy of the default shared runtime
// configuration document.
func DefaultSharedRuntime() map[string]any {
	values := map[string]any{
		"configVersion": float64(1),
		"database":      map[string]any{"dsn": "postgres://localhost/yaginx"},
	}
	_ = applyRuntimeDefaults(values)
	shared, err := ExtractSharedRuntime(values)
	if err != nil {
		return map[string]any{}
	}
	return shared
}

// RuntimeSettingSpecs returns the full declarative catalog of shared runtime
// keys together with their current code defaults.
func RuntimeSettingSpecs() []RuntimeSettingSpec {
	defaults := DefaultSharedRuntime()
	out := make([]RuntimeSettingSpec, 0, len(runtimeSpecDefs))
	for _, def := range runtimeSpecDefs {
		val, _ := getAtPath(defaults, def.path)
		pathCopy := append([]string(nil), def.path...)
		out = append(out, RuntimeSettingSpec{
			Key:       def.key,
			Path:      pathCopy,
			Group:     def.group,
			ValueType: def.valueType,
			ApplyMode: "restart",
			Default:   cloneAny(val),
		})
	}
	return out
}

// IsValidRuntimeSettingKey reports whether key is a registered runtime.* key.
func IsValidRuntimeSettingKey(key string) bool {
	_, ok := runtimeSpecByKey[key]
	return ok
}

// BuildSharedRuntimeFromKV overlays independent runtime.* override values onto
// the default shared runtime document.
func BuildSharedRuntimeFromKV(overrides map[string]any) (map[string]any, error) {
	effective := DefaultSharedRuntime()
	for key, raw := range overrides {
		spec, ok := runtimeSpecByKey[key]
		if !ok {
			return nil, fmt.Errorf("unknown runtime setting key %q", key)
		}
		normalized, err := normalizeJSONValue(raw)
		if err != nil {
			return nil, fmt.Errorf("normalize runtime setting %s: %w", key, err)
		}
		if normalized == nil {
			continue
		}
		setAtPath(effective, spec.path, normalized)
	}
	return effective, nil
}

// DiffSharedRuntimeToKV extracts only the registered runtime.* keys whose
// values differ from the code defaults.
func DiffSharedRuntimeToKV(document map[string]any) (map[string]any, error) {
	if document == nil {
		return map[string]any{}, nil
	}
	normalizedDoc, err := NormalizeSharedRuntime(cloneMap(document))
	if err != nil {
		return nil, err
	}
	defaults := DefaultSharedRuntime()
	diff := make(map[string]any)
	for _, spec := range runtimeSpecDefs {
		val, exists := getAtPath(normalizedDoc, spec.path)
		if !exists || val == nil {
			continue
		}
		valNorm, err := normalizeJSONValue(val)
		if err != nil {
			return nil, fmt.Errorf("normalize runtime setting %s: %w", spec.key, err)
		}
		defVal, defExists := getAtPath(defaults, spec.path)
		if defExists {
			defNorm, _ := normalizeJSONValue(defVal)
			if reflect.DeepEqual(valNorm, defNorm) {
				continue
			}
		}
		diff[spec.key] = valNorm
	}
	return diff, nil
}

// RuntimeKVPatchPlan describes the validated database writes for a partial
// runtime setting update.
type RuntimeKVPatchPlan struct {
	NextOverrides map[string]any
	Upserts       map[string]any
	Deletes       []string
	Effective     map[string]any
}

// PlanRuntimeKVPatch validates a partial update (setValues + resetKeys)
// against currentOverrides, merges with code defaults, validates the full
// resulting runtime configuration, and computes the minimal DB upserts/deletes.
func PlanRuntimeKVPatch(currentOverrides map[string]any, setValues map[string]any, resetKeys []string) (RuntimeKVPatchPlan, error) {
	defaults := DefaultSharedRuntime()
	next := make(map[string]any, len(currentOverrides))
	for key, val := range currentOverrides {
		if _, ok := runtimeSpecByKey[key]; !ok {
			continue
		}
		norm, err := normalizeJSONValue(val)
		if err != nil {
			return RuntimeKVPatchPlan{}, fmt.Errorf("normalize existing runtime setting %s: %w", key, err)
		}
		next[key] = norm
	}

	deleteSet := make(map[string]struct{})
	upserts := make(map[string]any)

	for _, key := range resetKeys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, ok := runtimeSpecByKey[key]; !ok {
			return RuntimeKVPatchPlan{}, fmt.Errorf("unknown runtime setting key %q", key)
		}
		delete(next, key)
		deleteSet[key] = struct{}{}
	}

	for key, raw := range setValues {
		spec, ok := runtimeSpecByKey[key]
		if !ok {
			return RuntimeKVPatchPlan{}, fmt.Errorf("unknown runtime setting key %q", key)
		}
		if raw == nil {
			delete(next, key)
			deleteSet[key] = struct{}{}
			delete(upserts, key)
			continue
		}
		norm, err := normalizeJSONValue(raw)
		if err != nil {
			return RuntimeKVPatchPlan{}, fmt.Errorf("normalize runtime setting %s: %w", key, err)
		}
		// For composite object specs, deep-merge incoming partial fields onto
		// defaults so omitted subfields never wipe defaults.
		if spec.valueType == "object" {
			incomingMap, ok := norm.(map[string]any)
			if !ok {
				return RuntimeKVPatchPlan{}, fmt.Errorf("runtime setting %s must be an object", key)
			}
			merged := map[string]any{}
			if defVal, exists := getAtPath(defaults, spec.path); exists {
				if defMap, ok := defVal.(map[string]any); ok {
					deepAssign(merged, defMap)
				}
			}
			deepAssign(merged, incomingMap)
			norm = merged
		}
		defVal, defExists := getAtPath(defaults, spec.path)
		if defExists {
			defNorm, _ := normalizeJSONValue(defVal)
			if reflect.DeepEqual(norm, defNorm) {
				delete(next, key)
				deleteSet[key] = struct{}{}
				delete(upserts, key)
				continue
			}
		}
		next[key] = norm
		upserts[key] = norm
		delete(deleteSet, key)
	}

	effective, err := BuildSharedRuntimeFromKV(next)
	if err != nil {
		return RuntimeKVPatchPlan{}, err
	}
	if err := ValidateSharedRuntime(effective); err != nil {
		return RuntimeKVPatchPlan{}, err
	}

	deletes := make([]string, 0, len(deleteSet))
	for key := range deleteSet {
		deletes = append(deletes, key)
	}
	sort.Strings(deletes)

	return RuntimeKVPatchPlan{
		NextOverrides: next,
		Upserts:       upserts,
		Deletes:       deletes,
		Effective:     effective,
	}, nil
}

func getAtPath(root map[string]any, path []string) (any, bool) {
	if root == nil || len(path) == 0 {
		return nil, false
	}
	var cur any = root
	for _, part := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := m[part]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func setAtPath(root map[string]any, path []string, value any) {
	if root == nil || len(path) == 0 {
		return
	}
	cur := root
	for i := 0; i < len(path)-1; i++ {
		part := path[i]
		next, ok := cur[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[part] = next
		}
		cur = next
	}
	assignKey(cur, path[len(path)-1], value)
}

func normalizeJSONValue(value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out, _ := cloneAny(in).(map[string]any)
	return out
}
