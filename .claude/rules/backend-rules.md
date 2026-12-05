# Backend Rules (PART 9, 10, 11, 31)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER concatenate untrusted input into SQL, commands, filesystem paths, or HTML.
- NEVER compare security tokens with ordinary equality; hash and compare in constant time as specified.
- NEVER silently discard errors or expose stack traces/secrets in user-facing output.

## CRITICAL - ALWAYS DO
- ALWAYS parameterize SQL, honor transaction and connection-pool requirements, and use idempotent startup schema creation; do not invent migration files or version tracking.
- ALWAYS enforce security headers, request limits, rate limits, safe logging, and audit integrity.
- ALWAYS keep Tor non-fatal and auto-enabled when available; I2P follows container-aware defaults and explicit overrides.
- Keep paste content escaped/sanitized and metrics private as specified.

## KEY RULES SUMMARY
- A remote libSQL/Turso primary always has a local SQLite mirror; it serves reads and writes during outages, and remote values win during normal reconciliation.
- Treat HTTP requests, paste content, uploads, and inbound credentials as untrusted.
- A remote primary outage serves reads and writes through the mirror; remote values win reconciliation.

---
For complete details, see AI.md PART 9, 10, 11, 31
