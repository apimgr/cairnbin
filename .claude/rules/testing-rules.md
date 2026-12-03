# Testing Rules Rules (PART 28, 29, 30)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER run project builds, tests, linters, or project binaries on the host.
- ALWAYS use the Docker toolchain for unit tests and the prescribed Docker/Incus tiers for integration and system tests.
- ALWAYS test the documented user-visible behavior and project features across required tiers, including no-JavaScript behavior where applicable.

## CRITICAL - ALWAYS DO
- ALWAYS keep documentation navigation and pages aligned with docs/ and actual behavior.
- ALWAYS maintain translation parity across both binaries and all shipped user-facing content.
- ALWAYS preserve accessibility, language selection, RTL handling, and English fallback behavior.
- Keep test resources under the project-scoped temp root and clean only task-owned resources.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Test tiers | Unit tests use casjaysdev/go:latest; basic system tests use Alpine; full OS tests prefer Incus Debian Trixie. | PART 28, 29, 30 |
| Translations | All shipped locales and both binaries stay in parity. | PART 28, 29, 30 |

## QUICK REFERENCE
- Browser E2E is on-demand for beta testing, never part of the commit gate.

---
For complete details, see AI.md PART 28, 29, 30
