# Testing Rules (PART 28, 29, 30)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER run project builds, tests, linters, or project binaries on the host.
- ALWAYS verify the theme toggle’s JavaScript enhancement and ordinary POST fallback.

## CRITICAL - ALWAYS DO
- ALWAYS test the documented user-visible behavior and project features across required tiers, including no-JavaScript behavior where applicable.
- ALWAYS use the Docker toolchain for unit tests and the prescribed Docker/Incus tiers for integration and system tests.
- `make test` is the automatic Phase 1 and basic binary tier; broader Docker/Incus/E2E suites run only when the user asks for binary testing or debugging.
- ALWAYS keep documentation navigation and pages aligned with docs/ and actual behavior.
- ALWAYS maintain translation parity across both binaries and all shipped user-facing content.
- ALWAYS preserve accessibility, language selection, RTL handling, and English fallback behavior.
- Write tests from observable AI.md rules; test required ordering and each defined UI state, not just the final outcome.
- Homepage tests assert the declared data model and exact shared component structure, including that undeclared features are absent.
- Text-node and accessible-name key-shape checks skip only literal content inside `<code>` or `translate="no"`; translation keys used by templates and handlers must exist in the default locale.
- Duplicate state-changing HTML POSTs replay their original response without repeating the action; test single and concurrent duplicates.
- Keep test resources under the project-scoped temp root and clean only task-owned resources.
- Performance acceptance runs are bounded and separately generated; record capacity, ramp, duration, latency, memory, descriptor, and goroutine criteria in the external run report.

## KEY RULES SUMMARY
- Browser E2E is on-demand for beta testing, never part of the commit gate.
- `make test` verifies every hard-coded remote source URL with HEAD and ranged GET fallback, fails on 404/410, and explicitly reports network skips.

---
For complete details, see AI.md PART 28, 29, 30
