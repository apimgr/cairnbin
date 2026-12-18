package graphql

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/apimgr/cairnbin/src/common/i18n"
)

func renderRouteSchemaSDL(apiVersion, lang string) string {
	routes := eligibleRoutes(apiVersion, lang)
	counts := map[string]int{}
	for _, route := range routes { counts[graphqlFieldName(route.OperationID)]++ }
	fieldNames := make([]string, len(routes))
	for index, route := range routes {
		fieldNames[index] = graphqlFieldName(route.OperationID)
		if counts[fieldNames[index]] > 1 { fieldNames[index] = route.OperationID }
	}
	types := map[string]string{}
	for index, route := range routes {
		response := route.Responses[200]
		schema := graphqlResponseSchema(response.Schema)
		if response.ContentType == "text/plain" && schema == nil { continue }
	name := fieldNames[index]
		if schema != nil { schema = schemaDescription(schema, route.Summary) }
		renderOutputSDL(routeTypeName(name)+"Result", schema, types, lang)
	}
	queryFields := make([]string, 0, len(routes))
	for index, route := range routes {
		response := route.Responses[200]
		schema := graphqlResponseSchema(response.Schema)
		name := fieldNames[index]
		if schema == nil && response.ContentType != "text/plain" { continue }
		if schema != nil { schema = schemaDescription(schema, route.Summary) }
		resultType := "String"
		if schema != nil { resultType = sdlOutputType(routeTypeName(name)+"Result", schema, types, lang) }
		args := make([]string, 0, len(route.Params))
		for _, param := range route.Params {
			if param.In != "path" && param.In != "query" { continue }
			argType := sdlInputType(param.Schema)
			if argType == "" { continue }
			if param.Required { argType += "!" }
			args = append(args, lowerCamel(param.Name)+": "+argType)
		}
		sort.Strings(args)
		argText := ""
		if len(args) > 0 { argText = "("+strings.Join(args, ", ")+")" }
		fieldDescription := quoteSDLDescription(route.Description)
		fieldLine := fmt.Sprintf("  %s%s: %s", name, argText, resultType)
		if fieldDescription != "" { fieldLine = "  "+fieldDescription+"\n"+fieldLine }
		queryFields = append(queryFields, fieldLine)
	}
	sort.Strings(queryFields)
	definitions := make([]string, 0, len(types))
	typeNames := make([]string, 0, len(types))
	for name := range types { typeNames = append(typeNames, name) }
	sort.Strings(typeNames)
	for _, name := range typeNames { definitions = append(definitions, types[name]) }
	var out strings.Builder
	if strings.Contains(strings.Join(definitions, "\n"), "Int64") { out.WriteString("scalar Int64\n\n") }
	if strings.Contains(strings.Join(definitions, "\n"), "UInt64") { out.WriteString("scalar UInt64\n\n") }
	out.WriteString(quoteSDLDescription(i18n.Translate(lang, "graphql.type_descriptions.query"))+"\ntype Query {\n")
	out.WriteString(strings.Join(queryFields, "\n"))
	out.WriteString("\n}\n")
	if len(definitions) > 0 { out.WriteString("\n\n"+strings.Join(definitions, "\n\n")) }
	return strings.TrimSpace(out.String())+"\n"
}

func renderOutputSDL(name string, schema map[string]interface{}, types map[string]string, lang string) string {
	if schema == nil { return "String" }
	if _, exists := types[name]; exists { return name }
	if _, ok := schema["x-graphql-health-checks"]; ok {
		entryName := "HealthCheckEntry"
		types[entryName] = "type HealthCheckEntry {\n  name: String!\n  status: String!\n  message: String!\n}"
		return "["+entryName+"]"
	}
	if _, ok := schema["x-graphql-health-stats"]; ok {
		entryName := "HealthStatEntry"
		types[entryName] = "type HealthStatEntry {\n  name: String!\n  value: Int64\n}"
		return "["+entryName+"]"
	}
	switch schema["type"] {
	case "string": return "String"
	case "boolean": return "Boolean"
	case "integer":
		format, _ := schema["format"].(string)
		if format == "int64" { return "Int64" }
		if format == "uint64" { return "UInt64" }
		return "Int"
	case "number": return "Float"
	case "array":
		items, _ := schema["items"].(map[string]interface{})
		return "["+renderOutputSDL(name+"Item", items, types, lang)+"]"
	case "object":
		if additional, ok := schema["additionalProperties"].(map[string]interface{}); ok {
			entryName := name+"Entry"
			if _, exists := types[entryName]; !exists {
				valueType := renderOutputSDL(name+"Value", additional, types, lang)
				types[entryName] = "type "+entryName+" {\n  key: String!\n  value: "+valueType+"\n}"
			}
			return "["+entryName+"]"
		}
		properties, ok := schema["properties"].(map[string]interface{})
		if !ok || len(properties) == 0 { return "" }
		types[name] = ""
		required := requiredProperties(schema["required"])
		keys := make([]string, 0, len(properties))
		for key := range properties { keys = append(keys, key) }
		sort.Strings(keys)
		var body strings.Builder
		description := schemaTypeDescription(name, schema, lang)
		if description != "" { fmt.Fprintf(&body, "%s\n", quoteSDLDescription(description)) }
		fmt.Fprintf(&body, "type %s {", name)
		for _, key := range keys {
			property, _ := properties[key].(map[string]interface{})
			typeName := renderOutputSDL(name+upperCamel(key), property, types, lang)
			if typeName == "" { continue }
			if required[key] { typeName += "!" }
			description := schemaFieldDescription(name, key, property, lang)
			if description != "" { fmt.Fprintf(&body, "\n  %s", quoteSDLDescription(description)) }
			fmt.Fprintf(&body, "\n  %s: %s", lowerCamel(key), typeName)
		}
		body.WriteString("\n}")
		types[name] = body.String()
		return name
	default:
		return ""
	}
}

func sdlOutputType(name string, schema map[string]interface{}, types map[string]string, lang string) string {
	return renderOutputSDL(name, schema, types, lang)
}

func sdlInputType(schema map[string]interface{}) string {
	if schema == nil { return "" }
	switch schema["type"] {
	case "string": return "String"
	case "integer": return "Int"
	case "number": return "Float"
	case "boolean": return "Boolean"
	default: return ""
	}
}

func requiredProperties(value interface{}) map[string]bool {
	required := map[string]bool{}
	switch names := value.(type) {
	case []string:
		for _, name := range names { required[name] = true }
	case []interface{}:
		for _, name := range names { if key, ok := name.(string); ok { required[key] = true } }
	}
	return required
}

func quoteSDLDescription(description string) string {
	if description == "" { return "" }
	return strconv.Quote(description)
}
