# Service Rules (PART 23, 24)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER install or uninstall system services without the privilege checks specified by the spec.
- NEVER purge data during uninstall without interactive confirmation.
- ALWAYS use platform-native service definitions for systemd, launchd, and Windows SCM.
- Prefer a dedicated service account and privilege drop whenever supported; permanent root is allowed only for the documented product exception.
- On Unix, create a lowercase `{internal_name}` service account with matching UID/GID in the documented safe range; reuse only a compatible system account and fail rather than taking over a human account.

## CRITICAL - ALWAYS DO
- ALWAYS keep lifecycle commands and service templates consistent across supported platforms.
- The generated service unit includes `Documentation={docs_url}` only when the configured documentation URL answers; otherwise the unit omits `Documentation=`.
- Generated systemd units and OpenRC scripts set `HOME` to the resolved data directory. Preserve that environment value through privilege drop, and ensure the service account owns the data directory.
- Keep privilege escalation explicit and report failures with actionable errors.
- Detect runit, s6, systemd, OpenRC, and SysVinit in the exact precedence defined by PART 23; never misclassify OpenRC as SysVinit.

## KEY RULES SUMMARY
- Service management must not run implicitly during ordinary startup.

---
For complete details, see AI.md PART 23, 24
