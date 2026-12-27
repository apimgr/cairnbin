# Makefile Rules (PART 25)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER build, test, lint, or run Go directly on the host.
- NEVER invoke make from CI; workflows must spell out explicit commands.
- ALWAYS route local builds and tests through Docker using casjaysdev/go:latest.

## CRITICAL - ALWAYS DO
- ALWAYS use the canonical project-scoped Go module/build cache paths.
- Cap the shared Go compile cache with `GO_BUILD_MAX_MB` (20 GiB by default); `make build`, `make release`, and `make test` clear it before building when it reaches the cap.
- Keep standard targets and outputs in the stable project temp root, never in the checkout.
- Keep Makefile help accurate and targets bounded and cleanup-safe.
- Resolve local build versions as user-provided `VERSION`, then non-empty `release.txt`, then the short devel commit ID; CI never reads `release.txt`.
- Keep test and lint gates aligned with the actual project packages, assets, and all supported source locales; build outputs and caches stay under the project-scoped temp root.
- A local source archive excludes VCS/provider directories, build outputs, volumes, and personal/runtime AI tool files; generated archive checksums cover every other staged release asset.
- Run the complete gate once after the related changes are finished; no per-file test/build/lint runs.

## KEY RULES SUMMARY
- Only one make invocation may run at a time per project.

---
For complete details, see AI.md PART 25
