# API Rules (PART 13, 14, 15)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER add undocumented native routes or retain obsolete project-owned endpoints.
- ALWAYS keep REST, OpenAPI, GraphQL, and route registrations synchronized; generated API specs are not hand-edited.

## CRITICAL - ALWAYS DO
- ALWAYS match the route inventory in IDEA.md and the template routes in AI.md.
- Parse the methoded AI.md route tables by their column headers; do not infer routes from prose or methodless tables.
- ALWAYS apply specified content negotiation, status codes, error shapes, CORS, and auth behavior.
- Keep public endpoints public only where specified; enforce ownership/operator token rules on protected actions.
- Use TLS 1.2+ and the documented certificate/Let's Encrypt lifecycle.

## KEY RULES SUMMARY
- Every project-defined route must be documented and covered by route-drift checks.
- Outbound calls are server-side and restricted to configured hosts; never fetch request-supplied URLs.

---
For complete details, see AI.md PART 13, 14, 15
