# CI/CD Rules Rules (PART 27)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER call make in CI or install toolchains inline in workflow steps.
- NEVER use unpinned third-party actions, broad write permissions, or expose secrets to untrusted fork code.
- ALWAYS keep GitHub, GitLab, Gitea/Forgejo, and Jenkins pipelines consistent with project build/test requirements.

## CRITICAL - ALWAYS DO
- ALWAYS run secret scanning and language vulnerability scanning; critical/high findings fail builds.
- ALWAYS pin actions by full SHA and use Renovate for dependency updates.
- ALWAYS verify the real provider CI run after a push and fix failures before completion.
- Go workflows use casjaysdev/go:latest directly without build-image preflight or build-toolchain workflow.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Provider | Detect from the configured origin; this project uses GitHub as origin. | PART 27 |
| Go image | Use casjaysdev/go:latest directly. | PART 27 |

## QUICK REFERENCE
- Keep workflow permissions least-privilege and workflow policy checks blocking.

---
For complete details, see AI.md PART 27
