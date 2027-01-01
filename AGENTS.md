# Project SPEC

Project: cairnbin
Role: Efficient loader for AI.md

⚠️ **THIS FILE IS AUTO-LOADED EVERY CONVERSATION. FOLLOW IT EXACTLY.** ⚠️

## Purpose

- This is a short loader for the most important project rules.
- `AI.md` is the full implementation source of truth and is read-only.
- `IDEA.md` defines product intent and business requirements.
- Read the relevant `AI.md` PART and its references before changing code.
- Do not copy implementation rules into `IDEA.md`.

## Asking Questions

- Continue when the next step is clear from the request or specification.
- Never guess when missing information materially changes behavior, scope, or safety.
- Do not ask permission to continue routine work.
- A question mark means answer the question instead of treating it as a command.
- Ask only for a missing product decision, materially different implementation choice, destructive action, or required checkpoint.

## Before Any Code Change

1. Read the relevant `AI.md` PART and cross-references.
2. Follow `AI.md` over conflicting code or generic conventions.
3. Preserve existing features; when a rule moves a feature, move and keep its behavior.
4. Check the final compliance checklist and add tests for observable requirements.
5. Never leave stubs, TODOs, or commented-out code in committed changes.
6. Before every change, inventory the whole topic across code, tests, docs, config, i18n, templates, examples, workflows, Makefile, checklists, and `.claude/rules/`; read every match, update every place stating the rule, then search again and account for remaining matches.

## Binary Terminology

- **server** = `cairnbin` (main binary, runs as a service)
- **client** = `cairnbin-cli` (companion CLI)

## Key Placeholders

- `{project_name}` = `cairnbin`
- `{project_org}` = `apimgr`
- `{internal_name}` = `cairnbin`
- `{app_name}` = `Cairnbin`

## Critical Rules

- Keep server-side Go templates, mobile-first responsive layouts, and WCAG 2.1 AA.
- Core workflows work without JavaScript.
- Use the shared frontend components and theme tokens; do not add page-specific styling.
- Preserve the homepage contract in `IDEA.md` and its exact markup in `AI.md`.
- Keep all eight locales synchronized; never hardcode user-facing strings.
- Store credentials only in `secrets.yml`; never log or commit secret values.
- Keep operator authentication fail-closed; malformed tokens degrade health without stopping startup.
- Never replace unreadable `secrets.yml`; start degraded without using or regenerating its secrets.
- Compare node and database `spec_version` records independently below reset cutoff `202701010102`; reset stale database tables and wipe owned directories only when their corresponding records are stale. Clear application cache keys before dropping tables, preserve required paths, and leave external configured directories untouched.
- Run Go builds, tests, and linters only in the required Docker toolchain.
- Validate with the project test and lint gates before committing.
- Commit and push through `gitcommit --dir /root/Projects/github/apimgr/cairnbin all` with a fresh `.git/COMMIT_MESS`.

## Where to Find Details

- AI behavior and critical rules: `.claude/rules/ai-rules.md`
- Project structure: `.claude/rules/project-rules.md`
- Configuration: `.claude/rules/config-rules.md`
- Frontend: `.claude/rules/frontend-rules.md`
- API: `.claude/rules/api-rules.md`
- Tests: `.claude/rules/testing-rules.md`
- Full specification: `AI.md` (source of truth)
- Product requirements: `IDEA.md`

## Progress

Keep task progress in `TODO.AI.md` or `PLAN.AI.md`, never in this loader or `AI.md`.
