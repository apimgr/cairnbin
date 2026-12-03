# API Rules Rules (PART 13, 14, 15)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER add undocumented native routes or retain obsolete project-owned endpoints.
- ALWAYS match the route inventory in IDEA.md and the template routes in AI.md.
- ALWAYS keep REST, OpenAPI, GraphQL, and route registrations synchronized; generated API specs are not hand-edited.

## CRITICAL - ALWAYS DO
- ALWAYS apply specified content negotiation, status codes, error shapes, CORS, and auth behavior.
- Keep public endpoints public only where specified; enforce ownership/operator token rules on protected actions.
- Use TLS 1.2+ and the documented certificate/Let's Encrypt lifecycle.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| API contract | AI.md template routes plus IDEA.md project routes define the contract. | PART 13, 14, 15 |
| Compatibility | External compatibility protocols follow their published wire formats. | PART 13, 14, 15 |

## QUICK REFERENCE
- Every project-defined route must be documented and covered by route-drift checks.

---
For complete details, see AI.md PART 13, 14, 15
