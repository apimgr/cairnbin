# Service Rules Rules (PART 23, 24)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER install or uninstall system services without the privilege checks specified by the spec.
- NEVER purge data during uninstall without interactive confirmation.
- ALWAYS use platform-native service definitions for systemd, launchd, and Windows SCM.

## CRITICAL - ALWAYS DO
- ALWAYS keep lifecycle commands and service templates consistent across supported platforms.
- Keep privilege escalation explicit and report failures with actionable errors.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Install | System-level service management requires root/admin privileges. | PART 23, 24 |
| Uninstall | Interactive [y/N] confirmation is required before data purge. | PART 23, 24 |

## QUICK REFERENCE
- Service management must not run implicitly during ordinary startup.

---
For complete details, see AI.md PART 23, 24
