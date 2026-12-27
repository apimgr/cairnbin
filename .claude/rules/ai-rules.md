# AI Rules (PART 0, 1, 33)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER modify AI.md; it is the read-only implementation source of truth.
- NEVER guess, skip a required step, add unspecified features, or leave stubs/TODOs.
- NEVER run Go build, test, or run commands on the host; use the Docker toolchain through Makefile targets.

## CRITICAL - ALWAYS DO
- ALWAYS read the relevant PART and its cross-references before changing code.
- Before every change, search the whole topic across the project, read every matching implementation and documentation file, and record the topic inventory; after the change, repeat the search and resolve remaining matches.
- ALWAYS follow AI.md over conflicting code, generic conventions, or IDEA.md.
- ALWAYS keep implementation, IDEA.md, README, docs, API specs, and CLI help in sync.
- Keep IDEA.md limited to product requirements; implementation rules stay in AI.md. Correct IDEA.md contradictions there; if AI.md itself is contradictory, handle it as a template defect and do not edit SPEC.md unless the user or project has explicitly established an override.
- Before claiming completion, check the final AI.md checklist and verify the actual behavior; do not infer compliance from names or successful builds.
- Run the relevant test and lint gates once after all related changes are complete; do not run checks after each file or edit.
- Never pin the Go toolchain in a build step; the toolchain image and `go.mod` select Go.
- Verify the task's changed PARTs and matching FINAL CHECKPOINT items only; do not claim a whole-project audit from a task-scoped check.
- Return to the prior PART after following a cross-reference; do not skip the rest of that section.
- At session, task, sync, and commit boundaries, check the on-disk AI.md, IDEA.md, and SPEC.md fingerprints; never rely on a prior copy or wait for the user to announce a spec change.
- Report each discovered issue and fix it unless the spec leaves a genuine blocking decision.
- IDEA.md may declare product features, data models, business rules, audience, explicit optional capabilities and only the specific implementation choices AI.md delegates to IDEA.md; it must not restate general implementation rules.
- Use lowercase snake_case for scripts and preserve filenames AI.md names exactly.
- On a requested repository rename, update files and remote identity but never move the local checkout; record its expected path and move command for the user in TODO.AI.md.
- Keep the remote description, website and topics accurate from IDEA.md and configured public documentation; visibility and other metadata change only when explicitly requested.

## KEY RULES SUMMARY
- server = cairnbin server binary; client = cairnbin-cli.
- Operator configures the server through files and the CLI.

---
For complete details, see AI.md PART 0, 1, 33
