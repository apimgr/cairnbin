# Configuration Rules Rules (PART 5, 6, 12)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER store generated runtime server.yml/secrets.yml in the repository.
- NEVER put secrets in server.yml; secret values belong in secrets.yml and must be redacted.
- ALWAYS resolve settings in the specified order: CLI flags, environment, files, defaults.

## CRITICAL - ALWAYS DO
- ALWAYS validate configuration and apply documented sane defaults for invalid values.
- ALWAYS use exact documented server.* configuration keys and environment variable names.
- Keep development mode sanitized; debug endpoints require explicit debug activation.
- Keep server configuration file-based and hot-reloaded; do not add runtime mutation APIs.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Config files | server.yml plus secrets.yml and YAML drop-ins. | PART 5, 6, 12 |
| Debug | Explicit --debug/DEBUG opt-in; mode=development does not enable debug endpoints. | PART 5, 6, 12 |

## QUICK REFERENCE
- Unknown config keys follow the PART 5 warning-and-ignore behavior.

---
For complete details, see AI.md PART 5, 6, 12
