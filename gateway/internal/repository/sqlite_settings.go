package repository

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"yaginx-gateway/internal/config"
	"yaginx-gateway/internal/management"
)

func (s *SQLite) LoadOrCreateRuntimeMaterial(ctx context.Context) (RuntimeMaterial, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok, err := s.loadRuntimeMaterial(ctx); err != nil {
		return RuntimeMaterial{}, err
	} else if ok {
		return existing, nil
	}
	key, err := newJWTKey()
	if err != nil {
		return RuntimeMaterial{}, err
	}
	now := formatSQLiteTime(time.Now().UTC())
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO gateway_runtime_material (singleton_id, jwt_current, jwt_previous, created_at, updated_at)
VALUES (1, ?, NULL, ?, ?)
ON CONFLICT (singleton_id) DO NOTHING`, key, now, now); err != nil {
		return RuntimeMaterial{}, err
	}
	mat, ok, err := s.loadRuntimeMaterial(ctx)
	if err != nil {
		return RuntimeMaterial{}, err
	}
	if !ok {
		return RuntimeMaterial{}, fmt.Errorf("runtime material not found after creation")
	}
	return mat, nil
}

func (s *SQLite) LoadRuntimeMaterial(ctx context.Context) (RuntimeMaterial, error) {
	mat, ok, err := s.loadRuntimeMaterial(ctx)
	if err != nil {
		return RuntimeMaterial{}, err
	}
	if !ok {
		return RuntimeMaterial{}, management.ErrNotFound
	}
	return mat, nil
}

func (s *SQLite) loadRuntimeMaterial(ctx context.Context) (RuntimeMaterial, bool, error) {
	var current string
	var previous sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT jwt_current, jwt_previous FROM gateway_runtime_material WHERE singleton_id = 1`).Scan(&current, &previous)
	if errors.Is(err, sql.ErrNoRows) {
		return RuntimeMaterial{}, false, nil
	}
	if err != nil {
		return RuntimeMaterial{}, false, err
	}
	return RuntimeMaterial{JWTCurrent: []byte(current), JWTPrevious: []byte(previous.String)}, true, nil
}

func (s *SQLite) GetSMTP(ctx context.Context) (*management.SMTPSettings, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM gateway_system_setting WHERE setting_key = 'smtp'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out management.SMTPSettings
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *SQLite) SetSMTP(ctx context.Context, value management.SMTPSettings) error {
	payload, err := json.Marshal(smtpSettingsPayload(value))
	if err != nil {
		return err
	}
	now := formatSQLiteTime(time.Now().UTC())
	_, err = s.db.ExecContext(ctx, `
INSERT INTO gateway_system_setting (setting_key, updated_at, content_type, value)
VALUES ('smtp', ?, 'application/json', ?)
ON CONFLICT (setting_key) DO UPDATE SET updated_at = excluded.updated_at, value = excluded.value`, now, string(payload))
	return err
}

func (s *SQLite) TestSMTP(ctx context.Context, email string) error {
	return s.sendSMTP(ctx, strings.TrimSpace(email), "Yaginx SMTP test", "This is a Yaginx SMTP configuration test.\r\n")
}

func (s *SQLite) sendSMTP(ctx context.Context, recipient, subject, body string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.ContainsAny(recipient+subject, "\r\n") || recipient == "" {
		return fmt.Errorf("invalid email message")
	}
	setting, err := s.GetSMTP(ctx)
	if err != nil {
		return err
	}
	if setting == nil || !setting.Enabled {
		return fmt.Errorf("SMTP is not enabled")
	}
	host := stringPointerValue(setting.Host)
	from := stringPointerValue(setting.FromEmail)
	if host == "" || from == "" || strings.ContainsAny(host+from, "\r\n") {
		return fmt.Errorf("SMTP host and sender are required")
	}
	port := setting.Port
	if port == 0 {
		port = 25
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid SMTP port")
	}
	address := net.JoinHostPort(host, strconv.Itoa(port))
	var conn net.Conn
	if setting.UseSSL {
		conn, err = tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", address, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = net.DialTimeout("tcp", address, 10*time.Second)
	}
	if err != nil {
		return fmt.Errorf("connect SMTP: %w", err)
	}
	defer conn.Close()
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Quit()
	username, password := stringPointerValue(setting.UserName), stringPointerValue(setting.Password)
	if username != "" {
		if err := client.Auth(smtp.PlainAuth("", username, password, host)); err != nil {
			return err
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	if err := client.Rcpt(recipient); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s", from, recipient, subject, body)
	if _, err := writer.Write([]byte(msg)); err != nil {
		_ = writer.Close()
		return err
	}
	return writer.Close()
}

func (s *SQLite) loadRuntimeRows(ctx context.Context) (loadedRuntimeRows, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT setting_key, value, updated_at
FROM gateway_system_setting
WHERE setting_key = ? OR setting_key LIKE ?
ORDER BY setting_key ASC`, config.RuntimeSettingKey, config.RuntimeSettingPrefix+"%")
	if err != nil {
		return loadedRuntimeRows{}, err
	}
	defer rows.Close()
	loaded := loadedRuntimeRows{
		kvValues:  make(map[string]any),
		kvUpdated: make(map[string]time.Time),
	}
	for rows.Next() {
		var key, raw, updatedRaw string
		if err := rows.Scan(&key, &raw, &updatedRaw); err != nil {
			return loadedRuntimeRows{}, err
		}
		updatedAt := parseSQLiteTime(updatedRaw)
		if key == config.RuntimeSettingKey {
			var doc map[string]any
			if err := json.Unmarshal([]byte(raw), &doc); err != nil {
				return loadedRuntimeRows{}, fmt.Errorf("decode runtime setting: %w", err)
			}
			loaded.hasLegacy = true
			loaded.legacyDoc = doc
			loaded.legacyUpdated = updatedAt
			continue
		}
		if !config.IsValidRuntimeSettingKey(key) {
			continue
		}
		var decoded any
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			return loadedRuntimeRows{}, fmt.Errorf("decode runtime setting %s: %w", key, err)
		}
		loaded.kvValues[key] = decoded
		loaded.kvUpdated[key] = updatedAt
	}
	return loaded, rows.Err()
}

func (s *SQLite) GetRuntimeSetting(ctx context.Context) (*management.RuntimeSetting, error) {
	loaded, err := s.loadRuntimeRows(ctx)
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
		Revision:  management.ID(s.revision.Load()),
		UpdatedAt: updatedPtr,
		ApplyMode: "restart",
	}, nil
}

func (s *SQLite) SetRuntimeSetting(ctx context.Context, input management.RuntimeSettingUpsertRequest) (*management.RuntimeSetting, error) {
	if input.Config == nil {
		return nil, fmt.Errorf("config is required")
	}
	if err := config.ValidateSharedRuntime(input.Config); err != nil {
		return nil, err
	}
	diff, err := config.DiffSharedRuntimeToKV(input.Config)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM gateway_system_setting WHERE setting_key = ? OR setting_key LIKE ?`, config.RuntimeSettingKey, config.RuntimeSettingPrefix+"%"); err != nil {
		return nil, err
	}
	now := formatSQLiteTime(time.Now().UTC())
	for k, v := range diff {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO gateway_system_setting (setting_key, updated_at, content_type, value)
VALUES (?, ?, 'application/json', ?)`, k, now, string(raw)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.notifyMutate()
	return s.GetRuntimeSetting(ctx)
}

func (s *SQLite) PatchRuntimeSettings(ctx context.Context, input management.RuntimeSettingPatchRequest) (*management.RuntimeSetting, error) {
	current := s.revision.Load()
	if input.ExpectedRevision != nil && int64(*input.ExpectedRevision) != current {
		return nil, fmt.Errorf("%w: runtime config revision conflict: current=%d", management.ErrConflict, current)
	}
	loaded, err := s.loadRuntimeRows(ctx)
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
	upserts := plan.Upserts
	if loaded.hasLegacy {
		upserts = plan.NextOverrides
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := formatSQLiteTime(time.Now().UTC())
	for k, v := range upserts {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO gateway_system_setting (setting_key, updated_at, content_type, value)
VALUES (?, ?, 'application/json', ?)
ON CONFLICT (setting_key) DO UPDATE SET updated_at = excluded.updated_at, value = excluded.value`, k, now, string(raw)); err != nil {
			return nil, err
		}
	}
	for _, k := range plan.Deletes {
		if _, err := tx.ExecContext(ctx, `DELETE FROM gateway_system_setting WHERE setting_key = ?`, k); err != nil {
			return nil, err
		}
	}
	if loaded.hasLegacy {
		if _, err := tx.ExecContext(ctx, `DELETE FROM gateway_system_setting WHERE setting_key = ?`, config.RuntimeSettingKey); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.notifyMutate()
	if input.Restart {
		s.mu.Lock()
		restart := s.onRestart
		s.mu.Unlock()
		if restart != nil {
			go restart()
		}
	}
	return s.GetRuntimeSetting(ctx)
}

func (s *SQLite) RuntimeSettingStatus(ctx context.Context) (management.RuntimeSettingStatus, error) {
	s.mu.Lock()
	nodeID := s.nodeID
	version := s.softwareVersion
	sha := s.gitSHA
	s.mu.Unlock()
	if nodeID == "" {
		nodeID = "local-sqlite-node"
	}
	rev := management.ID(s.revision.Load())
	return management.RuntimeSettingStatus{
		Revision:       rev,
		PendingRestart: false,
		ApplyMode:      "restart",
		Nodes: []management.GatewayNode{
			{
				NodeID:          nodeID,
				DisplayName:     "Local (Lite Mode)",
				Status:          "active",
				SoftwareVersion: version,
				GitSHA:          sha,
				AppliedRevision: rev,
			},
		},
	}, nil
}

func (s *SQLite) RestartRuntimeNodes(ctx context.Context) (management.RuntimeSettingStatus, error) {
	status, err := s.RuntimeSettingStatus(ctx)
	if err != nil {
		return management.RuntimeSettingStatus{}, err
	}
	s.mu.Lock()
	restart := s.onRestart
	s.mu.Unlock()
	if restart != nil {
		go restart()
	}
	return status, nil
}

func cloneAnyMap(src map[string]any) map[string]any {
	raw, err := json.Marshal(src)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}
