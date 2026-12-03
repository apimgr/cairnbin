# AI Rules Rules (PART 0, 1)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER modify AI.md; it is the read-only implementation source of truth.
- NEVER guess, skip a required step, add unspecified features, or leave stubs/TODOs.
- NEVER run Go build, test, or run commands on the host; use the Docker toolchain through Makefile targets.

## CRITICAL - ALWAYS DO
- ALWAYS read the relevant PART and its cross-references before changing code.
- ALWAYS follow AI.md over conflicting code, generic conventions, or IDEA.md.
- ALWAYS keep implementation, IDEA.md, README, docs, API specs, and CLI help in sync.
- Return to the prior PART after following a cross-reference; do not skip the rest of that section.
- Report each discovered issue and fix it unless the spec leaves a genuine blocking decision.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Source of truth | AI.md PARTS 0–32 define implementation; PART 33 is reference-only. | PART 0, 1 |
| Cross-reference | Follow references and return to the section in progress. | PART 0, 1 |

## QUICK REFERENCE
- server = cairnbin server binary; client = cairnbin-cli.
- Operator configures the server through files and the CLI.

---
For complete details, see AI.md PART 0, 1
