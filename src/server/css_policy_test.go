package server

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestCSSPolicy enforces PART 16: no !important outside print styles and
// logical properties instead of physical left/right ones (RTL support).
func TestCSSPolicy(t *testing.T) {
	files, err := filepath.Glob("static/css/*.tmpl")
	if err != nil || len(files) == 0 {
		t.Fatalf("no css templates found: %v", err)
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
	components, err := os.ReadFile("static/css/components.css.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	public, err := os.ReadFile("static/css/public.css.tmpl")
	if err != nil {
		t.Fatal(err)
	}
	for _, declaration := range []string{
		".container-sm { max-width: 40rem; }",
		".container-md { max-width: 56rem; }",
		".container-lg { max-width: 72rem; }",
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
