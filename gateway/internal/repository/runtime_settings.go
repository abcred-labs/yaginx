package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"yaginx-gateway/internal/config"
	"yaginx-gateway/internal/management"
)

type loadedRuntimeRows struct {
	hasLegacy     bool
	legacyDoc     map[string]any
	legacyUpdated time.Time
	kvValues      map[string]any
	kvUpdated     map[string]time.Time
}

func (p *Postgres) loadRuntimeRows(ctx context.Context, queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) (loadedRuntimeRows, error) {
	rows, err := queryer.Query(ctx, `SELECT setting_key, value::text, updated_at
		FROM gateway_system_setting
		WHERE setting_key = $1 OR setting_key LIKE $2
		ORDER BY setting_key`, config.RuntimeSettingKey, config.RuntimeSettingPrefix+"%")
	if err != nil {
		return loadedRuntimeRows{}, err
	}
	defer rows.Close()

	out := loadedRuntimeRows{
		kvValues:  make(map[string]any),
		kvUpdated: make(map[string]time.Time),
	}
	for rows.Next() {
		var key string
		var payload []byte
		var updatedAt time.Time
		if err := rows.Scan(&key, &payload, &updatedAt); err != nil {
			return loadedRuntimeRows{}, err
		}
		if key == config.RuntimeSettingKey {
			var doc map[string]any
			if err := json.Unmarshal(payload, &doc); err != nil {
				return loadedRuntimeRows{}, fmt.Errorf("decode legacy runtime setting: %w", err)
			}
			out.hasLegacy = true
			out.legacyDoc = doc
			out.legacyUpdated = updatedAt
			continue
		}
		if !config.IsValidRuntimeSettingKey(key) {
			slog.Warn("ignoring unknown runtime setting key", "key", key)
			continue
		}
		var val any
		if err := json.Unmarshal(payload, &val); err != nil {
			return loadedRuntimeRows{}, fmt.Errorf("decode runtime setting %s: %w", key, err)
		}
		out.kvValues[key] = val
		out.kvUpdated[key] = updatedAt
	}
	if err := rows.Err(); err != nil {
		return loadedRuntimeRows{}, err
	}
	return out, nil
}

func resolveRuntimeOverrides(loaded loadedRuntimeRows) (map[string]any, map[string]time.Time, []string, *time.Time, error) {
	var warnings []string
	overrides := make(map[string]any)
	updatedMap := make(map[string]time.Time)
	var maxUpdated *time.Time

	trackTime := func(ts time.Time) {
		if ts.IsZero() {
			return
		}
		if maxUpdated == nil || ts.After(*maxUpdated) {
			copied := ts
			maxUpdated = &copied
		}
	}

	if loaded.hasLegacy && loaded.legacyDoc != nil {
		normalized, err := config.NormalizeSharedRuntime(loaded.legacyDoc, &warnings)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("normalize legacy runtime setting: %w", err)
		}
		diff, err := config.DiffSharedRuntimeToKV(normalized)
		if err != nil {
			return nil, nil, nil, nil, fmt.Errorf("diff legacy runtime setting: %w", err)
		}
		for k, v := range diff {
			overrides[k] = v
			updatedMap[k] = loaded.legacyUpdated
		}
		trackTime(loaded.legacyUpdated)
	}

	for k, v := range loaded.kvValues {
		overrides[k] = v
		if ts, ok := loaded.kvUpdated[k]; ok {
			updatedMap[k] = ts
			trackTime(ts)
		}
	}
	return overrides, updatedMap, warnings, maxUpdated, nil
}

func managementRuntimeSpecs() []management.RuntimeSettingSpec {
	raw := config.RuntimeSettingSpecs()
	out := make([]management.RuntimeSettingSpec, 0, len(raw))
	for _, spec := range raw {
		out = append(out, management.RuntimeSettingSpec{
			Key:       spec.Key,
			Path:      spec.Path,
			Group:     spec.Group,
			ValueType: spec.ValueType,
			ApplyMode: spec.ApplyMode,
			Default:   spec.Default,
		})
	}
	return out
}

func (p *Postgres) GetRuntimeSetting(ctx context.Context) (*management.RuntimeSetting, error) {
	loaded, err := p.loadRuntimeRows(ctx, p.pool)
	if err != nil {
		return nil, err
	}
	overrides, updatedMap, warnings, maxUpdated, err := resolveRuntimeOverrides(loaded)
	if err != nil {
		return nil, err
	}
	effective, err := config.BuildSharedRuntimeFromKV(overrides)
	if err != nil {
		return nil, fmt.Errorf("build runtime setting: %w", err)
	}
	revision, err := p.currentConfigRevision(ctx)
	if err != nil {
		return nil, err
	}
	overrideDTO := make(map[string]management.RuntimeSettingOverride, len(overrides))
	for k, v := range overrides {
		var tsPtr *int64
		if ts, ok := updatedMap[k]; ok && !ts.IsZero() {
			unix := ts.Unix()
			tsPtr = &unix
		}
		overrideDTO[k] = management.RuntimeSettingOverride{
			Value:     v,
			UpdatedAt: tsPtr,
		}
	}
	var updatedPtr *int64
	if maxUpdated != nil {
		unix := maxUpdated.Unix()
		updatedPtr = &unix
	}
	return &management.RuntimeSetting{
		Config:    effective,
		Defaults:  config.DefaultSharedRuntime(),
		Overrides: overrideDTO,
		Specs:     managementRuntimeSpecs(),
		Warnings:  warnings,
		Revision:  management.ID(revision),
		UpdatedAt: updatedPtr,
		ApplyMode: "restart",
	}, nil
}

func (p *Postgres) currentConfigRevision(ctx context.Context) (int64, error) {
	var revision int64
	if err := p.pool.QueryRow(ctx, "SELECT revision FROM gateway_config_revision WHERE singleton_id=1").Scan(&revision); err != nil {
		return 0, err
	}
	return revision, nil
}

func (p *Postgres) SetRuntimeSetting(ctx context.Context, input management.RuntimeSettingUpsertRequest) (*management.RuntimeSetting, error) {
	if input.Config == nil {
		return nil, fmt.Errorf("%w: runtime config is required", management.ErrInvalid)
	}
	// Normalize first so legacy keys are migrated before schema validation, and
	// work on a copy so neither step mutates the caller's request payload.
	raw, err := json.Marshal(input.Config)
	if err != nil {
		return nil, fmt.Errorf("%w: encode runtime setting: %w", management.ErrInvalid, err)
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, fmt.Errorf("%w: copy runtime setting: %w", management.ErrInvalid, err)
	}
	var warnings []string
	normalized, err := config.NormalizeSharedRuntime(document, &warnings)
	if err != nil {
		return nil, fmt.Errorf("%w: normalize runtime setting: %w", management.ErrInvalid, err)
	}
	for _, warning := range warnings {
		slog.Warn("runtime setting compatibility", "warning", warning)
	}
	if err := config.ValidateSharedRuntime(normalized); err != nil {
		return nil, fmt.Errorf("%w: validate runtime setting: %w", management.ErrInvalid, err)
	}
	desiredDiff, err := config.DiffSharedRuntimeToKV(normalized)
	if err != nil {
		return nil, fmt.Errorf("%w: diff runtime setting: %w", management.ErrInvalid, err)
	}

	// Build a full replacement patch against all registered keys so legacy
	// POST callers behave deterministically while persisting independent rows.
	specs := config.RuntimeSettingSpecs()
	resetKeys := make([]string, 0, len(specs))
	for _, spec := range specs {
		if _, exists := desiredDiff[spec.Key]; !exists {
			resetKeys = append(resetKeys, spec.Key)
		}
	}
	return p.PatchRuntimeSettings(ctx, management.RuntimeSettingPatchRequest{
		Values:           desiredDiff,
		ResetKeys:        resetKeys,
		ExpectedRevision: input.ExpectedRevision,
		Restart:          input.Restart,
	})
}

func (p *Postgres) PatchRuntimeSettings(ctx context.Context, input management.RuntimeSettingPatchRequest) (*management.RuntimeSetting, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var current int64
	if err := tx.QueryRow(ctx, "SELECT revision FROM gateway_config_revision WHERE singleton_id=1 FOR UPDATE").Scan(&current); err != nil {
		return nil, err
	}
	if input.ExpectedRevision != nil && int64(*input.ExpectedRevision) != current {
		return nil, fmt.Errorf("%w: runtime config revision conflict: current=%d", management.ErrConflict, current)
	}

	loaded, err := p.loadRuntimeRows(ctx, tx)
	if err != nil {
		return nil, err
	}
	currentOverrides, _, _, _, err := resolveRuntimeOverrides(loaded)
	if err != nil {
		return nil, err
	}

	plan, err := config.PlanRuntimeKVPatch(currentOverrides, input.Values, input.ResetKeys)
	if err != nil {
		return nil, fmt.Errorf("%w: validate runtime setting patch: %w", management.ErrInvalid, err)
	}

	// If migrating away from the legacy monolithic row, materialize all
	// remaining overrides as independent rows before deleting the legacy row.
	upserts := plan.Upserts
	if loaded.hasLegacy {
		upserts = plan.NextOverrides
	}

	upsertKeys := make([]string, 0, len(upserts))
	for key := range upserts {
		upsertKeys = append(upsertKeys, key)
	}
	sort.Strings(upsertKeys)
	for _, key := range upsertKeys {
		plain, err := json.Marshal(upserts[key])
		if err != nil {
			return nil, fmt.Errorf("encode runtime setting %s: %w", key, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO gateway_system_setting(setting_key,value,content_type,updated_at)
			VALUES($1,$2::jsonb,'application/json',clock_timestamp())
			ON CONFLICT(setting_key) DO UPDATE SET value=excluded.value, content_type=excluded.content_type, updated_at=excluded.updated_at`,
			key, string(plain)); err != nil {
			return nil, err
		}
	}

	if len(plan.Deletes) > 0 {
		if _, err := tx.Exec(ctx, `DELETE FROM gateway_system_setting WHERE setting_key = ANY($1)`, plan.Deletes); err != nil {
			return nil, err
		}
	}
	if loaded.hasLegacy {
		if _, err := tx.Exec(ctx, `DELETE FROM gateway_system_setting WHERE setting_key = $1`, config.RuntimeSettingKey); err != nil {
			return nil, err
		}
	}

	if input.Restart {
		if err := queueActiveNodesRestart(ctx, tx); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return p.GetRuntimeSetting(ctx)
}

func (p *Postgres) RestartRuntimeNodes(ctx context.Context) (management.RuntimeSettingStatus, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return management.RuntimeSettingStatus{}, err
	}
	defer tx.Rollback(ctx)
	if err := queueActiveNodesRestart(ctx, tx); err != nil {
		return management.RuntimeSettingStatus{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return management.RuntimeSettingStatus{}, err
	}
	return p.RuntimeSettingStatus(ctx)
}

func queueActiveNodesRestart(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `UPDATE gateway_node
		SET restart_generation=restart_generation+1,
		    restart_requested_at=clock_timestamp(),
		    restart_error='',
		    state_reason=CASE WHEN status='active' THEN 'restart:runtime-config' ELSE state_reason END
		WHERE status='active'`)
	return err
}

func (p *Postgres) RuntimeSettingStatus(ctx context.Context) (management.RuntimeSettingStatus, error) {
	setting, err := p.GetRuntimeSetting(ctx)
	if err != nil {
		return management.RuntimeSettingStatus{}, err
	}
	revision := int64(0)
	var latestRuntimeUpdatedAt *time.Time
	if setting != nil {
		revision = int64(setting.Revision)
		if setting.UpdatedAt != nil {
			ts := time.Unix(*setting.UpdatedAt, 0).UTC()
			latestRuntimeUpdatedAt = &ts
		}
	}
	nodes, err := p.SearchGatewayNodes(ctx, management.GatewayNodeSearchRequest{PageRequest: management.PageRequest{PageIndex: 1, PageSize: management.MaxPageSize}})
	if err != nil {
		return management.RuntimeSettingStatus{}, err
	}
	pending := false
	for _, node := range nodes.Records {
		if node.Status == "active" && (node.AppliedRevision < management.ID(revision) || node.RestartGeneration > node.ObservedRestartGeneration) {
			pending = true
		}
		if strings.HasPrefix(node.StateReason, "restart:") {
			pending = true
		}
	}
	if !pending && latestRuntimeUpdatedAt != nil {
		var hasStaleBoot bool
		if err := p.pool.QueryRow(ctx, `SELECT EXISTS(
			SELECT 1 FROM gateway_node
			WHERE status = 'active'
			  AND COALESCE(restart_completed_at, approved_at, created_at) < $1
		)`, *latestRuntimeUpdatedAt).Scan(&hasStaleBoot); err != nil {
			return management.RuntimeSettingStatus{}, err
		}
		if hasStaleBoot {
			pending = true
		}
	}
	return management.RuntimeSettingStatus{
		Revision:       management.ID(revision),
		PendingRestart: pending,
		Nodes:          nodes.Records,
		ApplyMode:      "restart",
	}, nil
}

// ClaimNodeRestart reserves one active node for a rolling restart. The
// advisory lock plus the draining marker prevent multiple nodes from leaving
// the data plane at the same time.
func (p *Postgres) ClaimNodeRestart(ctx context.Context, nodeID string) (bool, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('yaginx:rolling-restart', 0))"); err != nil {
		return false, err
	}
	var active bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(
		SELECT 1 FROM gateway_node
		WHERE (status = 'draining' OR (status = 'active' AND state_reason = 'restart:starting'))
		  AND state_reason LIKE 'restart:%'
		  AND COALESCE(extract(epoch FROM (clock_timestamp() - last_heartbeat_at)) * 1000000000 < $1, false)
	)`, p.heartbeatStaleAfter.Nanoseconds()).Scan(&active); err != nil {
		return false, err
	}
	if active {
		return false, tx.Commit(ctx)
	}
	var claimed bool
	if err := tx.QueryRow(ctx, `UPDATE gateway_node
		SET status='draining',
		    state_reason=CASE WHEN state_reason LIKE 'restart:%' THEN state_reason ELSE 'restart:runtime-config' END,
		    drain_started_at=clock_timestamp(), state_changed_at=clock_timestamp()
		WHERE node_id=$1::uuid AND status='active'
		  AND restart_generation > observed_restart_generation
		RETURNING true`, nodeID).Scan(&claimed); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, tx.Commit(ctx)
		}
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return claimed, nil
}

func (p *Postgres) MarkNodeReady(ctx context.Context, nodeID string) error {
	_, err := p.pool.Exec(ctx, `UPDATE gateway_node
		SET state_reason='', restart_completed_at=clock_timestamp(), state_changed_at=clock_timestamp()
		WHERE node_id=$1::uuid AND status='active' AND state_reason='restart:starting'`, nodeID)
	return err
}

func (p *Postgres) RestartGatewayNode(ctx context.Context, nodeID string) (management.GatewayNodeRestartResult, error) {
	var generation int64
	err := p.pool.QueryRow(ctx, `UPDATE gateway_node
		SET restart_generation=restart_generation+1,
		    restart_requested_at=clock_timestamp(),
		    restart_error='',
		    state_reason='restart:manual'
		WHERE node_id=$1::uuid AND status='active'
		RETURNING restart_generation`, nodeID).Scan(&generation)
	if errors.Is(err, pgx.ErrNoRows) {
		return management.GatewayNodeRestartResult{}, management.ErrNotFound
	}
	if err != nil {
		return management.GatewayNodeRestartResult{}, err
	}
	return management.GatewayNodeRestartResult{NodeID: nodeID, RestartGeneration: management.ID(generation)}, nil
}
