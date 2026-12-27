package acme

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"
	"time"
)

// PreflightCheck represents one diagnostic step in an operator-initiated ACME
// preflight check.
type PreflightCheck struct {
	Name    string   `json:"name"`
	Status  string   `json:"status"`
	Message string   `json:"message"`
	Details []string `json:"details,omitempty"`
}

// PreflightReport summarizes a non-mutating ACME HTTP-01 diagnostic run. It
// never creates an ACME order or consumes automatic renewal retry budget.
type PreflightReport struct {
	Hostname     string           `json:"hostname"`
	Ready        bool             `json:"ready"`
	ErrorClass   string           `json:"errorClass,omitempty"`
	Summary      string           `json:"summary"`
	Email        string           `json:"email,omitempty"`
	DirectoryURL string           `json:"directoryURL,omitempty"`
	ResolvedIPs  []string         `json:"resolvedIPs,omitempty"`
	Checks       []PreflightCheck `json:"checks"`
	CheckedAt    time.Time        `json:"checkedAt"`
}

// IsPlaceholderACMEEmail reports whether an ACME contact email is empty or
// uses an RFC 2606 example domain that Let's Encrypt rejects.
func IsPlaceholderACMEEmail(email string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(email))
	if trimmed == "" || !strings.Contains(trimmed, "@") {
		return true
	}
	parts := strings.SplitN(trimmed, "@", 2)
	domain := strings.TrimSpace(parts[1])
	return domain == "" || domain == "example.com" || domain == "example.org" || domain == "example.net" || strings.HasSuffix(domain, ".example")
}

// DiagnoseDomain runs a non-mutating ACME HTTP-01 preflight check and returns
// step-by-step diagnostics for the management console.
func DiagnoseDomain(ctx context.Context, domain, email, directoryURL string, provider KeyValueProvider, resolvers []IPResolver, client *http.Client) PreflightReport {
	trimmedDomain := strings.TrimSpace(domain)
	report := PreflightReport{
		Hostname:     trimmedDomain,
		Email:        strings.TrimSpace(email),
		DirectoryURL: strings.TrimSpace(directoryURL),
		Checks:       make([]PreflightCheck, 0, 5),
		CheckedAt:    time.Now().UTC(),
	}

	configOK := true
	if IsPlaceholderACMEEmail(email) {
		configOK = false
		report.ErrorClass = "invalid_email"
		report.Checks = append(report.Checks, PreflightCheck{
			Name:    "config",
			Status:  "fail",
			Message: "ACME 账户邮箱仍为默认占位值或无效（Let's Encrypt 会拒绝 example.com 邮箱），请先在「系统 → 运行配置 → 证书」填写真实邮箱并滚动重启节点。",
			Details: []string{"当前邮箱: " + strings.TrimSpace(email), "CA 目录: " + strings.TrimSpace(directoryURL)},
		})
	} else {
		envLabel := "自定义 CA"
		if strings.Contains(strings.ToLower(directoryURL), "acme-staging-v02.api.letsencrypt.org") {
			envLabel = "Let's Encrypt Staging（测试环境）"
		} else if strings.Contains(strings.ToLower(directoryURL), "acme-v02.api.letsencrypt.org") {
			envLabel = "Let's Encrypt Production（生产环境）"
		}
		report.Checks = append(report.Checks, PreflightCheck{
			Name:    "config",
			Status:  "pass",
			Message: fmt.Sprintf("全局 ACME 配置已就绪（%s）", envLabel),
			Details: []string{"账户邮箱: " + strings.TrimSpace(email), "CA 目录: " + strings.TrimSpace(directoryURL)},
		})
	}

	if trimmedDomain == "" || strings.Contains(trimmedDomain, "*") || net.ParseIP(trimmedDomain) != nil || strings.ContainsAny(trimmedDomain, "/?#\t\r\n ") {
		if report.ErrorClass == "" {
			report.ErrorClass = "invalid_domain"
		}
		report.Checks = append(report.Checks, PreflightCheck{
			Name:    "domain",
			Status:  "fail",
			Message: "域名格式无效，或包含通配符（*）/ IP 地址。HTTP-01 仅支持单个标准公网域名。",
		})
		report.Summary = "域名不支持 HTTP-01 自动证书申请"
		return report
	}
	report.Checks = append(report.Checks, PreflightCheck{
		Name:    "domain",
		Status:  "pass",
		Message: "域名格式有效，符合 HTTP-01 单域名校验要求。",
	})

	token, err := randomChallengeToken()
	if err != nil {
		if report.ErrorClass == "" {
			report.ErrorClass = "key_value_write_failed"
		}
		report.Checks = append(report.Checks, PreflightCheck{
			Name:    "kv",
			Status:  "fail",
			Message: fmt.Sprintf("生成预检令牌失败：%v", err),
		})
		report.Summary = "Challenge 存储写入失败"
		return report
	}
	keyAuthorization := token + ".preflight"
	if err := provider.Present(trimmedDomain, token, keyAuthorization); err != nil {
		if report.ErrorClass == "" {
			report.ErrorClass = "key_value_write_failed"
		}
		report.Checks = append(report.Checks, PreflightCheck{
			Name:    "kv",
			Status:  "fail",
			Message: fmt.Sprintf("写入 Challenge KV 失败（%v）。请检查管理端监听或远程 Challenge Endpoint 连通性。", err),
			Details: []string{"Endpoint: " + provider.BaseURL},
		})
		report.Summary = "Challenge KV 存储不可用"
		return report
	}
	got, err := provider.Resolve(token)
	if err != nil || got != keyAuthorization {
		if report.ErrorClass == "" {
			if err != nil {
				report.ErrorClass = "key_value_read_failed"
			} else {
				report.ErrorClass = "challenge_mismatch"
			}
		}
		msg := "读取 Challenge KV 回显不一致"
		if err != nil {
			msg = fmt.Sprintf("读取 Challenge KV 失败：%v", err)
		}
		report.Checks = append(report.Checks, PreflightCheck{
			Name:    "kv",
			Status:  "fail",
			Message: msg,
			Details: []string{"Endpoint: " + provider.BaseURL},
		})
		report.Summary = "Challenge KV 读写校验未通过"
		return report
	}
	report.Checks = append(report.Checks, PreflightCheck{
		Name:    "kv",
		Status:  "pass",
		Message: "Challenge KV 写入与回读正常。",
		Details: []string{"Endpoint: " + provider.BaseURL},
	})

	if len(resolvers) == 0 {
		resolvers = append([]IPResolver{systemIPResolver{}}, defaultPublicResolvers...)
	}
	addresses := make(map[string]net.IP)
	var lookupErrors []error
	var successfulLookups int
	for _, resolver := range resolvers {
		ips, lookupErr := resolver.LookupIP(ctx, trimmedDomain)
		if lookupErr != nil {
			lookupErrors = append(lookupErrors, lookupErr)
			continue
		}
		successfulLookups++
		for _, ip := range ips {
			if ip != nil {
				addresses[ip.String()] = ip
			}
		}
	}
	if len(addresses) == 0 {
		class := "dns_missing"
		msg := "未查询到 A / AAAA 解析记录，请先在 DNS 服务商添加解析并指向本网关。"
		if successfulLookups == 0 && len(lookupErrors) > 0 {
			class = "dns_lookup_failed"
			msg = fmt.Sprintf("DNS 查询失败：%v", lookupErrors[0])
		}
		if report.ErrorClass == "" {
			report.ErrorClass = class
		}
		report.Checks = append(report.Checks, PreflightCheck{
			Name:    "dns",
			Status:  "fail",
			Message: msg,
		})
		report.Summary = "DNS 解析未就绪"
		return report
	}
	ipKeys := make([]string, 0, len(addresses))
	for k := range addresses {
		ipKeys = append(ipKeys, k)
	}
	sort.Strings(ipKeys)
	report.ResolvedIPs = ipKeys
	report.Checks = append(report.Checks, PreflightCheck{
		Name:    "dns",
		Status:  "pass",
		Message: fmt.Sprintf("已解析到 %d 个目标 IP。", len(ipKeys)),
		Details: ipKeys,
	})

	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	}
	var probeDetails []string
	var firstProbeClass string
	allProbesOK := true
	for _, ipKey := range ipKeys {
		ip := addresses[ipKey]
		if err := probeHTTP01(ctx, client, ip, trimmedDomain, token, keyAuthorization); err != nil {
			allProbesOK = false
			if firstProbeClass == "" {
				if errors.Is(err, errChallengeMismatch) {
					firstProbeClass = "challenge_mismatch"
				} else {
					firstProbeClass = "challenge_unreachable"
				}
			}
			probeDetails = append(probeDetails, fmt.Sprintf("%s:80 失败 — %v", ipKey, err))
		} else {
			probeDetails = append(probeDetails, fmt.Sprintf("%s:80 通过", ipKey))
		}
	}
	if !allProbesOK {
		if report.ErrorClass == "" {
			report.ErrorClass = firstProbeClass
		}
		hint := "部分或全部解析 IP 的 80 端口 HTTP-01 验证不可达。请检查：1) 防火墙/安全组是否放行 TCP 80；2) 域名 DNS 是否指向本 Yaginx 集群；3) 若前置有反向代理/CDN，需透传 /.well-known/acme-challenge/。"
		if firstProbeClass == "challenge_mismatch" {
			hint = "80 端口返回了非预期的 Challenge 内容，可能命中了其他服务或被上游重定向/拦截。"
		}
		report.Checks = append(report.Checks, PreflightCheck{
			Name:    "http01",
			Status:  "fail",
			Message: hint,
			Details: probeDetails,
		})
		report.Summary = "HTTP-01 公网 80 端口连通性检查未通过"
		return report
	}

	report.Checks = append(report.Checks, PreflightCheck{
		Name:    "http01",
		Status:  "pass",
		Message: "所有解析 IP 的 80 端口 HTTP-01 回显均验证通过。",
		Details: probeDetails,
	})

	if !configOK {
		report.Summary = "网络与 HTTP-01 已通，但需先修正全局 ACME 邮箱并滚动重启节点"
		return report
	}
	report.Ready = true
	report.Summary = "预检全部通过，可以安全申请证书"
	return report
}

// PreflightError is returned before an ACME order is created.  Keeping the
// class stable lets callers distinguish a bad DNS/challenge setup from a CA
// failure without exposing challenge material.
type PreflightError struct {
	Class string
	Err   error
}

var errChallengeMismatch = errors.New("HTTP-01 response does not match key authorization")

func (e *PreflightError) Error() string { return fmt.Sprintf("ACME preflight %s: %v", e.Class, e.Err) }
func (e *PreflightError) Unwrap() error { return e.Err }

// IPResolver abstracts DNS lookups so deployments and tests can provide a
// resolver appropriate to their network.
type IPResolver interface {
	LookupIP(context.Context, string) ([]net.IP, error)
}

type systemIPResolver struct{}

func (systemIPResolver) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

type publicIPResolver struct{ server string }

func (r publicIPResolver) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "udp", net.JoinHostPort(r.server, "53"))
	}}
	return resolver.LookupIP(ctx, "ip", host)
}

var defaultPublicResolvers = []IPResolver{publicIPResolver{server: "1.1.1.1"}, publicIPResolver{server: "8.8.8.8"}}

// PreflightDomain verifies that the configured (possibly remote) key/value
// provider is usable and that HTTP-01 is reachable at every address returned
// by the local and public resolvers. It deliberately runs before StartACMEOrder.
func PreflightDomain(ctx context.Context, domain string, provider KeyValueProvider, resolvers []IPResolver, client *http.Client) error {
	if strings.TrimSpace(domain) == "" || strings.Contains(domain, "*") || net.ParseIP(domain) != nil {
		return &PreflightError{Class: "invalid_domain", Err: errors.New("domain is empty or wildcard")}
	}
	if strings.ContainsAny(domain, "/?#\t\r\n ") {
		return &PreflightError{Class: "invalid_domain", Err: errors.New("invalid domain")}
	}
	token, err := randomChallengeToken()
	if err != nil {
		return &PreflightError{Class: "key_value_write_failed", Err: err}
	}
	keyAuthorization := token + ".preflight"
	if err := provider.Present(domain, token, keyAuthorization); err != nil {
		return &PreflightError{Class: "key_value_write_failed", Err: err}
	}
	got, err := provider.Resolve(token)
	if err != nil {
		return &PreflightError{Class: "key_value_read_failed", Err: err}
	}
	if got != keyAuthorization {
		return &PreflightError{Class: "challenge_mismatch", Err: errors.New("key/value value mismatch")}
	}

	if len(resolvers) == 0 {
		resolvers = append([]IPResolver{systemIPResolver{}}, defaultPublicResolvers...)
	}
	addresses := make(map[string]net.IP)
	var lookupErrors []error
	var successfulLookups int
	for _, resolver := range resolvers {
		ips, lookupErr := resolver.LookupIP(ctx, domain)
		if lookupErr != nil {
			lookupErrors = append(lookupErrors, lookupErr)
			continue
		}
		successfulLookups++
		for _, ip := range ips {
			if ip != nil {
				addresses[ip.String()] = ip
			}
		}
	}
	if len(addresses) == 0 {
		if successfulLookups == 0 && len(lookupErrors) > 0 {
			return &PreflightError{Class: "dns_lookup_failed", Err: lookupErrors[0]}
		}
		return &PreflightError{Class: "dns_missing", Err: errors.New("no A or AAAA records")}
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	}
	for _, ip := range addresses {
		if err := probeHTTP01(ctx, client, ip, domain, token, keyAuthorization); err != nil {
			class := "challenge_unreachable"
			if errors.Is(err, errChallengeMismatch) {
				class = "challenge_mismatch"
			}
			return &PreflightError{Class: class, Err: err}
		}
	}
	return nil
}

func probeHTTP01(ctx context.Context, client *http.Client, ip net.IP, domain, token, expected string) error {
	host := net.JoinHostPort(ip.String(), "80")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/.well-known/acme-challenge/"+token, nil)
	if err != nil {
		return err
	}
	request.Host = domain
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP-01 returned status %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return err
	}
	if string(body) != expected {
		return errChallengeMismatch
	}
	return nil
}

func randomChallengeToken() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}
