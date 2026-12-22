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
- Keep IDEA.md limited to product requirements; implementation rules stay in AI.md, and log AI.md contradictions only in the explicitly authorized template-issues file.
- Before claiming completion, check the final AI.md checklist and verify the actual behavior; do not infer compliance from names or successful builds.
- Return to the prior PART after following a cross-reference; do not skip the rest of that section.
- At session, task, sync, and commit boundaries, check the on-disk AI.md, IDEA.md, and SPEC.md fingerprints; never rely on a prior copy or wait for the user to announce a spec change.
- Report each discovered issue and fix it unless the spec leaves a genuine blocking decision.

## KEY RULES SUMMARY
- server = cairnbin server binary; client = cairnbin-cli.
- Operator configures the server through files and the CLI.

---
For complete details, see AI.md PART 0, 1, 33
