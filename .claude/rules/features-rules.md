# Feature Rules (PART 17–22)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER introduce an external scheduler; scheduled tasks use the built-in scheduler.
- NEVER expose metrics publicly; metrics require the specified authentication and internal access.
- ALWAYS disable email quietly when SMTP is unconfigured and report delivery failures correctly.

## CRITICAL - ALWAYS DO
- ALWAYS keep GeoIP local, fail open when data is unavailable, and apply documented country rules.
- ALWAYS verify backup manifests and incremental bases before restore; derive backup keys with Argon2id.
- The configured backup directory has one canonical resolved startup path and documented fallback; backup runs recreate a missing selected directory before writing, while normal cleanup does not re-resolve it.
- Every backup manifest records `source_driver`; encrypted manifests are authenticated with the archive and plain manifests are used only to decide seeding, never to skip restore checks.
- Security alert webhooks carry summaries only and never include report bodies, contacts, or report links. Security email fallback to admin is summary-only; full encrypted reports go only to the explicit security recipient.
- ALWAYS verify release checksums before applying self-updates.
- A restart-managed update attempt must be handed to the candidate through the specified one-shot marker; a service manager does not inherit an updater process's environment.
- Cache metadata is warmed at startup and after configuration, blocklist, or GeoIP refreshes with the exact PART 9 keys and TTLs; never cache private rule contents.
- Use canonical `metrics.root.enabled` for the metrics root alias and canonical service auth keys (`metrics.allow_unauthenticated`, `metrics.{prometheus,grafana,loki}.token`).
- Keep scheduled backup/update/GeoIP/CVE tasks and CLI maintenance behavior aligned with their PARTs.
- Run the built-in `cookie_key_rotation` task daily; rotate the signing key when its stored age reaches 90 days, retaining the previous key for the documented seven-day verification window.
- When no public origin resolves, do not send email containing absolute links; log one warning. OAuth sign-in for the affected provider is unavailable with an admin notice, while the server continues starting.
- Test every hard-coded remote source URL before release with HEAD and ranged GET fallback; fail on 404/410 and explicitly report no-network skips.
- At runtime, 404/410 is permanent: retain last-good data, report source health (blocklists remain fail-open degraded), and emit one logger WARN per source per day. Timeouts, 5xx and 429 remain transient.

## KEY RULES SUMMARY
- Treat remote release, GeoIP, and other configured source data as untrusted inputs.

---
For complete details, see AI.md PART 17–22
