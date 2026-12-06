# Binary Rules (PART 7, 8, 32)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER enable CGO or add undocumented runtime dependencies.
- NEVER omit the companion client; it is required for this project.

## CRITICAL - ALWAYS DO
- ALWAYS embed templates, CSS, JS, images, fonts, and shipped locale assets.
- ALWAYS support the exact server CLI flags, commands, output streams, exit codes, and NO_COLOR behavior in PART 8.
- The server maintenance command set is exactly `backup,restore,update,mode,setup,pgp,security,secret,token,scheduler,--help`; do not expose removed maintenance shortcuts.
- ALWAYS build static binaries for the required eight OS/architecture targets.
- ALWAYS keep client setup, API operations, context detection, and first-run behavior aligned with PART 32.
- Run binaries in Docker or Incus; never execute project binaries locally.

## KEY RULES SUMMARY
- All binary output and CLI help must match the spec and shipped translations.

---
For complete details, see AI.md PART 7, 8, 32
