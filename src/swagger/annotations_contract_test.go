package swagger

import (
	"encoding/json"
	"testing"
)

func TestSnapshotJSONIsDeterministic(t *testing.T) {
	first, err := SnapshotJSON("Cairnbin API", "devel", "v1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := SnapshotJSON("Cairnbin API", "devel", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatal("OpenAPI snapshot generation is not deterministic")
	}
	var spec map[string]interface{}
	if err := json.Unmarshal(first, &spec); err != nil {
		t.Fatalf("snapshot is not valid JSON: %v", err)
	}
	if spec["openapi"] != "3.0.3" {
		t.Errorf("OpenAPI version = %v, want 3.0.3", spec["openapi"])
	}
	if _, hasServers := spec["servers"]; hasServers {
		t.Error("canonical source snapshot must omit request-specific server URLs")
	}
}

func TestRoutesExcludeThirdPartyCompatibilityOperations(t *testing.T) {
	for _, route := range Routes("v1") {
		if route.Tag == "compatibility" {
			t.Errorf("compatibility route %s %s is exposed in OpenAPI", route.Method, route.Path)
		}
		switch route.Method + " " + route.Path {
		case "POST /api/api_post.php", "GET /api/api_raw.php", "POST /api/v1/pasta", "POST /api/v2/":
			t.Errorf("compatibility route %s %s is exposed in OpenAPI", route.Method, route.Path)
		}
	}
}

func TestPasteCreateSchemaMatchesRequestVisibility(t *testing.T) {
	for _, route := range Routes("v1") {
		if route.Method != "POST" || route.Path != "/api/v1/pastes" {
			continue
		}
		if route.Body == nil {
			t.Fatal("paste create route has no request body schema")
		}
		properties, ok := route.Body.Schema["properties"].(map[string]interface{})
		if !ok {
			t.Fatal("paste create schema has no properties")
		}
		visibility, ok := properties["visibility"].(map[string]interface{})
		if !ok || visibility["type"] != "string" {
			t.Fatalf("visibility schema = %#v, want string", properties["visibility"])
		}
		if _, exists := properties["is_public"]; exists {
			t.Fatal("create request schema advertises is_public, which the endpoint does not accept")
		}
		return
	}
	t.Fatal("paste create route is not registered")
}
