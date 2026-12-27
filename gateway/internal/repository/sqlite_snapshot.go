package repository

import (
	"context"
	"fmt"

	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/proxy"
)

func (s *SQLite) LoadProxySnapshot(ctx context.Context) (*proxy.Snapshot, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, COALESCE(name, ''), COALESCE(specifications, '{}'), COALESCE(hosts, '[]'),
       COALESCE(proxy_rules, '[]'), COALESCE(proxy_transforms, '{}'), COALESCE(simple_responses, '[]')
FROM website ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sites := make([]proxy.Site, 0)
	for rows.Next() {
		var id int64
		var name, spec, hosts, rules, transforms, simple string
		if err := rows.Scan(&id, &name, &spec, &hosts, &rules, &transforms, &simple); err != nil {
			return nil, err
		}
		site, err := decodeProxySite(id, name, []byte(spec), []byte(hosts), []byte(rules), []byte(transforms), []byte(simple))
		if err != nil {
			return nil, err
		}
		sites = append(sites, site)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	blRows, err := s.db.QueryContext(ctx, `SELECT id, cidr FROM gateway_ip_blacklist WHERE removed_at IS NULL ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer blRows.Close()
	blacklist := make([]proxy.BlacklistRule, 0)
	for blRows.Next() {
		var rule proxy.BlacklistRule
		if err := blRows.Scan(&rule.ID, &rule.CIDR); err != nil {
			return nil, err
		}
		blacklist = append(blacklist, rule)
	}
	if err := blRows.Err(); err != nil {
		return nil, err
	}
	return &proxy.Snapshot{
		Revision:  s.revision.Load(),
		Sites:     sites,
		Blacklist: blacklist,
	}, nil
}

// ResourceCatalog implements analytics.CatalogStore for Lite Mode using only
// website, web_domain, gateway_certificate, and gateway_acme_* tables.
func (s *SQLite) ResourceCatalog(ctx context.Context, input management.ResourceCatalogQuery) (management.ResourceCatalog, error) {
	items, err := s.buildSQLiteResourceHosts(ctx)
	if err != nil {
		return management.ResourceCatalog{}, err
	}
	filter := resourceCatalogFilterFromQuery(input)
	managed, unmanaged := []management.ResourceHost{}, []management.ResourceHost{}
	for _, item := range items {
		if !resourceHostMatchesCatalogFilter(item, filter) {
			continue
		}
		if item.managed {
			managed = append(managed, resourceHostDTO(item))
		} else {
			unmanaged = append(unmanaged, resourceHostDTO(item))
		}
	}
	sortResourceHosts(managed)
	sortResourceHosts(unmanaged)
	all := append(managed, unmanaged...)
	page, err := management.NormalizePageRequest(input.PageRequest)
	if err != nil {
		return management.ResourceCatalog{}, err
	}
	paging, offset, err := management.PageWindow(page, int64(len(all)))
	if err != nil {
		return management.ResourceCatalog{}, err
	}
	start := int(offset)
	if start > len(all) {
		start = len(all)
	}
	end := min(start+paging.PageSize, len(all))
	return management.ResourceCatalog{
		Records:        all[start:end],
		Paging:         paging,
		ManagedTotal:   len(managed),
		UnmanagedTotal: len(unmanaged),
	}, nil
}

func (s *SQLite) DomainResourceView(ctx context.Context, input management.DomainResourceViewQuery) (management.DomainResourceView, error) {
	host := normalizeResourceHost(input.Host)
	if host == "" {
		return management.DomainResourceView{}, fmt.Errorf("host is required")
	}
	items, err := s.buildSQLiteResourceHosts(ctx)
	if err != nil {
		return management.DomainResourceView{}, err
	}
	item := items[host]
	if item == nil {
		item = &resourceHost{name: host, websites: []resourceWebsiteRef{}}
	}
	return management.DomainResourceView{
		Host:       resourceHostDTO(item),
		Overview:   management.AnalyticsSubjectOverview{},
		Timeseries: management.AnalyticsSubjectTimeseries{},
	}, nil
}

func (s *SQLite) WebsiteResourceView(ctx context.Context, input management.WebsiteResourceViewQuery) (management.WebsiteResourceView, error) {
	site, err := s.GetWebsite(ctx, input.ID)
	if err != nil {
		return management.WebsiteResourceView{}, err
	}
	items, err := s.buildSQLiteResourceHosts(ctx)
	if err != nil {
		return management.WebsiteResourceView{}, err
	}
	hosts := make([]management.ResourceHost, 0)
	for _, h := range normalizedWebsiteHosts(site) {
		if item, ok := items[h]; ok {
			hosts = append(hosts, resourceHostDTO(item))
		}
	}
	return management.WebsiteResourceView{
		Website:    site,
		Hosts:      hosts,
		Overview:   management.AnalyticsSubjectOverview{},
		Timeseries: management.AnalyticsSubjectTimeseries{},
	}, nil
}

func (s *SQLite) buildSQLiteResourceHosts(ctx context.Context) (map[string]*resourceHost, error) {
	websites, err := s.ListWebsites(ctx)
	if err != nil {
		return nil, err
	}
	domains, err := s.ListDomains(ctx)
	if err != nil {
		return nil, err
	}
	certs, err := s.loadCertMetaByDomain(ctx)
	if err != nil {
		return nil, err
	}
	autoSummaries, err := s.loadACMEAutoSummaries(ctx)
	if err != nil {
		return nil, err
	}
	items := make(map[string]*resourceHost)
	ensure := func(raw string) *resourceHost {
		host := normalizeResourceHost(raw)
		if host == "" {
			return nil
		}
		if items[host] == nil {
			items[host] = &resourceHost{name: host, websites: []resourceWebsiteRef{}}
		}
		return items[host]
	}
	for _, w := range websites {
		for _, h := range normalizedWebsiteHosts(w) {
			item := ensure(h)
			if item != nil {
				item.managed = true
				item.websites = append(item.websites, resourceWebsiteRef{ID: w.ID, Name: stringPointerValue(w.Name)})
			}
		}
	}
	for _, d := range domains {
		dCopy := d
		if item := ensure(stringPointerValue(d.Name)); item != nil {
			item.managed = true
			item.domainConfig = &dCopy
		}
	}
	for name, summary := range autoSummaries {
		if item := items[normalizeResourceHost(name)]; item != nil {
			item.autoSummary = summary
		}
	}
	for name, item := range items {
		if meta := matchCertMeta(name, certs); meta != nil {
			item.certificate = &resourceCertificate{
				Fingerprint: meta.fingerprint,
				NotBefore:   meta.notBefore.Unix(),
				NotAfter:    meta.notAfter.Unix(),
				IsActive:    meta.isActive,
			}
		}
	}
	return items, nil
}
