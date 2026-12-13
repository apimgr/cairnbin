# Cairnbin AI.md alignment

Work in dependency order: reconcile foundation and project identity first, then
binary/configuration/data/security/server behavior, then UI/API/features, and
finally packaging, CI, documentation, localization, and full verification.
AI.md is read-only and remains the implementation source of truth. Track its
internal contradictions separately in the explicitly requested
`/root/Projects/github/apimgr/TODO.API.md`.

## P0 — Foundation and compliance

- [ ] Walk AI.md PART 0–33 and both appendices against the current repository;
  record concrete code, test, and documentation gaps below by implementation
  area, and track progress so no PART is skipped.
- [ ] Reconcile project identity, license and attribution, required files,
  source layout, naming, runtime paths, and platform support (PARTS 1–4).
- [ ] Align configuration files, defaults, validation, environment variables,
  application modes, server/client binaries, startup, output, and error
  behavior (PARTS 5–9).
- [ ] Align database schema, migrations, pooling, transactions, security,
  secrets, logging, headers, and audit behavior (PARTS 10–11).

## P1 — Server and user-facing product

- [ ] Align server configuration, health/version contracts, API routes,
  OpenAPI/GraphQL/MCP, TLS, discovery, and content negotiation (PARTS 12–15).
- [ ] Align every server-rendered page, shared component, theme, mobile layout,
  accessibility, JavaScript enhancement, and no-JavaScript workflow (PART 16).
- [ ] Align email, notifications, scheduler, GeoIP, metrics, backup/restore,
  self-update, privilege handling, and service lifecycle behavior (PARTS 17–24).
- [ ] Align Makefile, Docker images/compose, provider CI/CD, development and
  test tiers, and ReadTheDocs content/configuration (PARTS 25–29).
- [ ] Align all eight locales and accessibility behavior, Tor/I2P support, and
  every client/CLI/TUI/GUI behavior and reference (PARTS 30–32).
- [ ] Reconcile IDEA.md with shipped product behavior without copying HOW
  details into product intent (PART 33 reference rules).

## P2 — Documentation and final verification

- [ ] Bring README.md, all docs/, route/schema/CLI/config references, embedded
  help, and shipped examples up to date with implemented behavior.
- [ ] Add or update tests for each observable requirement and preserve existing
  tests; run required Docker-only test, build, lint, and workflow gates.
- [ ] Run the complete AI.md final compliance, security, API, SEO, performance,
  Docker, CI/CD, theme, console, i18n, and host-safety checklists.
- [ ] Confirm no project-local temporary/build artifacts remain and remove
  only exact, identified generated artifacts.
- [ ] Create/link the Cairnbin project in ReadTheDocs, enable builds from this
  repository, and verify the published latest documentation URL. The
  configured org-project and project-only URLs currently return 404.
