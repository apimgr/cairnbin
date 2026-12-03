# Project Rules Rules (PART 2, 3, 4)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER put Dockerfiles or compose files at the repository root; use docker/.
- NEVER commit runtime data, logs, caches, build output, secrets, or generated binaries.
- ALWAYS keep one self-contained static binary with embedded assets and documented platform paths.

## CRITICAL - ALWAYS DO
- ALWAYS use internal_org/internal_name for stable on-disk paths and service identifiers.
- ALWAYS keep LICENSE.md and third-party license attribution aligned with embedded dependencies.
- Keep docs/ for ReadTheDocs material and tests/ for test helpers.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| License | MIT project license; preserve third-party notices. | PART 2, 3, 4 |
| Path identity | Use stable IDEA.md internal_org/internal_name values. | PART 2, 3, 4 |

## QUICK REFERENCE
- Runtime config/data/logs belong in OS-specific locations, not source directories.

---
For complete details, see AI.md PART 2, 3, 4
