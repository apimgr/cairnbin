package server

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/css"
)

type cssPolicyScope struct {
	kind      css.GrammarType
	layer     string
	printMode bool
}

type cssPolicyIssue struct {
	file    string
	line    int
	message string
}

var (
	cssClassName    = regexp.MustCompile(`\.([a-zA-Z_][a-zA-Z0-9_-]*)`)
	cssIDSelector   = regexp.MustCompile(`#([a-zA-Z_][a-zA-Z0-9_-]*)`)
	cssHexColor     = regexp.MustCompile(`(?i)#[0-9a-f]{3,8}(?:\b|$)`)
	cssColorFunc    = regexp.MustCompile(`(?i)\b(?:rgb|rgba|hsl|hsla|oklch|color)\s*\(`)
	cssLengthValue  = regexp.MustCompile(`(?:^|\s)(?:-?\d+(?:\.\d+)?)(?:px|rem|em|vh|vw|%|ms|s)\b`)
	cssTypeSelector = regexp.MustCompile(`(?:^|[\s>+~])([a-zA-Z][a-zA-Z0-9_-]*)(?:$|[\s>+~.#:[\]])`)
)

func TestCSSArchitectureAndTokenPolicy(t *testing.T) {
	files := []string{"common.css", "components.css", "public.css"}
	allowedClasses := cssCatalogClasses(t)
	for _, name := range files {
		raw, err := staticFS.ReadFile("static/css/" + name)
		if err != nil {
			t.Fatalf("read embedded stylesheet %s: %v", name, err)
		}
		source := string(raw)
		if strings.Contains(source, "{{") || strings.Contains(source, "}}") {
			t.Errorf("%s must not contain template actions", name)
		}
		firstLayer := map[string]string{
			"common.css":     "@layer reset, tokens, base, components, pages, utilities;\n",
			"components.css": "@layer components {\n",
			"public.css":     "@layer pages {\n",
		}[name]
		if !strings.HasPrefix(source, firstLayer) {
			t.Errorf("%s must begin with %s", name, strings.TrimSpace(firstLayer))
		}
		issues := inspectCSSPolicy(name, source, allowedClasses)
		for _, issue := range issues {
			t.Errorf("%s:%d: %s", issue.file, issue.line, issue.message)
		}
	}
}

func TestCodeBlockContainsHorizontalOverflow(t *testing.T) {
	raw, err := staticFS.ReadFile("static/css/components.css")
	if err != nil {
		t.Fatalf("read embedded component stylesheet: %v", err)
	}
	match := regexp.MustCompile(`(?s)\.code-block\s*\{([^}]*)\}`).FindSubmatch(raw)
	if match == nil {
		t.Fatal("component stylesheet has no .code-block rule")
	}
	declarations := string(match[1])
	for _, declaration := range []struct {
		property string
		pattern  string
	}{
		{property: "min-width: 0", pattern: `min-width\s*:\s*0\s*;`},
		{property: "max-width: 100%", pattern: `max-width\s*:\s*100%\s*;`},
		{property: "overflow-x: auto", pattern: `overflow-x\s*:\s*auto\s*;`},
		{property: "white-space: nowrap", pattern: `white-space\s*:\s*nowrap\s*;`},
		{property: "-webkit-overflow-scrolling: touch", pattern: `-webkit-overflow-scrolling\s*:\s*touch\s*;`},
	} {
		if !regexp.MustCompile(declaration.pattern).MatchString(declarations) {
			t.Errorf(".code-block must declare %s", declaration.property)
		}
	}
	if !regexp.MustCompile(`(?s)\.code-block\s+pre\s*\{[^}]*white-space\s*:\s*pre\s*;`).Match(raw) {
		t.Error(".code-block pre must preserve source-line boundaries with white-space: pre")
	}
	if !regexp.MustCompile(`(?s)\.code-block\s+\.code-content\s*\{[^}]*width\s*:\s*max-content\s*;[^}]*min-width\s*:\s*100%\s*;`).Match(raw) {
		t.Error("Chroma markup must retain its intrinsic width inside the scrollable code block")
	}
	if !regexp.MustCompile(`(?s)\.code-block\s+code\s*\{[^}]*padding\s*:\s*var\(--space-0\)\s*;[^}]*font-size\s*:\s*inherit\s*;[^}]*line-height\s*:\s*inherit\s*;[^}]*white-space\s*:\s*pre\s*;`).Match(raw) {
		t.Error("highlighted code must reset inline-code padding and inherit the gutter line height")
	}
}

func TestSubmitBusyStateUsesCSSCustomProperty(t *testing.T) {
	js, err := staticFS.ReadFile("static/js/app.js")
	if err != nil {
		t.Fatalf("read embedded app.js: %v", err)
	}
	css, err := staticFS.ReadFile("static/css/components.css")
	if err != nil {
		t.Fatalf("read embedded component stylesheet: %v", err)
	}
	for _, required := range []string{
		"btn.style.setProperty('--btn-hold-width'",
		"btn.style.removeProperty('--btn-hold-width')",
		"btn instanceof HTMLInputElement ? btn.value : btn.textContent",
	} {
		if !strings.Contains(string(js), required) {
			t.Errorf("app.js must contain %q", required)
		}
	}
	if strings.Contains(string(js), "style.minWidth") {
		t.Error("app.js must hold submit button width with the approved CSS custom property")
	}
	if !strings.Contains(string(css), ".btn[aria-busy=\"true\"] {\n  min-width: var(--btn-hold-width, auto);") {
		t.Error("busy button CSS must read --btn-hold-width as min-width")
	}
}

func TestNamedSubmitControlsAreButtons(t *testing.T) {
	inputTag := regexp.MustCompile(`(?is)<input\b[^>]*>`)
	typeAttr := regexp.MustCompile(`(?i)\btype\s*=\s*["']?submit(?:["']|\s|>)`)
	nameAttr := regexp.MustCompile(`(?i)\bname\s*=`)
	err := fs.WalkDir(templatesFS, "template", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		source, err := templatesFS.ReadFile(path)
		if err != nil {
			return err
		}
		for _, tag := range inputTag.FindAll(source, -1) {
			if typeAttr.Match(tag) && nameAttr.Match(tag) {
				t.Errorf("%s has a named input submit control; use a button so loading text does not alter its submitted value", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded templates: %v", err)
	}
}

func TestTextCenterSetsClusterJustification(t *testing.T) {
	common, err := staticFS.ReadFile("static/css/common.css")
	if err != nil {
		t.Fatalf("read embedded common stylesheet: %v", err)
	}
	components, err := staticFS.ReadFile("static/css/components.css")
	if err != nil {
		t.Fatalf("read embedded component stylesheet: %v", err)
	}
	if !strings.Contains(string(common), `.text-center { text-align: center; --cluster-justify: center; }`) {
		t.Error(".text-center must set text alignment and cluster justification")
	}
	if !strings.Contains(string(components), `justify-content: var(--cluster-justify, flex-start);`) {
		t.Error(".cluster must read --cluster-justify")
	}
	if strings.Contains(string(components), ":where(.page-header.text-center) > .cluster") {
		t.Error("centering must come from .text-center, not a page-specific selector")
	}
}

func TestTemplateClassesHaveStylesOrAreHooks(t *testing.T) {
	classAttr := regexp.MustCompile(`\bclass\s*=\s*"([^"]*)"`)
	goAction := regexp.MustCompile(`\{\{.*?\}\}`)
	styles := strings.Builder{}
	for _, name := range []string{"common.css", "components.css", "public.css"} {
		raw, err := staticFS.ReadFile("static/css/" + name)
		if err != nil {
			t.Fatalf("read embedded stylesheet %s: %v", name, err)
		}
		styles.WriteString(string(raw))
	}
	styled := make(map[string]bool)
	for _, match := range cssClassName.FindAllStringSubmatch(styles.String(), -1) {
		styled[match[1]] = true
	}

	err := fs.WalkDir(templatesFS, "template", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".tmpl") {
			return nil
		}
		raw, err := templatesFS.ReadFile(path)
		if err != nil {
			return err
		}
		templateSource := goAction.ReplaceAllString(string(raw), " ")
		for _, attr := range classAttr.FindAllStringSubmatch(templateSource, -1) {
			classes := strings.Fields(attr[1])
			classes = slices.DeleteFunc(classes, func(className string) bool {
				return strings.HasSuffix(className, "-") || className == "g-recaptcha" || className == "h-captcha"
			})
			hasStyle := false
			for _, className := range classes {
				if styled[className] {
					hasStyle = true
					break
				}
			}
			if hasStyle {
				continue
			}
			for _, className := range classes {
				if className != "" && !styled[className] {
					t.Errorf("%s: class %q has no stylesheet rule and is not paired with a styled class", path, className)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embedded templates: %v", err)
	}
}

func inspectCSSPolicy(name, source string, allowedClasses map[string]bool) []cssPolicyIssue {
	var issues []cssPolicyIssue
	add := func(offset int, message string) {
		line := 1 + strings.Count(source[:min(offset, len(source))], "\n")
		issues = append(issues, cssPolicyIssue{file: name, line: line, message: message})
	}
	if name == "common.css" && !strings.HasPrefix(source, "@layer reset, tokens, base, components, pages, utilities;\n") {
		add(0, "common.css must begin with the single cascade layer-order statement")
	}
	if name == "common.css" && strings.Count(source, "@layer reset, tokens, base, components, pages, utilities;") != 1 {
		add(0, "common.css must declare cascade layer order exactly once")
	}
	input := parse.NewInput(bytes.NewBufferString(source))
	parser := css.NewParser(input, false)
	var scopes []cssPolicyScope
	for {
		grammar, _, data := parser.Next()
		offset := parser.Offset()
		if grammar == css.ErrorGrammar {
			if err := parser.Err(); err != io.EOF {
				add(offset, "stylesheet parse failed: "+err.Error())
			}
			break
		}
		switch grammar {
		case css.BeginAtRuleGrammar:
			atName := strings.ToLower(strings.TrimSpace(string(data)))
			value := cssParserValues(parser.Values())
			layer := ""
			if strings.HasPrefix(atName, "@layer") {
				layer = strings.TrimSpace(strings.TrimPrefix(atName, "@layer"))
				if layer == "" {
					layer = strings.TrimSpace(value)
				}
			}
			scopes = append(scopes, cssPolicyScope{
				kind:      grammar,
				layer:     layer,
				printMode: strings.Contains(atName+" "+value, "print") || strings.Contains(atName+" "+value, "prefers-reduced-motion"),
			})
		case css.EndAtRuleGrammar, css.EndRulesetGrammar:
			if len(scopes) > 0 {
				scopes = scopes[:len(scopes)-1]
			}
		case css.BeginRulesetGrammar:
			selector := string(data) + cssParserValues(parser.Values())
			layer := cssActiveLayer(scopes)
			if layer == "" {
				add(offset, "rule is outside a cascade layer")
			} else if !cssLayerAllowed(name, layer) {
				add(offset, "rule belongs in the "+cssExpectedLayer(name)+" layer, not "+layer)
			}
			checkCSSSelector(name, selector, offset, allowedClasses, add)
			scopes = append(scopes, cssPolicyScope{kind: grammar})
		case css.DeclarationGrammar, css.CustomPropertyGrammar:
			property := strings.ToLower(strings.TrimSpace(string(data)))
			value := cssParserValues(parser.Values())
			layer := cssActiveLayer(scopes)
			if strings.Contains(strings.ToLower(value), "!important") && !cssImportantAllowed(scopes) {
				add(offset, "!important is permitted only inside print or reduced-motion utilities")
			}
			if property == "" || layer == "tokens" {
				continue
			}
			checkCSSDeclaration(property, value, layer, offset, add)
		}
	}
	return issues
}

func cssParserValues(values []css.Token) string {
	var result strings.Builder
	for _, value := range values {
		result.Write(value.Data)
	}
	return result.String()
}

func cssActiveLayer(scopes []cssPolicyScope) string {
	for index := len(scopes) - 1; index >= 0; index-- {
		if scopes[index].layer != "" {
			return scopes[index].layer
		}
	}
	return ""
}

func cssImportantAllowed(scopes []cssPolicyScope) bool {
	for _, scope := range scopes {
		if scope.printMode {
			return true
		}
	}
	return false
}

func cssExpectedLayer(file string) string {
	switch file {
	case "common.css":
		return "reset, tokens, base or utilities"
	case "components.css":
		return "components"
	default:
		return "pages"
	}
}

func cssLayerAllowed(file, layer string) bool {
	switch file {
	case "common.css":
		return layer == "reset" || layer == "tokens" || layer == "base" || layer == "utilities"
	case "components.css":
		return layer == "components"
	case "public.css":
		return layer == "pages"
	default:
		return false
	}
}

func checkCSSSelector(file, selector string, offset int, allowedClasses map[string]bool, add func(int, string)) {
	if cssIDSelector.MatchString(selector) {
		add(offset, "ID selectors are forbidden in project stylesheets")
	}
	for _, match := range cssClassName.FindAllStringSubmatch(selector, -1) {
		name := match[1]
		if !allowedClasses[name] && !strings.HasPrefix(name, "theme-") && !strings.HasPrefix(name, "page-") {
			add(offset, "class ."+name+" is not in the AI.md/IDEA.md component or utility catalog")
		}
	}
	if file != "components.css" {
		return
	}
	for _, part := range splitCSSSelectorList(selector) {
		ids, classes, elements := cssSelectorSpecificity(part)
		if ids > 0 || classes > 4 || elements > 1 {
			add(offset, "component selector exceeds specificity (0,4,1): "+strings.TrimSpace(part))
		}
		if subject := cssDescendantElement(part); subject != "" && !cssOwnElementSelector(part, subject) && !cssAIDocumentedDescendant(part) {
			add(offset, "component descendant selector targets a bare element under a foreign component: "+strings.TrimSpace(part))
		}
	}
}

func cssAIDocumentedDescendant(selector string) bool {
	selector = strings.TrimSpace(selector)
	switch selector {
	case ".stats-grid dd":
		return true
	case ".feature-enabled:has(.code-block)", ".feature-disabled:has(.code-block)":
		return true
	default:
		return false
	}
}

func splitCSSSelectorList(selector string) []string {
	var parts []string
	start, depth := 0, 0
	for index, character := range selector {
		switch character {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, selector[start:index])
				start = index + 1
			}
		}
	}
	return append(parts, selector[start:])
}

func cssSelectorSpecificity(selector string) (ids, classes, elements int) {
	selector = regexp.MustCompile(`:where\([^)]*\)`).ReplaceAllString(selector, "")
	ids = len(cssIDSelector.FindAllString(selector, -1))
	classes = len(cssClassName.FindAllString(selector, -1)) + strings.Count(selector, "[")
	for _, pseudo := range regexp.MustCompile(`:{1,2}[a-zA-Z_-][a-zA-Z0-9_-]*`).FindAllString(selector, -1) {
		if strings.HasPrefix(pseudo, "::") {
			elements++
		} else {
			classes++
		}
	}
	clean := cssClassName.ReplaceAllString(selector, " ")
	clean = cssIDSelector.ReplaceAllString(clean, " ")
	clean = regexp.MustCompile(`\[[^]]*\]|:{1,2}[a-zA-Z_-][a-zA-Z0-9_-]*(?:\([^)]*\))?`).ReplaceAllString(clean, " ")
	for _, match := range cssTypeSelector.FindAllStringSubmatch(clean, -1) {
		if match[1] != "from" && match[1] != "to" {
			elements++
		}
	}
	return ids, classes, elements
}

func cssDescendantElement(selector string) string {
	clean := regexp.MustCompile(`\[[^]]*\]|:{1,2}[a-zA-Z_-][a-zA-Z0-9_-]*(?:\([^)]*\))?`).ReplaceAllString(selector, " ")
	match := regexp.MustCompile(`[[:space:]>+~]([a-zA-Z][a-zA-Z0-9_-]*)$`).FindStringSubmatch(strings.TrimSpace(clean))
	if match == nil {
		return ""
	}
	return strings.ToLower(match[1])
}

func cssOwnElementSelector(selector, element string) bool {
	allowed := element == "dt" || element == "dd" || element == "th" || element == "td" || element == "pre" || element == "code" || element == "input" || element == "label" || ((element == "p" || element == "a") && strings.TrimSpace(selector) == ".site-footer "+element)
	if !allowed {
		return false
	}
	return regexp.MustCompile(`^\.(?:info-list|data-table|toggle|code-block|site-footer)\s+` + regexp.QuoteMeta(element) + `$`).MatchString(strings.TrimSpace(selector))
}

func checkCSSDeclaration(property, value, layer string, offset int, add func(int, string)) {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	uniformShorthand := cssUniformDirectionShorthand(property, value)
	physicalProperty := regexp.MustCompile(`^(?:margin|padding|border)-(?:left|right)(?:-|$)|^(?:left|right)$`).MatchString(property)
	physicalShorthand := (property == "margin" || property == "padding" || property == "border-radius") && !uniformShorthand
	if physicalProperty || physicalShorthand || ((property == "text-align" || property == "float" || property == "clear") && regexp.MustCompile(`\b(?:left|right)\b`).MatchString(lower)) {
		add(offset, "physical direction property must use its logical equivalent: "+property)
	}
	if cssHexColor.MatchString(value) || cssColorFunc.MatchString(value) || cssNamedColor(value) {
		add(offset, "literal color must use a CSS color token: "+property)
	}
	if layer != "reset" && layer != "tokens" && (property == "font-size" || property == "margin" || strings.HasPrefix(property, "margin-") || property == "padding" || strings.HasPrefix(property, "padding-") || property == "gap" || property == "row-gap" || property == "column-gap" || property == "border-radius" || strings.HasPrefix(property, "border-") && strings.HasSuffix(property, "-radius")) {
		unbound := regexp.MustCompile(`var\([^)]*\)`).ReplaceAllString(value, " ")
		if uniformShorthand {
			unbound = regexp.MustCompile(`(?:^|\s)0(?:\s|$)`).ReplaceAllString(unbound, " ")
		}
		if cssLengthValue.MatchString(unbound) || regexp.MustCompile(`(?:^|\s)0(?:\s|$)`).MatchString(unbound) {
			add(offset, "literal size or spacing value must use a design token: "+property)
		}
	}
	if property == "animation" || property == "animation-duration" || property == "transition" || property == "transition-duration" {
		if !strings.Contains(lower, "var(") && cssLengthValue.MatchString(value) {
			add(offset, "literal duration must use a duration token: "+property)
		}
	}
}

func TestCSSUniformDirectionShorthands(t *testing.T) {
	cases := []struct {
		property string
		value    string
		layer    string
		want     string
	}{
		{"margin", "0", "components", ""},
		{"padding", "var(--space-4)", "components", ""},
		{"margin", "var(--space-2) var(--space-2)", "components", ""},
		{"border-radius", "var(--radius-sm)", "components", ""},
		{"margin", "var(--space-2) var(--space-4)", "components", ""},
		{"padding", "var(--space-2) var(--space-4) calc(var(--space-6) + env(safe-area-inset-bottom))", "components", ""},
		{"padding", "var(--space-1) var(--space-2) var(--space-3) var(--space-4)", "components", "physical direction property"},
		{"border-radius", "var(--radius-sm) var(--radius-base)", "components", "physical direction property"},
		{"margin", "1px", "components", "literal size or spacing value"},
		{"margin", "1px", "tokens", ""},
	}
	for _, tc := range cases {
		t.Run(tc.property+"/"+tc.value, func(t *testing.T) {
			var issues []string
			checkCSSDeclaration(tc.property, tc.value, tc.layer, 0, func(_ int, issue string) {
				issues = append(issues, issue)
			})
			if tc.want == "" && len(issues) != 0 {
				t.Fatalf("unexpected CSS policy issues: %v", issues)
			}
			if tc.want != "" && (len(issues) != 1 || !strings.Contains(issues[0], tc.want)) {
				t.Fatalf("CSS policy issues = %v, want one containing %q", issues, tc.want)
			}
		})
	}
}

func cssUniformDirectionShorthand(property, value string) bool {
	if property != "margin" && property != "padding" && property != "border-radius" {
		return false
	}
	if property == "margin" || property == "padding" {
		values := cssTopLevelValues(value)
		return len(values) > 0 && len(values) <= 3 || len(values) == 4 && values[1] == values[3]
	}
	parts := []string{value}
	if property == "border-radius" {
		parts = strings.Split(value, "/")
		if len(parts) > 2 {
			return false
		}
	}
	for _, part := range parts {
		values := strings.Fields(part)
		if len(values) == 0 {
			return false
		}
		for _, value := range values[1:] {
			if value != values[0] {
				return false
			}
		}
	}
	return true
}

func cssTopLevelValues(value string) []string {
	var values []string
	start, depth := -1, 0
	for index, char := range value {
		switch char {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ' ', '\t', '\n', '\r':
			if depth == 0 && start >= 0 {
				values = append(values, value[start:index])
				start = -1
			}
		default:
			if start < 0 {
				start = index
			}
		}
	}
	if start >= 0 {
		values = append(values, value[start:])
	}
	return values
}

func cssNamedColor(value string) bool {
	return regexp.MustCompile(`(?i)^\s*(?:black|white|red|green|blue|gray|grey|orange|purple|yellow|pink|transparent)\s*$`).MatchString(value)
}

func cssCatalogClasses(t *testing.T) map[string]bool {
	t.Helper()
	ai, err := os.ReadFile(filepath.Join("..", "..", "AI.md"))
	if err != nil {
		t.Fatalf("read AI.md CSS catalog: %v", err)
	}
	start := strings.LastIndex(string(ai), "### Layout primitives")
	if start < 0 {
		t.Fatal("AI.md is missing its CSS Layout primitives catalog")
	}
	section := string(ai[start:])
	if end := strings.Index(section, "**Exempt from the class, token and lint rules"); end >= 0 {
		section = section[:end]
	}
	classes := make(map[string]bool)
	for _, match := range cssClassName.FindAllStringSubmatch(section, -1) {
		classes[match[1]] = true
	}
	aiText := string(ai)
	for _, heading := range []string{
		"### Long Strings (IPv6, Tor, Tokens, Hashes)",
		"### Icons and SVG (every SVG has a size)",
	} {
		start := strings.LastIndex(aiText, heading)
		if start < 0 {
			continue
		}
		part := aiText[start+len(heading):]
		if end := strings.Index(part, "\n### "); end >= 0 {
			part = part[:end]
		}
		for _, match := range cssClassName.FindAllStringSubmatch(part, -1) {
			classes[match[1]] = true
		}
	}
	for _, name := range []string{"no-print", "print-include", "print-only"} {
		classes[name] = true
	}
	classes["status-icon"] = true
	classes["page-title"] = true
	for base, variants := range map[string][]string{
		"btn":         {"primary", "secondary", "danger", "ghost", "icon"},
		"badge":       {"ok", "warning", "error", "info", "neutral", "production", "development", "debug"},
		"alert":       {"info", "success", "warning", "error"},
		"toast":       {"success", "info", "warning", "error"},
		"site-banner": {"info", "warning", "error", "success"},
	} {
		for _, variant := range variants {
			classes[base+"-"+variant] = true
		}
	}
	for base, sizes := range map[string][]string{
		"btn":        {"sm", "lg", "xl"},
		"input":      {"sm", "lg"},
		"toggle":     {"sm", "lg"},
		"tile":       {"sm", "lg", "xl"},
		"badge":      {"sm", "lg"},
		"data-table": {"sm"},
		"icon":       {"sm", "lg", "xl", "hero"},
	} {
		for _, size := range sizes {
			classes[base+"-"+size] = true
		}
	}
	classes["btn--block"] = true
	classes["form-group--error"] = true
	classes["form-group--success"] = true
	for _, index := range []int{0, 1, 2, 3, 4, 6, 8} {
		classes["mt-"+string(rune('0'+index))] = true
		classes["mb-"+string(rune('0'+index))] = true
	}
	for _, index := range []int{1, 2, 3, 4, 6} {
		classes["gap-"+string(rune('0'+index))] = true
	}
	idea, err := os.ReadFile(filepath.Join("..", "..", "IDEA.md"))
	if err != nil {
		t.Fatalf("read IDEA.md project component catalog: %v", err)
	}
	if section := sectionAfterHeading(string(idea), "### UI components"); section != "" {
		for _, match := range cssClassName.FindAllStringSubmatch(section, -1) {
			classes[match[1]] = true
		}
	}
	return classes
}

func sectionAfterHeading(document, heading string) string {
	start := strings.Index(document, heading)
	if start < 0 {
		return ""
	}
	section := document[start+len(heading):]
	if end := strings.Index(section, "\n### "); end >= 0 {
		section = section[:end]
	}
	return section
}

// TestCSSPolicy enforces PART 16: no !important outside print styles and
// logical properties instead of physical left/right ones (RTL support).
func TestCSSPolicy(t *testing.T) {
	files, err := filepath.Glob("static/css/*.css")
	if err != nil || len(files) == 0 {
		t.Fatalf("no project stylesheets found: %v", err)
	}
	physical := regexp.MustCompile(`^\s*(margin|padding|border)-(left|right)\s*:|^\s*(left|right)\s*:|text-align:\s*(left|right)`)
	minimumWidth := regexp.MustCompile(`^@media \(min-width: ([0-9]+)px\) \{$`)
	breakpointNames := map[string]string{"640": "sm", "768": "md", "1024": "lg", "1280": "xl"}
	breakpointRanks := map[string]int{"640": 1, "768": 2, "1024": 3, "1280": 4}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		inPrint := false
		lastBreakpointRank := 0
		lines := strings.Split(string(raw), "\n")
		for i, line := range lines {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "@media (min-width:") {
				match := minimumWidth.FindStringSubmatch(trimmed)
				if match == nil {
					t.Errorf("%s:%d: use a named minimum-width breakpoint in px", f, i+1)
				} else if name, ok := breakpointNames[match[1]]; !ok {
					t.Errorf("%s:%d: unsupported viewport breakpoint %spx", f, i+1, match[1])
				} else {
					if i == 0 || strings.TrimSpace(lines[i-1]) != "/* "+name+" */" {
						t.Errorf("%s:%d: add /* %s */ immediately above the breakpoint", f, i+1, name)
					}
					rank := breakpointRanks[match[1]]
					if rank < lastBreakpointRank {
						t.Errorf("%s:%d: viewport breakpoints must be ordered sm, md, lg, xl", f, i+1)
					}
					lastBreakpointRank = rank
				}
			}
			if strings.Contains(line, "@media print") {
				inPrint = true
			}
			if strings.Contains(line, "!important") && !inPrint && !strings.Contains(line, "/*") {
				t.Errorf("%s:%d: !important outside print styles", f, i+1)
			}
			if physical.MatchString(line) && !strings.Contains(line, "left: 50%") {
				t.Errorf("%s:%d: physical property, use a logical one: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}

func TestPageShellContainerWidthsUseSharedTokens(t *testing.T) {
	components, err := os.ReadFile("static/css/components.css")
	if err != nil {
		t.Fatal(err)
	}
	public, err := os.ReadFile("static/css/public.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, declaration := range []string{
		".container-sm { max-width: var(--container-sm); }",
		".container-md { max-width: var(--container-md); }",
		".container-lg { max-width: var(--container-lg); }",
	} {
		if !strings.Contains(string(components), declaration) {
			t.Errorf("shared container stylesheet is missing %q", declaration)
		}
	}
	for _, class := range []string{".container-sm", ".container-md", ".container-lg"} {
		if regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(class) + `\s*\{`).Match(public) {
			t.Errorf("public stylesheet overrides shared width modifier %s", class)
		}
	}
}
