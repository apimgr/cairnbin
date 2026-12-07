package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/apimgr/cairnbin/src/config"
	"github.com/go-chi/chi/v5"
)

type contractOperation struct {
	method string
	path   string
}

type contractPattern struct {
	method string
	path   string
}

func TestAPIRouteContract(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	aiDocument := readRouteContractFile(t, filepath.Join(projectRoot, "AI.md"))
	ideaDocument := readRouteContractFile(t, filepath.Join(projectRoot, "IDEA.md"))
	apiVersion := config.DefaultConfig().Server.APIVersion

	templatePatterns, err := parseTemplateAPIContract(aiDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	projectOperations, err := parseProjectAPIContract(ideaDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	if len(projectOperations) == 0 {
		t.Fatal("IDEA.md ### API routes contains no HTTP operations")
	}

	cfg := config.DefaultConfig()
	server := New(&stubDB{}, cfg, nil, "test", "test", "test", t.TempDir(), t.TempDir())
	registeredOperations := collectRegisteredAPIContract(t, server.router, templatePatterns, projectOperations, apiVersion)
	specOperations := collectOpenAPIContract(t, server, templatePatterns, projectOperations, apiVersion)

	for _, operation := range projectOperations {
		if !containsOperation(registeredOperations, operation) {
			t.Errorf("IDEA.md documents %s %s, but the router does not register it", operation.method, operation.path)
		}
		if requiresOpenAPIDocumentation(operation) && !containsOperation(specOperations, operation) {
			t.Errorf("IDEA.md documents %s %s, but OpenAPI does not document it", operation.method, operation.path)
		}
	}

	for _, pattern := range templatePatterns {
		if pattern.method == "*" || strings.Contains(pattern.path, "*") || strings.Contains(pattern.path, "[") {
			if !containsPattern(registeredOperations, pattern) {
				t.Errorf("AI.md template route %s %s has no registered router route", pattern.method, pattern.path)
			}
			if requiresOpenAPIDocumentation(contractOperation(pattern)) && !containsPattern(specOperations, pattern) {
				t.Errorf("AI.md template route %s %s is missing from OpenAPI", pattern.method, pattern.path)
			}
			continue
		}
		operation := contractOperation(pattern)
		if !containsOperation(registeredOperations, operation) {
			t.Errorf("AI.md template route %s %s has no registered router operation", operation.method, operation.path)
		}
		if requiresOpenAPIDocumentation(operation) && !containsOperation(specOperations, operation) {
			t.Errorf("AI.md template route %s %s is missing from OpenAPI", operation.method, operation.path)
		}
	}

	for _, operation := range registeredOperations {
		if !coveredByContract(operation, templatePatterns, projectOperations) {
			t.Errorf("router registers undocumented API/compat operation %s %s", operation.method, operation.path)
		}
		if !requiresOpenAPIDocumentation(operation) {
			continue
		}
		if operation.method == "*" {
			if !containsPath(specOperations, operation.path) {
				t.Errorf("router registers %s for all methods, but OpenAPI does not document the path", operation.path)
			}
			continue
		}
		if !containsOperation(specOperations, operation) {
			t.Errorf("router registers %s %s, but OpenAPI does not document it", operation.method, operation.path)
		}
	}
	for _, operation := range specOperations {
		if !coveredByContract(operation, templatePatterns, projectOperations) {
			t.Errorf("OpenAPI documents operation absent from the AI.md/IDEA.md route contract: %s %s", operation.method, operation.path)
		}
		if !containsOperation(registeredOperations, operation) {
			t.Errorf("OpenAPI documents %s %s, but the router does not register it", operation.method, operation.path)
		}
	}
}

func TestPageRouteContract(t *testing.T) {
	projectRoot := routeContractProjectRoot(t)
	aiDocument := readRouteContractFile(t, filepath.Join(projectRoot, "AI.md"))
	ideaDocument := readRouteContractFile(t, filepath.Join(projectRoot, "IDEA.md"))
	apiVersion := config.DefaultConfig().Server.APIVersion

	templateOperations, err := parseTemplatePageContract(aiDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	projectOperations, err := parseProjectPageContract(ideaDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	if len(projectOperations) == 0 {
		t.Fatal("IDEA.md ### Page routes contains no HTTP operations")
	}
	projectAPIOperations, err := parseProjectAPIContract(ideaDocument, apiVersion)
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range projectOperations {
		if containsExactOperation(projectAPIOperations, operation) {
			t.Errorf("IDEA.md lists page/action %s %s in both the API routes and Page routes inventories", operation.method, operation.path)
		}
	}

	server := New(&stubDB{}, config.DefaultConfig(), nil, "test", "test", "test", t.TempDir(), t.TempDir())
	registered := collectRegisteredPageContract(t, server.router, apiVersion)
	if containsExactOperation(registered, contractOperation{method: http.MethodGet, path: "/offline.html"}) {
		t.Error("router registers GET /offline.html, but AI.md PART 16 requires the worker to synthesize the offline fallback")
	}

	for _, operation := range projectOperations {
		if !containsOperation(registered, operation) {
			t.Errorf("IDEA.md documents page/action %s %s, but the router does not register it", operation.method, operation.path)
		}
	}
	for _, operation := range templateOperations {
		registeredOperation := contractOperation{method: operation.method, path: operation.path}
		if operation.optional && !containsOperation(registered, registeredOperation) {
			continue
		}
		if !containsOperation(registered, registeredOperation) {
			t.Errorf("AI.md template page/action %s %s has no registered router operation", operation.method, operation.path)
		}
	}

	for _, operation := range registered {
		if containsOperation(projectOperations, operation) || containsPagePattern(templateOperations, operation) {
			continue
		}
		if containsOperation(projectAPIOperations, operation) {
			continue
		}
		t.Errorf("router registers undocumented page/action %s %s; add it to IDEA.md ### Page routes or AI.md", operation.method, operation.path)
	}
}

type pageContractPattern struct {
	contractPattern
	optional bool
}

func parseProjectPageContract(document, apiVersion string) ([]contractOperation, error) {
	const heading = "### Page routes"
	start := strings.Index(document, heading)
	if start < 0 {
		return nil, fmt.Errorf("IDEA.md is missing required %q inventory", heading)
	}
	section := document[start+len(heading):]
	if end := strings.Index(section, "\n### "); end >= 0 {
		section = section[:end]
	}
	operations := make(map[contractOperation]struct{})
	columns := map[string]int{}
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := markdownTableCells(line)
		if len(cells) == 0 || isMarkdownTableSeparator(cells) {
			continue
		}
		if pathIndex, methodIndex := routeTableColumns(cells); pathIndex >= 0 && methodIndex >= 0 {
			columns["path"], columns["method"] = pathIndex, methodIndex
			for index, cell := range cells {
				name := strings.ToLower(strings.TrimSpace(cell))
				switch {
				case name == "page or action":
					columns["page or action"] = index
				case name == "authentication":
					columns["authentication"] = index
				case strings.HasPrefix(name, "purpose"):
					columns["purpose"] = index
				}
			}
			continue
		}
		if len(columns) != 5 {
			return nil, fmt.Errorf("IDEA.md page route inventory must include method, path, page or action, authentication, and purpose columns")
		}
		if len(cells) <= columns["purpose"] {
			return nil, fmt.Errorf("IDEA.md page route row has missing required columns: %s", line)
		}
		pathCell := strings.TrimSpace(cells[columns["path"]])
		if len(pathCell) < 2 || pathCell[0] != '`' || pathCell[len(pathCell)-1] != '`' {
			return nil, fmt.Errorf("IDEA.md page route path must be one backticked path: %s", line)
		}
		path := trimMarkdownCode(pathCell)
		if !strings.HasPrefix(path, "/") || strings.TrimSpace(cells[columns["page or action"]]) == "" || strings.TrimSpace(cells[columns["authentication"]]) == "" {
			return nil, fmt.Errorf("IDEA.md page route row must include path, page or action, and authentication: %s", line)
		}
		method := strings.ToUpper(strings.TrimSpace(cells[columns["method"]]))
		if !isHTTPMethod(method) {
			return nil, fmt.Errorf("IDEA.md has invalid page route method %q in %s", method, line)
		}
		purpose := strings.ToLower(strings.TrimSpace(cells[columns["purpose"]]))
		if purpose == "" {
			return nil, fmt.Errorf("IDEA.md page route row must include its purpose: %s", line)
		}
		if method == http.MethodPost && (!strings.Contains(purpose, "fields:") || !strings.Contains(purpose, "paired api route:")) {
			return nil, fmt.Errorf("IDEA.md POST page action must list form fields and its paired API route or N/A: %s", line)
		}
		operations[contractOperation{method: method, path: normalizeContractPath(path, apiVersion)}] = struct{}{}
	}
	if len(columns) != 5 {
		return nil, fmt.Errorf("IDEA.md page route inventory must include method, path, page or action, authentication, and purpose columns")
	}
	return sortedContractOperations(operations), nil
}

func parseTemplatePageContract(document, apiVersion string) ([]pageContractPattern, error) {
	lines := strings.Split(document, "\n")
	fenced := false
	optionalHeading := false
	var header []string
	var headerIndexes = struct{ path, method int }{path: -1, method: -1}
	tableExample := false
	var patterns []pageContractPattern
	seen := make(map[contractOperation]bool)
	for index, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			header = nil
			continue
		}
		if fenced {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			optionalHeading = strings.Contains(strings.ToUpper(trimmed), "OPTIONAL")
			header = nil
			tableExample = false
		}
		if !strings.HasPrefix(trimmed, "|") {
			if trimmed == "" || strings.HasPrefix(trimmed, "**") {
				header = nil
				tableExample = false
			}
			continue
		}
		cells := markdownTableCells(trimmed)
		if len(cells) == 0 {
			continue
		}
		if isMarkdownTableSeparator(cells) {
			continue
		}
		pathIndex, methodIndex := routeTableColumns(cells)
		if pathIndex >= 0 && methodIndex >= 0 {
			header = cells
			headerIndexes.path, headerIndexes.method = pathIndex, methodIndex
			introduction := strings.ToLower(previousNonEmptyLine(lines, index-1))
			tableExample = strings.Contains(introduction, "example") || strings.Contains(introduction, "illustrative")
			continue
		}
		if header == nil || headerIndexes.path >= len(cells) || headerIndexes.method >= len(cells) {
			header = nil
			continue
		}
		pathCell, methodCell := strings.TrimSpace(cells[headerIndexes.path]), strings.TrimSpace(cells[headerIndexes.method])
		if len(pathCell) < 2 || pathCell[0] != '`' || pathCell[len(pathCell)-1] != '`' {
			continue
		}
		path := trimMarkdownCode(pathCell)
		basePath := strings.SplitN(path, "[", 2)[0]
		if !strings.HasPrefix(path, "/") || isTemplateAPIPath(basePath) || isInternalPagePath(basePath) {
			continue
		}
		if tableExample {
			continue
		}
		methods, ok := parseContractMethods(methodCell, path)
		if !ok {
			continue
		}
		path = normalizeContractPath(path, apiVersion)
		for _, method := range methods {
			for _, expandedPath := range expandOptionalContractPath(path) {
				operation := contractOperation{method: method, path: expandedPath}
				if seen[operation] {
					continue
				}
				seen[operation] = true
				patterns = append(patterns, pageContractPattern{contractPattern: contractPattern(operation), optional: optionalHeading})
			}
		}
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("AI.md contains no methoded template page routes")
	}
	return patterns, nil
}

func parseContractMethods(cell, path string) ([]string, bool) {
	value := strings.ToUpper(strings.TrimSpace(cell))
	if value == "ALL" {
		if !strings.HasSuffix(path, "/*") {
			return nil, false
		}
		return []string{"*"}, true
	}
	value = strings.ReplaceAll(value, " ", "")
	value = strings.ReplaceAll(value, "\t", "")
	methods := strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == ',' })
	if len(methods) == 0 {
		return nil, false
	}
	for _, method := range methods {
		if !isHTTPMethod(method) {
			return nil, false
		}
	}
	return methods, true
}

func expandOptionalContractPath(path string) []string {
	start := strings.Index(path, "[")
	if start < 0 || !strings.HasSuffix(path, "]") {
		return []string{path}
	}
	without := path[:start] + path[len(path)-1:]
	without = strings.TrimSuffix(without, "]")
	with := path[:start] + path[start+1:len(path)-1]
	return []string{without, with}
}

func routeTableColumns(cells []string) (int, int) {
	pathIndex, methodIndex := -1, -1
	for index, cell := range cells {
		cell = strings.Trim(strings.TrimSpace(cell), "*`")
		switch strings.ToLower(cell) {
		case "endpoint", "path", "route", "api route":
			pathIndex = index
		case "method", "methods":
			methodIndex = index
		}
	}
	return pathIndex, methodIndex
}

func isMarkdownTableSeparator(cells []string) bool {
	for _, cell := range cells {
		if strings.Trim(cell, ":- ") != "" {
			return false
		}
	}
	return true
}

func previousNonEmptyLine(lines []string, index int) string {
	for ; index >= 0; index-- {
		if line := strings.TrimSpace(lines[index]); line != "" {
			return line
		}
	}
	return ""
}

func isInternalPagePath(path string) bool {
	if strings.HasPrefix(path, "/debug/") || strings.HasPrefix(path, "/server/tor/") || strings.HasPrefix(path, "/server/metrics") || path == "/metrics" || strings.HasPrefix(path, "/metrics/") {
		return true
	}
	if path == "/api/metrics" || strings.HasPrefix(path, "/api/metrics/") {
		return true
	}
	if strings.HasPrefix(path, "/api/") {
		segments := strings.Split(strings.TrimPrefix(path, "/api/"), "/")
		return len(segments) >= 2 && (segments[1] == "metrics" || len(segments) >= 3 && segments[1] == "server" && segments[2] == "metrics")
	}
	return false
}

func collectRegisteredPageContract(t *testing.T, router chi.Router, apiVersion string) []contractOperation {
	t.Helper()
	operations := make(map[contractOperation]struct{})
	if err := chi.Walk(router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		method = strings.ToUpper(method)
		path = normalizeContractPath(path, apiVersion)
		if path == "/.well-known" || path == "/.well-known/*" {
			return nil
		}
		if isStaticAssetPath(path) {
			return nil
		}
		if isTemplateAPIPath(path) || isInternalPagePath(path) {
			return nil
		}
		operations[contractOperation{method: method, path: path}] = struct{}{}
		return nil
	}); err != nil {
		t.Fatalf("walk registered page routes: %v", err)
	}
	return sortedContractOperations(operations)
}

func isStaticAssetPath(path string) bool {
	return strings.HasPrefix(path, "/static/") || path == "/static/*" || path == "/favicon.ico" || path == "/robots.txt" || path == "/manifest.json" || path == "/sw.js"
}

func containsPagePattern(patterns []pageContractPattern, operation contractOperation) bool {
	for _, pattern := range patterns {
		if pattern.method != "*" && pattern.method != operation.method {
			continue
		}
		if contractPathMatches(pattern.path, operation.path) {
			return true
		}
	}
	return false
}

func sortedContractOperations(operations map[contractOperation]struct{}) []contractOperation {
	result := make([]contractOperation, 0, len(operations))
	for operation := range operations {
		result = append(result, operation)
	}
	sortContractOperations(result)
	return result
}

func requiresOpenAPIDocumentation(operation contractOperation) bool {
	return isTemplateAPIPath(operation.path) && !isInternalPagePath(operation.path)
}

func routeContractProjectRoot(t *testing.T) string {
	t.Helper()
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve route contract test source path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(sourceFile), "..", ".."))
}

func readRouteContractFile(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read route contract source %s: %v", path, err)
	}
	return string(contents)
}

func parseTemplateAPIContract(document, apiVersion string) ([]contractPattern, error) {
	const heading = "## Root-Level Endpoints"
	start := strings.Index(document, heading)
	if start < 0 {
		return nil, fmt.Errorf("AI.md is missing %q", heading)
	}
	section := document[start+len(heading):]
	if end := strings.Index(section, "\n**NOTE:**"); end >= 0 {
		section = section[:end]
	}
	var patterns []contractPattern
	headerIndexes := struct{ path, method int }{path: -1, method: -1}
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := markdownTableCells(line)
		if len(cells) == 0 || isMarkdownTableSeparator(cells) {
			continue
		}
		pathIndex, methodIndex := routeTableColumns(cells)
		if pathIndex >= 0 && methodIndex >= 0 {
			headerIndexes.path, headerIndexes.method = pathIndex, methodIndex
			continue
		}
		if headerIndexes.path < 0 || headerIndexes.path >= len(cells) || headerIndexes.method >= len(cells) {
			continue
		}
		pathCell := strings.TrimSpace(cells[headerIndexes.path])
		if len(pathCell) < 2 || pathCell[0] != '`' || pathCell[len(pathCell)-1] != '`' {
			continue
		}
		path := trimMarkdownCode(pathCell)
		if !strings.HasPrefix(path, "/") || (!isTemplateAPIPath(path) && !isInternalPagePath(path)) {
			continue
		}
		methods, ok := parseContractMethods(cells[headerIndexes.method], path)
		if !ok {
			continue
		}
		for _, method := range methods {
			for _, expandedPath := range expandOptionalContractPath(path) {
				patterns = append(patterns, contractPattern{method: method, path: normalizeContractPath(expandedPath, apiVersion)})
			}
		}
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("AI.md %s contains no API routes", heading)
	}
	return patterns, nil
}

func parseProjectAPIContract(document, apiVersion string) ([]contractOperation, error) {
	const heading = "### API routes"
	start := strings.Index(document, heading)
	if start < 0 {
		return nil, fmt.Errorf("IDEA.md is missing required %q inventory", heading)
	}
	section := document[start+len(heading):]
	if end := strings.Index(section, "\n### "); end >= 0 {
		section = section[:end]
	}
	operations := make(map[contractOperation]struct{})
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "|") {
			continue
		}
		cells := markdownTableCells(line)
		if len(cells) < 4 || cells[0] == "Method" || strings.HasPrefix(cells[0], "-") {
			continue
		}
		path := trimMarkdownCode(cells[1])
		if strings.TrimSpace(cells[2]) == "" || strings.TrimSpace(cells[3]) == "" {
			return nil, fmt.Errorf("IDEA.md route row must include auth and purpose/request/response details: %s", line)
		}
		if strings.EqualFold(cells[0], "TCP") {
			continue
		}
		for _, method := range strings.Split(cells[0], ",") {
			method = strings.ToUpper(strings.TrimSpace(method))
			if !isHTTPMethod(method) {
				return nil, fmt.Errorf("IDEA.md has invalid API route method %q in %s", method, line)
			}
			operations[contractOperation{method: method, path: normalizeContractPath(path, apiVersion)}] = struct{}{}
		}
	}
	result := make([]contractOperation, 0, len(operations))
	for operation := range operations {
		result = append(result, operation)
	}
	sortContractOperations(result)
	return result, nil
}

func markdownTableCells(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "|")
	line = strings.TrimSuffix(line, "|")
	cells := strings.Split(line, "|")
	for i := range cells {
		cells[i] = strings.TrimSpace(cells[i])
	}
	return cells
}

func trimMarkdownCode(value string) string {
	return strings.Trim(strings.TrimSpace(value), "`")
}

func isHTTPMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func isTemplateAPIPath(path string) bool {
	return strings.HasPrefix(path, "/api/") || path == "/mcp"
}

func normalizeContractPath(path, apiVersion string) string {
	path = strings.TrimSpace(path)
	path = strings.Trim(path, "`")
	path = strings.ReplaceAll(path, "/api/"+apiVersion, "/api/{api_version}")
	path = regexp.MustCompile(`\{[^}]+\}`).ReplaceAllStringFunc(path, func(parameter string) string {
		if parameter == "{api_version}" {
			return parameter
		}
		return "{param}"
	})
	path = regexp.MustCompile(`/+$`).ReplaceAllString(path, "")
	if path == "" {
		return "/"
	}
	return path
}

func collectRegisteredAPIContract(t *testing.T, router chi.Router, templates []contractPattern, projectOperations []contractOperation, apiVersion string) []contractOperation {
	t.Helper()
	operations := make(map[contractOperation]struct{})
	if err := chi.Walk(router, func(method, path string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		method = strings.ToUpper(method)
		operation := contractOperation{method: method, path: normalizeContractPath(path, apiVersion)}
		if !coveredByContract(operation, templates, projectOperations) {
			return nil
		}
		operations[operation] = struct{}{}
		return nil
	}); err != nil {
		t.Fatalf("walk registered routes: %v", err)
	}
	result := make([]contractOperation, 0, len(operations))
	for operation := range operations {
		result = append(result, operation)
	}
	sortContractOperations(result)
	return result
}

func collectOpenAPIContract(t *testing.T, server *Server, templates []contractPattern, projectOperations []contractOperation, apiVersion string) []contractOperation {
	t.Helper()
	response := httptest.NewRecorder()
	server.swaggerHandler.ServeSpec(response, httptest.NewRequest(http.MethodGet, "/api/"+apiVersion+"/server/swagger", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("OpenAPI response status = %d, want %d", response.Code, http.StatusOK)
	}
	var document struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &document); err != nil {
		t.Fatalf("decode OpenAPI: %v", err)
	}
	operations := make(map[contractOperation]struct{})
	for path, methods := range document.Paths {
		path = normalizeContractPath(path, apiVersion)
		for method := range methods {
			method = strings.ToUpper(method)
			if !isHTTPMethod(method) {
				continue
			}
			operation := contractOperation{method: method, path: path}
			if coveredByContract(operation, templates, projectOperations) {
				operations[operation] = struct{}{}
			}
		}
	}
	result := make([]contractOperation, 0, len(operations))
	for operation := range operations {
		result = append(result, operation)
	}
	sortContractOperations(result)
	return result
}

func containsOperation(operations []contractOperation, want contractOperation) bool {
	for _, operation := range operations {
		if contractPathMatches(operation.path, want.path) && (operation.method == want.method || operation.method == "*") {
			return true
		}
	}
	return false
}

func containsExactOperation(operations []contractOperation, want contractOperation) bool {
	for _, operation := range operations {
		if operation.path == want.path && (operation.method == want.method || operation.method == "*") {
			return true
		}
	}
	return false
}

func containsPath(operations []contractOperation, path string) bool {
	for _, operation := range operations {
		if operation.path == path {
			return true
		}
	}
	return false
}

func containsPattern(operations []contractOperation, pattern contractPattern) bool {
	for _, operation := range operations {
		if pattern.method != "*" && operation.method != pattern.method {
			continue
		}
		if contractPathMatches(pattern.path, operation.path) {
			return true
		}
	}
	return false
}

func coveredByContract(operation contractOperation, templates []contractPattern, project []contractOperation) bool {
	if containsOperation(project, operation) {
		return true
	}
	for _, pattern := range templates {
		if pattern.method != "*" && pattern.method != operation.method {
			continue
		}
		if contractPathMatches(pattern.path, operation.path) {
			return true
		}
	}
	return false
}

func contractPathMatches(pattern, path string) bool {
	if pattern == path {
		return true
	}
	if strings.HasSuffix(pattern, "/*") {
		return strings.HasPrefix(path, strings.TrimSuffix(pattern, "*"))
	}
	if open := strings.Index(pattern, "["); open >= 0 {
		close := strings.Index(pattern[open:], "]")
		if close >= 0 {
			optional := pattern[open+1 : open+close]
			base := pattern[:open] + pattern[open+close+1:]
			if path == base || path == strings.TrimSuffix(base, "/")+optional {
				return true
			}
		}
	}
	patternParts := strings.Split(strings.Trim(pattern, "/"), "/")
	pathParts := strings.Split(strings.Trim(path, "/"), "/")
	if len(patternParts) != len(pathParts) {
		return false
	}
	for index, part := range patternParts {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			if pathParts[index] == "" {
				return false
			}
			continue
		}
		if part != pathParts[index] {
			return false
		}
	}
	return true
}

func sortContractOperations(operations []contractOperation) {
	sort.Slice(operations, func(i, j int) bool {
		if operations[i].path == operations[j].path {
			return operations[i].method < operations[j].method
		}
		return operations[i].path < operations[j].path
	})
}
