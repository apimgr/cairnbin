# Frontend Rules Rules (PART 16)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- NEVER render user-controlled content as executable HTML or Markdown.
- NEVER rely on JavaScript for core workflows; all features must work without it.
- ALWAYS use server-rendered Go templates, mobile-first responsive layouts, semantic HTML, and WCAG 2.1 AA practices.

## CRITICAL - ALWAYS DO
- ALWAYS provide dark, light, and auto themes using the project token system.
- ALWAYS provide accessible controls, keyboard operation, visible focus, and reduced-motion behavior.
- Keep page content sourced from IDEA.md and translate all user-facing text.
- Preserve mounted-base-path correctness for links, assets, forms, and the PWA.

## KEY DECISIONS (pre-answered)
| Question | Answer | Spec Reference |
|----------|--------|----------------|
| Rendering | Server-side Go templates; JavaScript is progressive enhancement. | PART 16 |
| Themes | Dark, light, and auto are required project-wide. | PART 16 |

## QUICK REFERENCE
- Use the CSS architecture and component conventions in PART 16.

---
For complete details, see AI.md PART 16
