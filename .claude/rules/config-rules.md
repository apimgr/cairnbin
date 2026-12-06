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
- The mode enum has exactly `Production`, `Development`, and `Debug`; `Debug` behaves as development, reports as `development`, and appends ` [debugging]` only when debug is enabled.
- `MODE=debug` defaults debug on, but an explicit `--debug` or non-empty `DEBUG` value (true or false) wins regardless of application order; an empty `DEBUG` is unset.
- Resolve each comma-separated `DOMAIN` candidate independently, skip invalid and overlay-network values, and use the first valid candidate. Debug mode uses development host validation.
- Keep server configuration file-based and hot-reloaded; do not add runtime mutation APIs.

## KEY RULES SUMMARY
- Unknown config keys follow the PART 5 warning-and-ignore behavior.
- Health reports `server_token_invalid` and `secrets_unreadable` in every format when applicable.
- When no public origin resolves, absolute-URL consumers fail closed: email is not sent and warns once; OAuth sign-in for that provider is unavailable with an admin notice; Swagger omits `servers`; page links use relative paths.

---
For complete details, see AI.md PART 5, 6, 12
