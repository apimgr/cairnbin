# Makefile Rules Rules (PART 25)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER build, test, lint, or run Go directly on the host.
- NEVER invoke make from CI; workflows must spell out explicit commands.
- ALWAYS route local builds and tests through Docker using casjaysdev/go:latest.

## CRITICAL - ALWAYS DO
- ALWAYS use the canonical project-scoped Go module/build cache paths.
- Keep standard targets and outputs in the stable project temp root, never in the checkout.
- Keep Makefile help accurate and targets bounded and cleanup-safe.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Toolchain | casjaysdev/go:latest is the default Go image. | PART 25 |
| CI | Do not call make in CI workflows. | PART 25 |

## QUICK REFERENCE
- Only one make invocation may run at a time per project.

---
For complete details, see AI.md PART 25
