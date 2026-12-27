# API Rules (PART 13, 14, 15)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER add undocumented native routes or retain obsolete project-owned endpoints.
- ALWAYS keep REST, OpenAPI, GraphQL, and route registrations synchronized; generated API specs are not hand-edited.

## CRITICAL - ALWAYS DO
- Return the request ID in `X-Request-ID` only; JSON error envelopes never contain a request-ID field, and log entries carry the same ID.
- ALWAYS keep project API routes in IDEA.md `### API routes` and project page/form actions in `### Page routes`; one method/path belongs in exactly one inventory.
- ALWAYS match both IDEA.md route inventories with the template routes in AI.md and the registered handlers.
- Build an IDEA.md-only route only when IDEA.md supplies its full contract (method/path, auth, fields/limits, response/status, persistence, failure behavior, and audit event); otherwise omit it and record the missing contract in TODO.AI.md.
- Parse the methoded AI.md route tables by their column headers; do not infer routes from prose or methodless tables.
- ALWAYS apply specified content negotiation, status codes, error shapes, CORS, and auth behavior.
- Treat a methoded AI.md table as the route inventory only when its path and method columns match the declared format; prose and methodless overview tables never create routes.
- Keep public endpoints public only where specified; enforce ownership/operator token rules on protected actions.
- Use TLS 1.2+ and the documented certificate/Let's Encrypt lifecycle.
- MCP `Origin` checks use the server's explicit own-origin set (never the request `Host` by itself); configured public origins or explicit CORS entries are allowed, while `*` never authorizes an origin.
- Validate Origin, bearer authentication, and protocol version before rejecting MCP notifications (JSON-RPC body without `id`) with `400`, `-32600 Invalid Request`; notifications skip routing-header and method validation.
- Every GET route implicitly accepts HEAD with the same status and representation headers but an empty body and no state changes; add HEAD to Allow/CORS method lists. WebSocket upgrade routes are the sole GET exception and return 405 to HEAD.

## KEY RULES SUMMARY
- Every project-defined route must be documented and covered by route-drift checks.
- Outbound calls are server-side and restricted to configured hosts; never fetch request-supplied URLs.
- If no origin resolves, OpenAPI omits `servers` and emits no absolute URL with an empty host.
- Keep health timestamps in UTC at whole-second precision, and format uptime in whole seconds without rounding.

---
For complete details, see AI.md PART 13, 14, 15
