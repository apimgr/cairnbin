// Package graphql provides a read-only GraphQL endpoint derived from the
// project's eligible public GET route annotations.
package graphql

import (
	_ "embed"
	"github.com/apimgr/cairnbin/src/common/i18n"
)

//go:embed schema.graphql
var schemaSnapshot string

// SchemaSDL is the embedded generated SDL snapshot.
var SchemaSDL = schemaSnapshot

// SnapshotSDL returns the canonical English GraphQL schema source snapshot.
// Keep the serialization stable so generated candidates can be compared byte
// for byte with the committed asset.
func SnapshotSDL() []byte {
	return []byte(renderRouteSchemaSDL("v1", "en"))
}

func localizedSchemaSDL(lang string) string {
	if lang == "" || lang == "en" { return schemaSnapshot }
	return renderRouteSchemaSDL("v1", lang)
}

// Field returns the fields present on the Paste type — used by introspection.
func pasteFields(lang string) []map[string]interface{} {
	d := func(key string) string { return i18n.Translate(lang, "graphql."+key) }
	return []map[string]interface{}{
		{"name": "id", "description": d("schema_paste_id"), "type": map[string]interface{}{"name": "ID", "kind": "SCALAR"}},
		{"name": "title", "description": d("schema_paste_title"), "type": map[string]interface{}{"name": "String", "kind": "SCALAR"}},
		{"name": "content", "description": d("schema_paste_content"), "type": map[string]interface{}{"name": "String", "kind": "SCALAR"}},
		{"name": "language", "description": d("schema_paste_language"), "type": map[string]interface{}{"name": "String", "kind": "SCALAR"}},
		{"name": "isLink", "description": d("schema_paste_is_link"), "type": map[string]interface{}{"name": "Boolean", "kind": "SCALAR"}},
		{"name": "isPublic", "description": d("schema_paste_is_public"), "type": map[string]interface{}{"name": "Boolean", "kind": "SCALAR"}},
		{"name": "createdAt", "description": d("schema_paste_created_at"), "type": map[string]interface{}{"name": "String", "kind": "SCALAR"}},
		{"name": "expiresAt", "description": d("schema_paste_expires_at"), "type": map[string]interface{}{"name": "String", "kind": "SCALAR"}},
		{"name": "burnAfterRead", "description": d("schema_paste_burn_after_read"), "type": map[string]interface{}{"name": "Int", "kind": "SCALAR"}},
		{"name": "viewCount", "description": d("schema_paste_view_count"), "type": map[string]interface{}{"name": "Int", "kind": "SCALAR"}},
	}
}

// introspectionTypes returns the minimal __schema.types list for clients that
// call __schema { types { name } } introspection queries.
func introspectionTypes(lang string) []map[string]interface{} {
	d := func(key string) string { return i18n.Translate(lang, "graphql."+key) }
	return []map[string]interface{}{
		{"name": "Paste", "description": d("schema_paste_type"), "kind": "OBJECT", "fields": pasteFields(lang)},
		{"name": "PasteList", "description": d("schema_paste_list_type"), "kind": "OBJECT"},
		{"name": "Query", "description": d("type_descriptions.query"), "kind": "OBJECT", "fields": []map[string]interface{}{
			{"name": "paste", "description": d("schema_query_paste"), "type": map[string]interface{}{"name": "Paste", "kind": "OBJECT"}},
			{"name": "pastes", "description": d("schema_query_pastes"), "type": map[string]interface{}{"name": "PasteList", "kind": "OBJECT"}},
		}},
		{"name": "String", "kind": "SCALAR"},
		{"name": "ID", "kind": "SCALAR"},
		{"name": "Int", "kind": "SCALAR"},
		{"name": "Boolean", "kind": "SCALAR"},
	}
}
