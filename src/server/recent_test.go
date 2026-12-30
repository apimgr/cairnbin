package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestRecentPageFilterAndResultsHeaderLayout(t *testing.T) {
	s := newRecentTestServer(t)
	r := httptest.NewRequest(http.MethodGet, "/recent?search=notes&type=text&sort=name&order=asc&limit=50", nil)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	s.handleRecent(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("recent page status = %d, want 200: %s", w.Code, w.Body.String())
	}

	doc, err := html.Parse(strings.NewReader(w.Body.String()))
	if err != nil {
		t.Fatalf("parse recent page: %v", err)
	}
	forms := nodesByClass(doc, "search-form")
	if len(forms) != 1 || attr(forms[0], "id") != "recent-filters" || attr(forms[0], "method") != "get" {
		t.Fatalf("recent filters must be one GET search form, got %d forms", len(forms))
	}

	details := nodesByClass(doc, "filter-bar-toggle")
	if len(details) != 1 {
		t.Fatalf("recent page has %d mobile filter disclosures, want 1", len(details))
	}
	var contains func(root, target *html.Node) bool
	contains = func(root, target *html.Node) bool {
		if root == nil || target == nil {
			return false
		}
		if root == target {
			return true
		}
		for child := root.FirstChild; child != nil; child = child.NextSibling {
			if contains(child, target) {
				return true
			}
		}
		return false
	}
	if !contains(details[0], nodeByID(doc, "recent-type")) {
		t.Fatal("the type filter must remain inside the mobile filter disclosure")
	}
	for _, id := range []string{"recent-sort", "recent-order", "recent-limit"} {
		control := nodeByID(doc, id)
		if control == nil {
			t.Fatalf("results header is missing #%s", id)
		}
		if !hasHTMLAttribute(control, "form", "recent-filters") {
			t.Errorf("#%s is not associated with the GET filter form", id)
		}
		if contains(details[0], control) {
			t.Errorf("#%s must be in the results header, outside the mobile filter disclosure", id)
		}
	}

	statuses := make([]*html.Node, 0, 1)
	var findStatus func(*html.Node)
	findStatus = func(node *html.Node) {
		if node.Type == html.ElementNode && hasHTMLAttribute(node, "role", "status") {
			statuses = append(statuses, node)
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			findStatus(child)
		}
	}
	findStatus(doc)
	actions := nodesByClass(doc, "panel-actions")
	statusSharesHeader := false
	if len(actions) == 1 {
		for _, status := range statuses {
			if contains(status.Parent, actions[0]) {
				statusSharesHeader = true
				break
			}
		}
	}
	if !statusSharesHeader {
		t.Fatal("the results count and sort/page-size controls must share one results header")
	}
	for _, id := range []string{"recent-sort", "recent-order", "recent-limit"} {
		if !contains(actions[0], nodeByID(doc, id)) {
			t.Errorf("#%s is not inside the aligned results-header controls", id)
		}
	}
}

func TestSharedFilterToolbarUsesMediumBreakpointAndResultsHeaderAlignment(t *testing.T) {
	css, err := os.ReadFile("static/css/components.css")
	if err != nil {
		t.Fatalf("read shared component styles: %v", err)
	}
	source := string(css)
	mdStart := strings.Index(source, "@media (min-width: 768px) {")
	lgStart := strings.Index(source, "@media (min-width: 1024px) {")
	if mdStart < 0 || lgStart <= mdStart {
		t.Fatal("shared component styles must define ordered medium and large breakpoints")
	}
	md := source[mdStart:lgStart]
	for _, rule := range []string{
		".filter-bar-toggle { display: contents; }",
		".filter-bar-toggle > .btn { display: none; }",
		".filter-bar { display: flex; flex-wrap: wrap; }",
	} {
		if !strings.Contains(md, rule) {
			t.Errorf("medium breakpoint is missing shared filter toolbar rule %q", rule)
		}
	}
	if !strings.Contains(source, ".panel-actions { display: flex; align-items: center; gap: var(--space-2); margin-inline-start: auto; }") {
		t.Error("shared panel-actions primitive must align results-header controls to the end side")
	}
}

func TestRecentPageLinks(t *testing.T) {
	tests := []struct {
		name       string
		current    int
		pages      int
		wantNumber []int
		wantGaps   int
	}{
		{name: "single page", current: 1, pages: 1, wantNumber: []int{1}},
		{name: "short range", current: 3, pages: 5, wantNumber: []int{1, 2, 3, 4, 5}},
		{name: "middle window", current: 10, pages: 20, wantNumber: []int{1, 8, 9, 10, 11, 12, 20}, wantGaps: 2},
		{name: "start window", current: 1, pages: 20, wantNumber: []int{1, 2, 3, 4, 5, 6, 20}, wantGaps: 1},
		{name: "end window", current: 20, pages: 20, wantNumber: []int{1, 15, 16, 17, 18, 19, 20}, wantGaps: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			links := recentPageLinks(test.current, test.pages)
			var numbers []int
			gaps := 0
			currentFound := false
			for _, link := range links {
				if link.Ellipsis {
					gaps++
					continue
				}
				numbers = append(numbers, link.Number)
				if link.Number == test.current {
					currentFound = link.Current
				}
			}
			if len(numbers) > 7 {
				t.Errorf("page number links = %v, want at most 7", numbers)
			}
			if len(numbers) != len(test.wantNumber) {
				t.Fatalf("page number links = %v, want %v", numbers, test.wantNumber)
			}
			for index, number := range numbers {
				if number != test.wantNumber[index] {
					t.Errorf("page number links = %v, want %v", numbers, test.wantNumber)
					break
				}
			}
			if gaps != test.wantGaps {
				t.Errorf("page gaps = %d, want %d", gaps, test.wantGaps)
			}
			if !currentFound {
				t.Errorf("current page %d is not marked current", test.current)
			}
		})
	}
}
