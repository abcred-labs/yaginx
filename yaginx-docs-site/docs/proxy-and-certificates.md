---
sidebar_position: 5
title: Websites and certificates
---

# Websites and certificates

Create websites and domains in the management console, then publish a fully
validated configuration snapshot. A route can select a destination host, match
the request host/path, apply request or response transforms, and enable CORS,
maintenance mode or access-control rules.

## Typical flow

1. Create a web domain and point DNS to the public HTTP/HTTPS listener.
2. Create a website with an upstream destination and host aliases.
3. Add child rules only after the default route works; route priority is
   explicit and route IDs are not priorities.
4. Verify the generated snapshot and reload from the management console.
5. Exercise both HTTP and HTTPS traffic, including redirects and WebSocket or
   SSE paths when those protocols are used.

## ACME HTTP-01

Yaginx automates TLS certificates via **HTTP-01** for single public hostnames
(DNS-01 and wildcard certificates such as `*.example.com` are not supported).

### Setup steps

1. Open **System → Runtime settings → Certificates** (`/systems/runtime?group=acme`).
2. Replace the default placeholder `acme.email` (`operator@example.com`, which
   Let's Encrypt rejects) with a real operations email address.
3. Choose the ACME CA environment: **Let's Encrypt Production** for live
   domains, **Let's Encrypt Staging** while validating a new setup, or a custom
   ACME directory URL.
4. Leave **Remote Challenge Endpoint** (`acme.keyValueEndpointURL`) **empty** in
   both single-node and shared-PostgreSQL multi-node clusters. Challenge values
   are stored in PostgreSQL and served through each node's local management
   key/value endpoint so every online node answers the challenge.
5. Save the group and trigger **Rolling restart nodes** so the ACME worker
   reloads the updated email and directory URL.
6. Point DNS (`A`/`AAAA`) to the gateway and ensure public **TCP port 80**
   reaches `/.well-known/acme-challenge/` on the business listener.

### Preflight verification

Before requesting a certificate, open the certificate dialog from **Host
Catalog** or the website host view and run **Preflight check**
(`POST /api/web_domain/acme/preflight`). Preflight checks are non-mutating and
do not create an ACME order or consume CA rate limits; they verify:

- Global ACME email and CA directory readiness.
- Hostname eligibility (non-empty, non-IP, non-wildcard).
- Challenge key/value write and read round-trip.
- System and public DNS (`1.1.1.1` / `8.8.8.8`) resolution.
- HTTP-01 reachability on port `80` for every resolved IP.

Use the staging directory and a disposable domain while testing. Certificate
private keys, account keys and SMTP credentials must never be committed or
included in fixture captures.

## Failure behavior

If a candidate configuration is invalid or conflicting, Yaginx keeps the last
validated proxy snapshot active. During a database outage, the data plane can
continue serving the loaded snapshot while management writes return an error;
observe `/health/ready`, request history and the system event log before making
another configuration change.
