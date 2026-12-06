# Frontend Rules (PART 16)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER render user-controlled content as executable HTML or Markdown.
- NEVER rely on JavaScript for core workflows; all features must work without it.
- ALWAYS use server-rendered Go templates, mobile-first responsive layouts, semantic HTML, and WCAG 2.1 AA practices.

## CRITICAL - ALWAYS DO
- ALWAYS provide dark, light, and auto themes using the project token system.
- The theme toggle posts to exactly `/server/preferences` with `csrf_token` and `theme`; JavaScript enhancement uses CSRF, credentials, manual redirect handling, and falls back to ordinary form submission on failure.
- Use logical properties for direction-dependent styles; uniform all-side shorthands are allowed. Radius tokens map 2px to `--radius-sm` and 4px to `--radius-base`.
- ALWAYS provide accessible controls, keyboard operation, visible focus, and reduced-motion behavior.
- Keep page content sourced from IDEA.md and translate all user-facing text.
- Preserve existing workflows when a feature moves to another page; do not silently remove it.
- The homepage renders only its IDEA.md data using the exact shared-component markup in AI.md; project capabilities belong on the about page.
- The frontend locks a form while its POST is in flight. The server coalesces identical concurrent POSTs for the same session or owner cookie (or anonymous client IP), method, path and body, replays the same response, then forgets the completed key after five seconds; no hidden replay token is used.
- Every submit button shows its busy state without becoming disabled, and forms still work without JavaScript.
- Preserve mounted-base-path correctness for links, assets, forms, and the PWA.

## KEY RULES SUMMARY
- Use the CSS architecture and component conventions in PART 16.
- Keep the theme toggle functional without JavaScript; enhancement must preserve the standard form behavior.

---
For complete details, see AI.md PART 16
