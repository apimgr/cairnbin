# Testing Rules (PART 28, 29, 30)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER run project builds, tests, linters, or project binaries on the host.
- ALWAYS verify the theme toggle’s JavaScript enhancement and ordinary POST fallback.

## CRITICAL - ALWAYS DO
- ALWAYS test the documented user-visible behavior and project features across required tiers, including no-JavaScript behavior where applicable.
- The on-demand browser suite needs named SSR, no-JS and full-JS scenarios for every IDEA.md user-facing feature; a generic route crawl is not feature coverage.
- ALWAYS use the Docker toolchain for unit tests and the prescribed Docker/Incus tiers for integration and system tests.
- Public route checks must not authenticate; verify documented success status for every public route and use credentials only for the protected checks on the test instance.
- `make test` is the automatic Phase 1 and basic binary tier; broader Docker/Incus/E2E suites run only when the user asks for binary testing or debugging.
- ALWAYS keep documentation navigation and pages aligned with docs/ and actual behavior.
- A documentation host is owner-configured: never invent or require one, and never put an RTD token in the repository. Without a configured answering host, the local MkDocs build remains the gate and `docs host not configured` is an owner follow-up, not a failed gate.
- ALWAYS maintain translation parity across both binaries and all shipped user-facing content.
- ALWAYS preserve accessibility, language selection, RTL handling, and English fallback behavior.
- Write tests from observable AI.md rules; test required ordering and each defined UI state, not just the final outcome.
- Homepage tests assert the declared data model and exact shared component structure, including that undeclared features are absent.
- Text-node and accessible-name key-shape checks skip only literal content inside `<code>` or `translate="no"`; translation keys used by templates and handlers must exist in the default locale.
- Duplicate state-changing HTML POSTs replay their original response without repeating the action; test single and concurrent duplicates.
- Keep test resources under the project-scoped temp root and clean only task-owned resources.
- Test scripts build their local-platform binaries directly in the canonical project Go output directory; they do not call `make build` or add Makefile targets.
- Performance acceptance runs are bounded and separately generated; record capacity, ramp, duration, latency, memory, descriptor, and goroutine criteria in the external run report.

## KEY RULES SUMMARY
- Browser E2E is on-demand for beta testing, never part of the commit gate.
- `make test` verifies every hard-coded remote source URL with HEAD and ranged GET fallback, fails on 404/410, and explicitly reports network skips.

---
For complete details, see AI.md PART 28, 29, 30
