# Binary Rules Rules (PART 7, 8, 32)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER enable CGO or add undocumented runtime dependencies.
- NEVER omit the companion client; it is required for this project.
- ALWAYS embed templates, CSS, JS, images, fonts, and shipped locale assets.

## CRITICAL - ALWAYS DO
- ALWAYS support the exact server CLI flags, commands, output streams, exit codes, and NO_COLOR behavior in PART 8.
- ALWAYS build static binaries for the required eight OS/architecture targets.
- ALWAYS keep client setup, API operations, context detection, and first-run behavior aligned with PART 32.
- Run binaries in Docker or Incus; never execute project binaries locally.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Server | cairnbin is the server binary. | PART 7, 8, 32 |
| Client | cairnbin-cli is required and provides full API access. | PART 7, 8, 32 |

## QUICK REFERENCE
- All binary output and CLI help must match the spec and shipped translations.

---
For complete details, see AI.md PART 7, 8, 32
