# Backend Rules (PART 9, 10, 11, 31)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER concatenate untrusted input into SQL, commands, filesystem paths, or HTML.
- NEVER compare security tokens with ordinary equality; hash and compare in constant time as specified.
- NEVER silently discard errors or expose stack traces/secrets in user-facing output.

## CRITICAL - ALWAYS DO
- ALWAYS parameterize SQL, honor transaction and connection-pool requirements, and use idempotent startup schema creation. Record the specification version for reset-cutoff checks; keep the migration list empty and its runner ready for the version when migrations start.
- Support the five documented SQL drivers; remote table/index names use the `srv_` prefix and remote primaries keep one local SQLite mirror for outage reads and writes.
- ALWAYS enforce security headers, request limits, rate limits, safe logging, and audit integrity.
- Store security-report content encrypted and researcher contact separately under AES-256-GCM; persist the canonical researcher locale for acknowledgments and later status notices. Re-encrypt both report content and contact records during encryption-key rotation.
- ALWAYS keep Tor non-fatal and auto-enabled when available; I2P follows container-aware defaults and explicit overrides.
- I2P support is built into the code, image and tests for every project; only runtime activation follows `i2p.enabled` and its container-aware default.
- Use `tor.expose` and `i2p.expose` as the sole address-disclosure switches across autodiscovery, health hostnames, shared footers and help pages; disabled exposure means empty or omitted addresses.
- Own-origin checks (MCP/WebSocket) use configured DOMAIN hosts, exposed Tor/I2P addresses, trusted-proxy-learned hosts, and—only when DOMAIN is empty—the node's localhost, loopback, system hostname, and interface addresses. Never trust the request Host alone; wildcard CORS does not add an origin.
- Keep paste content escaped/sanitized and metrics private as specified.
- Cache warming stores only security metadata (blocklist summaries and GeoIP database metadata), never raw rules, credentials, or database contents; use the PART 9 one-hour blocklist and seven-day GeoIP TTLs.

## KEY RULES SUMMARY
- A remote libSQL/Turso primary always has a local SQLite mirror; it serves reads and writes during outages, and remote values win during normal reconciliation.
- Treat HTTP requests, paste content, uploads, and inbound credentials as untrusted.
- A remote primary outage serves reads and writes through the mirror; remote values win reconciliation.
- The remote-database SQLite mirror is one file and one namespace across server and users schemas. Table names are globally unique across both schemas; any shared `replication_*` names receive schema prefixes in both schemas, while mirror names match remote names.
- Remote database credentials and TLS configuration follow PART 5/10; never log full connection strings or TLS private-key contents.

---
For complete details, see AI.md PART 9, 10, 11, 31
