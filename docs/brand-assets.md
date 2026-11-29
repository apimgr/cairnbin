# Brand assets

## Cairnbin app mark

This application-specific favicon and PWA micro-icon uses a faceted cyan/blue
open-C mark around a paste sheet. The dark navy field is the dominant color;
violet ring details and pale document facets provide contrast. The mark is a
new application asset based on the written CasjaysDev asset standard. It is
not represented as an approved or canonical CasjaysDev emblem trace.

**Asset ID:** `cairnbin-mark`  
**Category:** application favicon and PWA micro-icon  
**Reference:** Casjays Developments Brand Identity & Artwork Generation
Standard v3 (2026-11-29); [Cairnbin source repository](https://github.com/apimgr/cairnbin),
release 1.0.0 at checkout `75d4a98`; application routes and templates in this
repository (`src/server/server.go`, `src/server/pwa_icons.go`, and
`src/server/template/partial/head.tmpl`)  
**Palette:** navy `#030817` / `#080f27`, cyan `#43f4ff`, blue `#168cff` and
`#2143ca`; violet `#8155ff` appears in ring marks and nodes; pale blue/white
forms the paste sheet.  
**Approval:** created at the user's request; visual acceptance is pending.  
**QA:** SVGs parsed and rendered with librsvg 2.62.3. Every PNG was inspected
after optimization with oxipng 9.1.5 at its delivered dimensions. Normal PNGs
retain transparent rounded corners; maskable PNGs are opaque and keep their
art inside the adaptive-icon safe area. SVGs are native vector files with no
images, scripts, fonts, or external resources.

| File | Format | Dimensions | Bytes | Use | QA |
|---|---|---:|---:|---|---|
| `src/server/static/icons/cairnbin-mark.svg` | SVG | 512×512 viewBox | 4,293 | Scalable browser favicon | Pass |
| `src/server/static/icons/favicon-16.png` | PNG RGBA | 16×16 | 839 | Browser favicon | Pass |
| `src/server/static/icons/favicon-32.png` | PNG RGBA | 32×32 | 2,111 | Browser favicon | Pass |
| `src/server/static/icons/favicon-48.png` | PNG RGBA | 48×48 | 3,973 | Browser/legacy icon | Pass |
| `src/server/static/icons/icon-72.png` | PNG RGBA | 72×72 | 7,079 | PWA icon | Pass |
| `src/server/static/icons/icon-96.png` | PNG RGBA | 96×96 | 10,489 | Preferences shortcut | Pass |
| `src/server/static/icons/icon-128.png` | PNG RGBA | 128×128 | 15,311 | PWA icon | Pass |
| `src/server/static/icons/icon-144.png` | PNG RGBA | 144×144 | 18,115 | PWA icon | Pass |
| `src/server/static/icons/icon-152.png` | PNG RGBA | 152×152 | 19,569 | PWA icon | Pass |
| `src/server/static/icons/icon-180.png` | PNG RGBA | 180×180 | 24,357 | Apple touch icon | Pass |
| `src/server/static/icons/icon-192.png` | PNG RGBA | 192×192 | 26,304 | PWA icon | Pass |
| `src/server/static/icons/icon-384.png` | PNG RGBA | 384×384 | 60,900 | PWA icon | Pass |
| `src/server/static/icons/icon-512.png` | PNG RGBA | 512×512 | 83,291 | PWA icon | Pass |
| `src/server/static/icons/cairnbin-mark-maskable.svg` | SVG | 512×512 viewBox | 4,021 | Maskable PWA source | Pass |
| `src/server/static/icons/icon-maskable-192.png` | PNG RGB | 192×192 | 19,605 | Maskable PWA icon | Pass |
| `src/server/static/icons/icon-maskable-512.png` | PNG RGB | 512×512 | 64,387 | Maskable PWA icon | Pass |

The source SVGs and raster variants are served from the embedded static asset
filesystem. `generatePWAIconPNG` reads the checked-in PNG variant for each
registered size; its procedural fallback remains for unlisted sizes.
