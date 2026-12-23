# Binary Rules (PART 7, 8, 32)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER enable CGO or add undocumented runtime dependencies.
- NEVER omit the companion client; it is required for this project.

## CRITICAL - ALWAYS DO
- ALWAYS embed templates, CSS, JS, images, fonts, and shipped locale assets.
- ALWAYS support the exact server CLI flags, commands, output streams, exit codes, and NO_COLOR behavior in PART 8.
- Debug pprof cmdline exposes only the executable name; `/debug/vars` omits its `cmdline` entry so process arguments cannot leak. Both remain operator-authenticated.
- The client has one canonical `--format` flag with `json`, `table`, and `plain`; `--output` is reserved for server maintenance export file paths, and the client prints no startup banner.
- The server maintenance command set is exactly `backup,restore,update,mode,setup,pgp,security,secret,token,data,compliance,scheduler,config,email,tor,--help`; do not expose removed maintenance shortcuts.
- Never create or check server PID files on Windows or inside application containers; Windows uses the SCM and containers use runtime supervision.
- ALWAYS build static binaries for the required eight OS/architecture targets.
- ALWAYS keep client setup, API operations, context detection, and first-run behavior aligned with PART 32.
- Compare stable and beta versions by their declared ordering; devel versions require an exact commit match. Retry only idempotent HTTP methods with exponential backoff, jitter, and `Retry-After` precedence.
- TUI and GUI requests use the same resolved timeout and retry policy as CLI requests.
- Run binaries in Docker or Incus; never execute project binaries locally.

## KEY RULES SUMMARY
- All binary output and CLI help must match the spec and shipped translations.

---
For complete details, see AI.md PART 7, 8, 32
