//go:build integration

package repository

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"yaginx-gateway/internal/certificates"
	"yaginx-gateway/internal/database"
	"yaginx-gateway/internal/management"
)

func testCertPEM(t *testing.T, serial int64, issuerCN string, dnsNames []string, notBefore, notAfter time.Time) ([]byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(serial),
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		Issuer:       pkix.Name{CommonName: issuerCN},
		DNSNames:     dnsNames,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
}

func TestCertificateLifecycleHostBindingsAndRecovery(t *testing.T) {
	dsn := os.Getenv("YAGINX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("YAGINX_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	base, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close(ctx)
	schema := fmt.Sprintf("cert_lifecycle_%d", time.Now().UnixNano())
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := base.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatal(err)
	}
	defer base.Exec(ctx, "DROP SCHEMA "+quotedSchema+" CASCADE")
	isolation, err := database.WithSearchPath(dsn, schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.InitializeV2(ctx, isolation, bytes.NewBuffer(nil)); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, isolation)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := New(pool)

	now := time.Now().UTC()
	siteName := "v2-site"
	created, err := store.UpsertWebsite(ctx, management.WebsiteUpsertRequest{
		Name: &siteName,
		HostBindings: []management.WebsiteHost{
			{Hostname: "v2.example.invalid", Enabled: true, Role: "primary", AccessMode: "proxy", CertificateMode: "request"},
		},
	})
	if err != nil {
		t.Fatalf("UpsertWebsite: %v", err)
	}
	if created.HasCertificate {
		t.Fatal("expected hasCertificate=false before certificate issuance")
	}

	// domainManagedWhere must include v2 hostBindings-only sites.
	domainItem, err := store.GetDomain(ctx, "v2.example.invalid")
	if err != nil {
		t.Fatalf("GetDomain for v2 hostBindings: %v", err)
	}
	if !domainItem.AutoRequestCertificate {
		t.Fatal("expected AutoRequestCertificate=true from hostBindings")
	}

	// UpsertDomain toggling auto-renew must sync website.specifications.hostBindings.
	if _, err := store.UpsertDomain(ctx, management.DomainUpsertRequest{
		Name:                   ptr("v2.example.invalid"),
		AutoRequestCertificate: false,
	}); err != nil {
		t.Fatalf("UpsertDomain(false): %v", err)
	}
	reloaded, err := store.GetWebsite(ctx, strconv.FormatInt(int64(created.ID), 10))
	if err != nil {
		t.Fatalf("GetWebsite: %v", err)
	}
	if len(reloaded.HostBindings) != 1 || reloaded.HostBindings[0].CertificateMode != "manual" {
		t.Fatalf("expected hostBindings[0].certificateMode=manual, got %+v", reloaded.HostBindings)
	}

	// Re-enable via UpsertDomain.
	if _, err := store.UpsertDomain(ctx, management.DomainUpsertRequest{
		Name:                   ptr("v2.example.invalid"),
		AutoRequestCertificate: true,
	}); err != nil {
		t.Fatalf("UpsertDomain(true): %v", err)
	}

	// Seed a multi-SAN certificate covering v2.example.invalid + sibling.example.invalid.
	multiChain, multiKey := testCertPEM(t, 0x101, "Multi CA", []string{"v2.example.invalid", "sibling.example.invalid"}, now.Add(-time.Hour), now.Add(30*24*time.Hour))
	if _, err := store.StoreACMECertificate(ctx, multiChain, multiKey); err != nil {
		t.Fatalf("StoreACMECertificate(multi): %v", err)
	}

	// Website search/get must now report hasCertificate=true for v2 hostBindings site.
	hasCert := true
	searchPage, err := store.SearchWebsites(ctx, management.WebsiteSearchRequest{
		WebsiteSearchFilter: management.WebsiteSearchFilter{Domain: "v2.example.invalid", HasCertificate: &hasCert},
	})
	if err != nil || len(searchPage.Records) != 1 || !searchPage.Records[0].HasCertificate {
		t.Fatalf("SearchWebsites(hasCertificate=true) = %+v, err=%v", searchPage.Records, err)
	}

	// Simulate a crashed node leaving a stale 'authorizing' order, then verify StartACMEOrder recovers it.
	nodeID := "00000000-0000-0000-0000-000000000001"
	nodeFP := "0000000000000000000000000000000000000000000000000000000000000001"
	if _, err := pool.Exec(ctx, `INSERT INTO gateway_node(node_id,fingerprint,machine_fingerprint,status,node_number,last_heartbeat_at) VALUES($1::uuid,$2,$3,'active',1,clock_timestamp())`, nodeID, nodeFP, nodeFP); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO gateway_certificate_order(domains,domain_name,status,node_id,attempt,order_url,error_class,error_message,created_at,updated_at) VALUES(ARRAY['v2.example.invalid'],'v2.example.invalid','authorizing',$1::uuid,1,'','','',clock_timestamp(),clock_timestamp())`, nodeID); err != nil {
		t.Fatal(err)
	}
	orderID, started, err := store.StartACMEOrder(ctx, "v2.example.invalid", nodeID)
	if err != nil || !started || orderID == 0 {
		t.Fatalf("StartACMEOrder stale recovery failed: orderID=%d started=%v err=%v", orderID, started, err)
	}

	// CompleteACMEOrder for single-domain v2.example.invalid must populate issuer/serial
	// AND must NOT deactivate the multi-SAN cert covering sibling.example.invalid.
	singleChain, singleKey := testCertPEM(t, 0x2AB, "Single CA", []string{"v2.example.invalid"}, now.Add(-time.Hour), now.Add(60*24*time.Hour))
	if err := store.CompleteACMEOrder(ctx, int64(domainItem.ID), orderID, "v2.example.invalid", singleChain, singleKey); err != nil {
		t.Fatalf("CompleteACMEOrder: %v", err)
	}
	status, err := store.GetACMEDomainStatus(ctx, "v2.example.invalid")
	if err != nil || status.Certificate == nil {
		t.Fatalf("GetACMEDomainStatus: %+v err=%v", status, err)
	}
	if status.Certificate.Issuer == "" || status.Certificate.SerialNumber != "2AB" {
		t.Fatalf("expected issuer and serial 2AB, got issuer=%q serial=%q", status.Certificate.Issuer, status.Certificate.SerialNumber)
	}
	var multiActive bool
	if err := pool.QueryRow(ctx, `SELECT is_active FROM gateway_certificate WHERE 'sibling.example.invalid'=ANY(dns_names)`).Scan(&multiActive); err != nil || !multiActive {
		t.Fatalf("expected multi-SAN cert to remain active, active=%v err=%v", multiActive, err)
	}
	// Verify LoadCertificates + Manager.Replace succeeds with both overlapping active certs.
	entries, err := store.LoadCertificates(ctx)
	if err != nil {
		t.Fatalf("LoadCertificates: %v", err)
	}
	mgr := certificates.NewManager()
	if err := mgr.Replace(entries); err != nil {
		t.Fatalf("Manager.Replace with overlapping SANs: %v", err)
	}
	if certV2, err := mgr.GetCertificate(&tls.ClientHelloInfo{ServerName: "v2.example.invalid"}); err != nil || certV2 == nil || certV2.Leaf.SerialNumber.Int64() != 0x2AB {
		t.Fatalf("v2.example.invalid cert = %v err=%v, want serial 0x2AB", certV2, err)
	}
	if certSibling, err := mgr.GetCertificate(&tls.ClientHelloInfo{ServerName: "sibling.example.invalid"}); err != nil || certSibling == nil || certSibling.Leaf.SerialNumber.Int64() != 0x101 {
		t.Fatalf("sibling.example.invalid cert = %v err=%v, want serial 0x101", certSibling, err)
	}

	// FailACMEOrder must cancel competing retry_wait orders for the same domain.
	var failOrderID int64
	if err := pool.QueryRow(ctx, `INSERT INTO gateway_certificate_order(domains,domain_name,status,node_id,attempt,order_url,error_class,error_message,created_at,updated_at) VALUES(ARRAY['v2.example.invalid'],'v2.example.invalid','locked',$1::uuid,1,'','','',clock_timestamp(),clock_timestamp()) RETURNING id`, nodeID).Scan(&failOrderID); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordACMELockConflict(ctx, "v2.example.invalid", nodeID, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := store.FailACMEOrder(ctx, int64(domainItem.ID), failOrderID, "permanent failure"); err != nil {
		t.Fatal(err)
	}
	var pendingRetries int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM gateway_certificate_order WHERE domain_name='v2.example.invalid' AND status='retry_wait'`).Scan(&pendingRetries); err != nil || pendingRetries != 0 {
		t.Fatalf("expected competing retry_wait orders canceled, left=%d err=%v", pendingRetries, err)
	}

	// Re-enable auto-renew, then delete the v2 website and verify web_domain.is_use_free_cert is disabled and orders cleaned.
	if _, err := store.UpsertDomain(ctx, management.DomainUpsertRequest{
		Name:                   ptr("v2.example.invalid"),
		AutoRequestCertificate: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeleteWebsites(ctx, []int64{int64(created.ID)}); err != nil {
		t.Fatalf("DeleteWebsites: %v", err)
	}
	var freeCertStillOn bool
	if err := pool.QueryRow(ctx, `SELECT is_use_free_cert FROM web_domain WHERE name='v2.example.invalid'`).Scan(&freeCertStillOn); err != nil || freeCertStillOn {
		t.Fatalf("expected orphaned web_domain.is_use_free_cert=false after DeleteWebsites, got %v err=%v", freeCertStillOn, err)
	}
	var remainingOrders int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM gateway_certificate_order WHERE domain_name='v2.example.invalid'`).Scan(&remainingOrders); err != nil || remainingOrders != 0 {
		t.Fatalf("expected orphaned orders deleted for v2 hostBindings site, got %d err=%v", remainingOrders, err)
	}
}
