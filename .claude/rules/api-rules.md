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
- MCP `Origin` checks use the server's explicit own-origin set (never the request `Host` by itself); configured public origins or explicit CORS entries are allowed, while `*` never authorizes an origin.
- Reject MCP notifications (JSON-RPC body without `id`) with `400`, `-32600 Invalid Request`, before routing-header or method validation.
- Every GET route implicitly accepts HEAD with the same status and representation headers but an empty body and no state changes; add HEAD to Allow/CORS method lists. WebSocket upgrade routes are the sole GET exception and return 405 to HEAD.

## KEY RULES SUMMARY
- Every project-defined route must be documented and covered by route-drift checks.
- Outbound calls are server-side and restricted to configured hosts; never fetch request-supplied URLs.
- If no origin resolves, OpenAPI omits `servers` and emits no absolute URL with an empty host.

---
For complete details, see AI.md PART 13, 14, 15
