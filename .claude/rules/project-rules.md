# Project Rules (PART 2, 3, 4)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER put Dockerfiles or compose files at the repository root; use docker/.
- NEVER commit runtime data, logs, caches, build output, secrets, or generated binaries.

## CRITICAL - ALWAYS DO
- ALWAYS keep one self-contained static binary with embedded assets and documented platform paths.
- ALWAYS use internal_org/internal_name for stable on-disk paths and service identifiers.
- Use IDEA.md `app_name` for the human-facing display name; keep it distinct from the stable lowercase project and internal names.
- Keep root `CLAUDE.md`, `AGENTS.md`, and `.claude/CLAUDE.md` as short loaders; root `AGENTS.md` is an exact real-file copy of root `CLAUDE.md`.
- ALWAYS keep LICENSE.md and third-party license attribution aligned with embedded dependencies.
- Verify third-party content permissions and item provenance before embedding; attribution alone does not grant redistribution rights.
- Keep docs/ for ReadTheDocs material and tests/ for test helpers.
- Source code is MIT and built binaries are GPL-3.0-or-later; AGPL dependencies are allowed only when IDEA.md names them, and all third-party assets retain their own licenses.

## KEY RULES SUMMARY
- Runtime config/data/logs belong in OS-specific locations, not source directories.
- On Windows system installs, config lives under `%ProgramData%/{internal_org}/{internal_name}/config/`; do not flatten it into the application directory.

---
For complete details, see AI.md PART 2, 3, 4
