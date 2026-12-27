package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/platform/hostnorm"
)

func (s *SQLite) UpsertWebsite(ctx context.Context, value management.WebsiteUpsertRequest) (management.Website, error) {
	value = normalizeWebsiteDomainValues(value)
	name := strings.TrimSpace(stringPointerValue(value.Name))
	if name == "" {
		return management.Website{}, fmt.Errorf("website name is required")
	}
	if err := validateWebsiteHostBindings(value.HostBindings); err != nil {
		return management.Website{}, err
	}
	if err := validateWebsiteUpstreamPools(value.UpstreamPools); err != nil {
		return management.Website{}, err
	}
	if err := validateWebsiteRules(value.ProxyRules, value.UpstreamPools); err != nil {
		return management.Website{}, err
	}
	if err := validateWebsiteIPAccess(value.IPAccessMode, value.IPAccessCIDRs); err != nil {
		return management.Website{}, err
	}
	if err := value.RequestHistory.Normalize(); err != nil {
		return management.Website{}, err
	}

	specs := map[string]any{
		"name":                       name,
		"defaultHost":                value.DefaultHost,
		"defaultDestination":         value.DefaultDestination,
		"defaultDestinationHost":     value.DefaultDestinationHost,
		"authorizationPolicy":        value.AuthorizationPolicy,
		"preserveOriginalHost":       value.PreserveOriginalHost,
		"allowInvalidTlsCertificate": value.AllowInvalidTLSCertificate,
		"webProxy":                   value.WebProxy,
		"redirectHttpToHttps":        value.RedirectHTTPToHTTPS,
		"isMaintenanceMode":          value.IsMaintenanceMode,
		"ipAccessMode":               value.IPAccessMode,
		"ipAccessCidrs":              value.IPAccessCIDRs,
		"upstreamPools":              value.UpstreamPools,
		"hostBindings":               value.HostBindings,
		"requestHistory":             value.RequestHistory,
		"responseHeaderTimeout":      value.ResponseHeaderTimeout,
	}
	hostsList := make([]string, 0, len(value.HostBindings))
	for _, b := range value.HostBindings {
		if h, ok := hostnorm.Domain(b.Hostname); ok {
			hostsList = append(hostsList, h)
		}
	}
	if len(hostsList) == 0 && len(value.Hosts) > 0 {
		for _, h := range value.Hosts {
			if norm, ok := hostnorm.Domain(h); ok {
				hostsList = append(hostsList, norm)
			}
		}
	}

	specRaw, err := json.Marshal(specs)
	if err != nil {
		return management.Website{}, err
	}
	hostsRaw, err := json.Marshal(hostsList)
	if err != nil {
		return management.Website{}, err
	}
	rulesRaw, err := json.Marshal(value.ProxyRules)
	if err != nil {
		return management.Website{}, err
	}
	transformsRaw, err := json.Marshal(value.ProxyTransforms)
	if err != nil {
		return management.Website{}, err
	}
	simpleRaw, err := json.Marshal(value.SimpleResponses)
	if err != nil {
		return management.Website{}, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return management.Website{}, err
	}
	defer tx.Rollback()

	now := formatSQLiteTime(time.Now().UTC())
	var id int64
	if value.ID != nil {
		id = int64(*value.ID)
	}
	var previousHosts []string
	if id > 0 {
		var prevHostsRaw sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT hosts FROM website WHERE id = ?`, id).Scan(&prevHostsRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return management.Website{}, management.ErrNotFound
		}
		if err != nil {
			return management.Website{}, err
		}
		if prevHostsRaw.Valid {
			_ = json.Unmarshal([]byte(prevHostsRaw.String), &previousHosts)
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE website
SET name = ?, specifications = ?, hosts = ?, proxy_rules = ?, update_time = ?, proxy_transforms = ?, simple_responses = ?, data_schema_version = 2
WHERE id = ?`, name, string(specRaw), string(hostsRaw), string(rulesRaw), now, string(transformsRaw), string(simpleRaw), id); err != nil {
			return management.Website{}, err
		}
	} else {
		res, err := tx.ExecContext(ctx, `
INSERT INTO website (name, specifications, hosts, proxy_rules, create_time, update_time, proxy_transforms, simple_responses, data_schema_version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, 2)`, name, string(specRaw), string(hostsRaw), string(rulesRaw), now, now, string(transformsRaw), string(simpleRaw))
		if err != nil {
			return management.Website{}, err
		}
		id, _ = res.LastInsertId()
	}

	if err := syncSQLiteWebsiteDomains(ctx, tx, hostsList); err != nil {
		return management.Website{}, err
	}
	if err := disableRemovedSQLiteWebsiteHosts(ctx, tx, previousHosts, hostsList, id); err != nil {
		return management.Website{}, err
	}
	if err := tx.Commit(); err != nil {
		return management.Website{}, err
	}
	s.notifyMutate()
	return s.GetWebsite(ctx, strconv.FormatInt(id, 10))
}

func syncSQLiteWebsiteDomains(ctx context.Context, tx *sql.Tx, hosts []string) error {
	for _, h := range hosts {
		h, ok := hostnorm.Domain(h)
		if !ok {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO web_domain (name, is_use_free_cert, is_verified, free_cert_message)
VALUES (?, 0, 0, '')
ON CONFLICT (name) WHERE name IS NOT NULL DO NOTHING`, h); err != nil {
			return err
		}
	}
	return nil
}

func disableRemovedSQLiteWebsiteHosts(ctx context.Context, tx *sql.Tx, previousHosts, currentHosts []string, websiteID int64) error {
	currentSet := make(map[string]bool, len(currentHosts))
	for _, h := range currentHosts {
		if norm, ok := hostnorm.Domain(h); ok {
			currentSet[norm] = true
		}
	}
	removed := make([]string, 0)
	for _, h := range previousHosts {
		if norm, ok := hostnorm.Domain(h); ok && !currentSet[norm] {
			removed = append(removed, norm)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	// Check if any other website still references these hosts.
	rows, err := tx.QueryContext(ctx, `SELECT hosts FROM website WHERE id <> ?`, websiteID)
	if err != nil {
		return err
	}
	stillUsed := make(map[string]bool)
	for rows.Next() {
		var raw sql.NullString
		if err := rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		if raw.Valid {
			var list []string
			if json.Unmarshal([]byte(raw.String), &list) == nil {
				for _, item := range list {
					if norm, ok := hostnorm.Domain(item); ok {
						stillUsed[norm] = true
					}
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, h := range removed {
		if !stillUsed[h] {
			if _, err := tx.ExecContext(ctx, `UPDATE web_domain SET is_use_free_cert = 0 WHERE lower(name) = lower(?)`, h); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *SQLite) UpsertWebsiteIPAccess(ctx context.Context, input management.WebsiteIPAccessUpsertRequest) (management.WebsiteIPAccessRule, error) {
	cidr, err := normalizeWebsiteAccessCIDR(input.CIDR)
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	defer tx.Rollback()
	id := int64(input.WebsiteID)
	var name string
	var specRaw sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(name, ''), specifications FROM website WHERE id = ?`, id).Scan(&name, &specRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return management.WebsiteIPAccessRule{}, management.ErrNotFound
	}
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	spec, err := decodeWebsiteSpecifications([]byte(specRaw.String))
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	cidrs, err := websiteAccessCIDRsFromSpec(spec)
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	mode, _ := spec["ipAccessMode"].(string)
	if strings.TrimSpace(mode) == "" || mode == "none" {
		mode = "blacklist"
	}
	if !containsString(cidrs, cidr) {
		cidrs = append(cidrs, cidr)
	}
	if err := validateWebsiteIPAccess(mode, cidrs); err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	spec["ipAccessMode"] = mode
	spec["ipAccessCidrs"] = cidrs
	encoded, err := json.Marshal(spec)
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE website SET specifications = ?, update_time = ? WHERE id = ?`, string(encoded), formatSQLiteTime(time.Now().UTC()), id); err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	if err := tx.Commit(); err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	s.notifyMutate()
	return management.WebsiteIPAccessRule{WebsiteID: management.ID(id), Mode: mode, CIDR: cidr, CIDRs: cidrs}, nil
}

func (s *SQLite) RemoveWebsiteIPAccess(ctx context.Context, input management.WebsiteIPAccessRemoveRequest) (management.WebsiteIPAccessRule, error) {
	cidr, err := normalizeWebsiteAccessCIDR(input.CIDR)
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	defer tx.Rollback()
	id := int64(input.WebsiteID)
	var name string
	var specRaw sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(name, ''), specifications FROM website WHERE id = ?`, id).Scan(&name, &specRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return management.WebsiteIPAccessRule{}, management.ErrNotFound
	}
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	spec, err := decodeWebsiteSpecifications([]byte(specRaw.String))
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	cidrs, err := websiteAccessCIDRsFromSpec(spec)
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	next := make([]string, 0, len(cidrs))
	for _, item := range cidrs {
		if item != cidr {
			next = append(next, item)
		}
	}
	mode, _ := spec["ipAccessMode"].(string)
	if len(next) == 0 {
		mode = "none"
	}
	spec["ipAccessMode"] = mode
	spec["ipAccessCidrs"] = next
	encoded, err := json.Marshal(spec)
	if err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE website SET specifications = ?, update_time = ? WHERE id = ?`, string(encoded), formatSQLiteTime(time.Now().UTC()), id); err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	if err := tx.Commit(); err != nil {
		return management.WebsiteIPAccessRule{}, err
	}
	s.notifyMutate()
	return management.WebsiteIPAccessRule{WebsiteID: management.ID(id), Mode: mode, CIDR: cidr, CIDRs: next}, nil
}

func (s *SQLite) ListWebsites(ctx context.Context) ([]management.Website, error) {
	certDomains, err := s.activeCertificateDomains(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, COALESCE(name, ''), COALESCE(specifications, '{}'), COALESCE(hosts, '[]'), COALESCE(proxy_rules, '[]'),
       COALESCE(proxy_transforms, '{}'), COALESCE(simple_responses, '[]'), update_time
FROM website ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]management.Website, 0)
	for rows.Next() {
		var id int64
		var name, spec, hosts, rules, transforms, simple, updatedRaw string
		if err := rows.Scan(&id, &name, &spec, &hosts, &rules, &transforms, &simple, &updatedRaw); err != nil {
			return nil, err
		}
		hasCert := websiteHasActiveCert(hosts, certDomains)
		m, err := websiteMapWithCollectionsAt(id, name, []byte(spec), []byte(hosts), []byte(rules), []byte(transforms), []byte(simple), parseSQLiteTime(updatedRaw), hasCert)
		if err != nil {
			return nil, err
		}
		item, err := websiteFromMap(m)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *SQLite) SearchWebsites(ctx context.Context, input management.WebsiteSearchRequest) (management.Page[management.Website], error) {
	all, err := s.ListWebsites(ctx)
	if err != nil {
		return management.Page[management.Website]{}, err
	}
	filter := normalizeWebsiteSearchFilter(input.WebsiteSearchFilter)
	filtered := make([]management.Website, 0, len(all))
	for _, site := range all {
		if !matchesWebsiteFilter(site, filter) {
			continue
		}
		filtered = append(filtered, site)
	}
	page, err := management.NormalizePageRequest(input.PageRequest)
	if err != nil {
		return management.Page[management.Website]{}, err
	}
	paging, offset, err := management.PageWindow(page, int64(len(filtered)))
	if err != nil {
		return management.Page[management.Website]{}, err
	}
	start := int(offset)
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + paging.PageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	return management.Page[management.Website]{
		Records: filtered[start:end],
		Paging:  paging,
	}, nil
}

func matchesWebsiteFilter(site management.Website, filter management.WebsiteSearchFilter) bool {
	if filter.HasCertificate != nil && site.HasCertificate != *filter.HasCertificate {
		return false
	}
	if filter.Domain != "" {
		matched := strings.Contains(strings.ToLower(stringPointerValue(site.Name)), filter.Domain)
		if !matched {
			for _, h := range site.Hosts {
				if strings.Contains(strings.ToLower(h), filter.Domain) {
					matched = true
					break
				}
			}
		}
		if !matched {
			return false
		}
	}
	if filter.Upstream != "" {
		matched := site.DefaultDestination != nil && strings.Contains(strings.ToLower(*site.DefaultDestination), filter.Upstream)
		if !matched {
			for _, rule := range site.ProxyRules {
				if rule.Destination != nil && strings.Contains(strings.ToLower(*rule.Destination), filter.Upstream) {
					matched = true
					break
				}
			}
		}
		if !matched {
			for _, pool := range site.UpstreamPools {
				for _, ep := range pool.Endpoints {
					if strings.Contains(strings.ToLower(ep.Address), filter.Upstream) {
						matched = true
						break
					}
				}
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func (s *SQLite) GetWebsite(ctx context.Context, key string) (management.Website, error) {
	certDomains, err := s.activeCertificateDomains(ctx)
	if err != nil {
		return management.Website{}, err
	}
	var query string
	var arg any
	if id, err := parseID(key); err == nil {
		query = `SELECT id, COALESCE(name, ''), COALESCE(specifications, '{}'), COALESCE(hosts, '[]'), COALESCE(proxy_rules, '[]'), COALESCE(proxy_transforms, '{}'), COALESCE(simple_responses, '[]'), update_time FROM website WHERE id = ?`
		arg = id
	} else {
		query = `SELECT id, COALESCE(name, ''), COALESCE(specifications, '{}'), COALESCE(hosts, '[]'), COALESCE(proxy_rules, '[]'), COALESCE(proxy_transforms, '{}'), COALESCE(simple_responses, '[]'), update_time FROM website WHERE lower(name) = lower(?) LIMIT 1`
		arg = strings.TrimSpace(key)
	}
	var id int64
	var name, spec, hosts, rules, transforms, simple, updatedRaw string
	err = s.db.QueryRowContext(ctx, query, arg).Scan(&id, &name, &spec, &hosts, &rules, &transforms, &simple, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return management.Website{}, management.ErrNotFound
	}
	if err != nil {
		return management.Website{}, err
	}
	hasCert := websiteHasActiveCert(hosts, certDomains)
	m, err := websiteMapWithCollectionsAt(id, name, []byte(spec), []byte(hosts), []byte(rules), []byte(transforms), []byte(simple), parseSQLiteTime(updatedRaw), hasCert)
	if err != nil {
		return management.Website{}, err
	}
	return websiteFromMap(m)
}

func (s *SQLite) DeleteWebsite(ctx context.Context, key string) error {
	id, err := parseID(key)
	if err != nil {
		return management.ErrNotFound
	}
	res, err := s.DeleteWebsites(ctx, []int64{id})
	if err != nil {
		return err
	}
	if len(res.DeletedIDs) == 0 {
		return management.ErrNotFound
	}
	return nil
}

func (s *SQLite) DeleteWebsites(ctx context.Context, ids []int64) (management.WebsiteBatchDeleteResult, error) {
	result := management.WebsiteBatchDeleteResult{DeletedIDs: []management.ID{}, NotFoundIDs: []management.ID{}}
	if len(ids) == 0 {
		return result, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	for _, id := range ids {
		var hostsRaw sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT hosts FROM website WHERE id = ?`, id).Scan(&hostsRaw)
		if errors.Is(err, sql.ErrNoRows) {
			result.NotFoundIDs = append(result.NotFoundIDs, management.ID(id))
			continue
		}
		if err != nil {
			return result, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM website WHERE id = ?`, id); err != nil {
			return result, err
		}
		var hosts []string
		if hostsRaw.Valid {
			_ = json.Unmarshal([]byte(hostsRaw.String), &hosts)
		}
		if err := disableRemovedSQLiteWebsiteHosts(ctx, tx, hosts, nil, id); err != nil {
			return result, err
		}
		result.DeletedIDs = append(result.DeletedIDs, management.ID(id))
	}
	if err := tx.Commit(); err != nil {
		return result, err
	}
	if len(result.DeletedIDs) > 0 {
		s.notifyMutate()
	}
	return result, nil
}

func (s *SQLite) activeCertificateDomains(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT dns_names, not_after FROM gateway_certificate WHERE is_active = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := make(map[string]bool)
	for rows.Next() {
		var namesRaw, notAfterRaw string
		if err := rows.Scan(&namesRaw, &notAfterRaw); err != nil {
			return nil, err
		}
		if !parseSQLiteTime(notAfterRaw).After(now) {
			continue
		}
		var names []string
		if json.Unmarshal([]byte(namesRaw), &names) == nil {
			for _, name := range names {
				if norm, ok := hostnorm.Domain(name); ok {
					out[norm] = true
				} else {
					out[strings.ToLower(strings.TrimSpace(name))] = true
				}
			}
		}
	}
	return out, rows.Err()
}

func websiteHasActiveCert(hostsRaw string, certDomains map[string]bool) bool {
	if len(certDomains) == 0 {
		return false
	}
	var hosts []string
	if json.Unmarshal([]byte(hostsRaw), &hosts) != nil {
		return false
	}
	for _, h := range hosts {
		norm, ok := hostnorm.Domain(h)
		if !ok {
			norm = strings.ToLower(strings.TrimSpace(h))
		}
		if certDomains[norm] {
			return true
		}
		if idx := strings.IndexByte(norm, '.'); idx > 0 {
			if certDomains["*"+norm[idx:]] {
				return true
			}
		}
	}
	return false
}
