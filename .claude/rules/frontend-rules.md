# Frontend Rules (PART 16)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER render user-controlled content as executable HTML or Markdown.
- NEVER rely on JavaScript for core workflows; all features must work without it.
- NEVER add JavaScript outside the permitted shared helpers, page-specific files, API-tool files, and IDEA.md project inventory; do not write consent state, load translations, build markup with `innerHTML`, or exceed the 1,500-line `app.js` budget.
- ALWAYS use server-rendered Go templates, mobile-first responsive layouts, semantic HTML, and WCAG 2.1 AA practices.

## CRITICAL - ALWAYS DO
- ALWAYS provide dark, light, and auto themes using the project token system.
- The theme toggle posts to exactly `/server/preferences` with `csrf_token` and `theme`; JavaScript enhancement uses CSRF, credentials, manual redirect handling, and falls back to ordinary form submission on failure.
- Use logical properties for direction-dependent styles; uniform all-side shorthands are allowed. Radius tokens map 2px to `--radius-sm` and 4px to `--radius-base`.
- ALWAYS provide accessible controls, keyboard operation, visible focus, and reduced-motion behavior.
- Keep page content sourced from IDEA.md and translate all user-facing text.
- Literal values such as host names, file names, protocols, config keys, and URLs may remain untranslated only inside `<code>` or an element with `translate="no"`; the accessible-name/key-shape checks skip those elements.
- Preserve existing workflows when a feature moves to another page; do not silently remove it.
- The homepage renders only its IDEA.md data using the exact shared-component markup in AI.md; project capabilities belong on the about page.
- A form prevents duplicate submissions while its POST is in flight; forms still work without JavaScript. Do not add a submit ID or replay token.
- Every named submit button shows its spinner and loading text while pending. The single runtime styling exception is a CSSOM write to `--btn-hold-width`; server-rendered HTML has no inline style attributes or blocks.
- No public-origin fallback may produce an absolute URL with an empty host; ordinary page links fall back to the bare path.
- Shared footer and help-page overlay addresses follow the same explicit `tor.expose` / `i2p.expose` policy as autodiscovery and health; custom footer placeholders must not bypass it.
- Preserve mounted-base-path correctness for links, assets, forms, and the PWA.
- Use `docs-{tool}.js` only for the documented API-tool startup exception; keep templates, tokens, and user-facing behavior aligned with IDEA.md.
- Page and component scripts must use the documented `page-{name}.js` and `component-{name}.js` names, stay under the static JavaScript directory, and load only on pages that need them; they remain progressive enhancements.
- The application display name comes from IDEA.md `app_name` and is the default for `branding.title`; do not substitute the lowercase project slug when a display name is supplied.

## KEY RULES SUMMARY
- Use the CSS architecture and component conventions in PART 16.
- Keep the theme toggle functional without JavaScript; enhancement must preserve the standard form behavior.

---
For complete details, see AI.md PART 16
