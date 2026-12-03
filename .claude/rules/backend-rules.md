# Backend Rules Rules (PART 9, 10, 11, 31)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER concatenate untrusted input into SQL, commands, filesystem paths, or HTML.
- NEVER compare security tokens with ordinary equality; hash and compare in constant time as specified.
- NEVER silently discard errors or expose stack traces/secrets in user-facing output.

## CRITICAL - ALWAYS DO
- ALWAYS use prepared SQL statements, bounded connection pools, migrations, and transaction rules.
- ALWAYS enforce security headers, request limits, rate limits, safe logging, and audit integrity.
- ALWAYS keep Tor non-fatal and auto-enabled when available; I2P follows container-aware defaults and explicit overrides.
- Keep paste content escaped/sanitized and metrics private as specified.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Database | SQLite is local default; libSQL/Turso is optional remote storage. | PART 9, 10, 11, 31 |
| Token handling | Store hashes; apply constant-time comparisons. | PART 9, 10, 11, 31 |

## QUICK REFERENCE
- Treat HTTP requests, paste content, uploads, and inbound credentials as untrusted.

---
For complete details, see AI.md PART 9, 10, 11, 31
