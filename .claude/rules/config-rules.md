# Configuration Rules (PART 5, 6, 12)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER store generated runtime server.yml/secrets.yml in the repository.
- NEVER put secrets in server.yml; secret values belong in secrets.yml and must be redacted.

## CRITICAL - ALWAYS DO
- ALWAYS follow the per-setting precedence and reload behavior specified in PART 5; do not assume a universal override order.
- ALWAYS validate configuration and apply documented sane defaults for invalid values.
- ALWAYS use exact documented server.* configuration keys and environment variable names.
- A malformed operator token is preserved, logged by key only, and makes operator auth fail closed; it degrades health without stopping startup.
- An unreadable or unparseable secrets.yml is never replaced or regenerated over; start degraded with its secrets unavailable.
- Keep development mode sanitized; debug endpoints require explicit debug activation.
- Keep server configuration file-based and hot-reloaded; do not add runtime mutation APIs.

## KEY RULES SUMMARY
- Unknown config keys follow the PART 5 warning-and-ignore behavior.
- Health reports `server_token_invalid` and `secrets_unreadable` in every format when applicable.

---
For complete details, see AI.md PART 5, 6, 12
