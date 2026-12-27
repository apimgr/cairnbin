# CI/CD Rules (PART 27)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER call make in CI or install toolchains inline in workflow steps.
- NEVER use unpinned third-party actions, broad write permissions, or expose secrets to untrusted fork code.
- ALWAYS keep GitHub, GitLab, Gitea/Forgejo, and Jenkins pipelines consistent with project build/test requirements.

## CRITICAL - ALWAYS DO
- ALWAYS run secret scanning and language vulnerability scanning; critical/high findings fail builds.
- ALWAYS pin actions by full SHA and use Renovate for dependency updates.
- ALWAYS verify the real provider CI run after a push and fix failures before completion.
- Wait for provider CI with one bounded, rate-limit-safe wait; do not poll status APIs in a tight loop.
- Go workflows use casjaysdev/go:latest directly without build-image preflight or build-toolchain workflow.
- Never pin the Go toolchain in workflows; let the image and `go.mod` select the compiler.
- `licenses.yml` is recommended, not required; when configured, it is the independent dependency-license check.
- Cancel superseded branch-push runs by ref and tag-release runs only by their exact tag ref; different releases must not cancel each other.
- Tagged releases include SHA-256 and SHA-512 manifests covering every other asset, release notes for the actual change set, and a machine-readable SBOM; never fake signatures or attestations.
- Each provider's blocking gates must match actual project tests and build outputs; image scans inspect the image built in that same pipeline.

## KEY RULES SUMMARY
- Keep workflow permissions least-privilege and workflow policy checks blocking.

---
For complete details, see AI.md PART 27
