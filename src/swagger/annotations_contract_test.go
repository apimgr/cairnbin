package swagger

import "testing"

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
