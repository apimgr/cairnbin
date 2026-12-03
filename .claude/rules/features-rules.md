# Feature Rules Rules (PART 17–22)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER introduce an external scheduler; scheduled tasks use the built-in scheduler.
- NEVER expose metrics publicly; metrics require the specified authentication and internal access.
- ALWAYS disable email quietly when SMTP is unconfigured and report delivery failures correctly.

## CRITICAL - ALWAYS DO
- ALWAYS keep GeoIP local, fail open when data is unavailable, and apply documented country rules.
- ALWAYS verify backup manifests and incremental bases before restore; derive backup keys with Argon2id.
- ALWAYS verify release checksums before applying self-updates.
- Keep scheduled backup/update/GeoIP/CVE tasks and CLI maintenance behavior aligned with their PARTs.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Scheduler | Built-in scheduler only; no external cron. | PART 17–22 |
| Restore | Verify archive integrity before extracting or restoring. | PART 17–22 |

## QUICK REFERENCE
- Treat remote release and GeoIP data as untrusted inputs.

---
For complete details, see AI.md PART 17–22
