# Service Rules (PART 23, 24)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER install or uninstall system services without the privilege checks specified by the spec.
- NEVER purge data during uninstall without interactive confirmation.
- ALWAYS use platform-native service definitions for systemd, launchd, and Windows SCM.
- Prefer a dedicated service account and privilege drop whenever supported; permanent root is allowed only for the documented product exception.

## CRITICAL - ALWAYS DO
- ALWAYS keep lifecycle commands and service templates consistent across supported platforms.
- Keep privilege escalation explicit and report failures with actionable errors.

## KEY RULES SUMMARY
- Service management must not run implicitly during ordinary startup.

---
For complete details, see AI.md PART 23, 24
