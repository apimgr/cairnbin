# Feature Rules (PART 17–22)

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
- Test every hard-coded remote source URL before release with HEAD and ranged GET fallback; fail on 404/410 and explicitly report no-network skips.
- At runtime, 404/410 is permanent: retain last-good data, report source health (blocklists remain fail-open degraded), and emit one logger WARN per source per day. Timeouts, 5xx and 429 remain transient.

## KEY RULES SUMMARY
- Treat remote release, GeoIP, and other configured source data as untrusted inputs.

---
For complete details, see AI.md PART 17–22
