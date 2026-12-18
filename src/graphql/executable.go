package graphql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"

	graphqlgo "github.com/graphql-go/graphql"
	"github.com/apimgr/cairnbin/src/common/i18n"
	"github.com/apimgr/cairnbin/src/model"
	"github.com/apimgr/cairnbin/src/swagger"
)

var graphqlInt64 = graphqlgo.NewScalar(graphqlgo.ScalarConfig{Name: "Int64", Description: "Signed 64-bit integer serialized as a JSON number.", Serialize: func(value interface{}) interface{} {
	switch number := value.(type) {
	case json.Number: return number
	case int64: return json.Number(fmt.Sprintf("%d", number))
	case int: return json.Number(fmt.Sprintf("%d", number))
	case float64: return json.Number(fmt.Sprintf("%.0f", number))
	default: return value
	}
}})

var graphqlUInt64 = graphqlgo.NewScalar(graphqlgo.ScalarConfig{Name: "UInt64", Description: "Unsigned 64-bit integer serialized as a JSON number.", Serialize: func(value interface{}) interface{} {
	switch number := value.(type) {
	case json.Number: return number
	case uint64: return json.Number(fmt.Sprintf("%d", number))
	case uint: return json.Number(fmt.Sprintf("%d", number))
	case float64: return json.Number(fmt.Sprintf("%.0f", number))
	default: return value
	}
}})

type routeError struct {
	message string
	code    string
	status  int
}

func (e routeError) Error() string { return e.message }

func buildExecutableSchema(res *Resolver, lang, apiVersion string, publicGET http.Handler, original *http.Request, restricted func(string) bool) (graphqlgo.Schema, func(string) map[string]interface{}, error) {
	if apiVersion == "" { apiVersion = "v1" }
	d := func(key string) string { return i18n.Translate(lang, "graphql."+key) }
	fields := graphqlgo.Fields{}
	fieldErrors := map[string]map[string]interface{}{}
	var errorsMu sync.Mutex
	types := map[string]graphqlgo.Type{}
	routes := eligibleRoutes(apiVersion, lang)
	counts := map[string]int{}
	for _, route := range routes { counts[graphqlFieldName(route.OperationID)]++ }
	for _, route := range routes {
		name := graphqlFieldName(route.OperationID)
		if counts[name] > 1 { name = route.OperationID }
		if _, exists := fields[name]; exists { name = route.OperationID }
		response := route.Responses[200]
		resultSchema := graphqlResponseSchema(response.Schema)
		if resultSchema != nil { resultSchema = schemaDescription(resultSchema, route.Summary) }
		var output graphqlgo.Type
		if response.ContentType == "text/plain" && resultSchema == nil {
			output = graphqlgo.String
		} else {
			var ok bool
			output, ok = outputType(routeTypeName(name)+"Result", resultSchema, types, lang)
			if !ok { continue }
		}
		args := graphqlgo.FieldConfigArgument{}
		for _, param := range route.Params {
			if param.In != "path" && param.In != "query" { continue }
			argType, ok := inputType(param.Schema)
			if !ok { continue }
			if param.Required { argType = graphqlgo.NewNonNull(argType) }
			args[lowerCamel(param.Name)] = &graphqlgo.ArgumentConfig{Type: argType, Description: param.Description}
		}
		routeCopy := route
		fields[name] = &graphqlgo.Field{
			Type: output,
			Description: route.Description,
			Args: args,
			Resolve: func(p graphqlgo.ResolveParams) (interface{}, error) {
				value, status, code, err := executePublicGET(publicGET, original, routeCopy, p.Args, apiVersion)
				if publicGET == nil && res != nil {
					value, status, code, err = resolveDBFallback(res, routeCopy, p.Args, restricted)
				}
				if err != nil {
					msg := err.Error()
					errorsMu.Lock()
					fieldErrors[msg] = map[string]interface{}{"code": code, "status": status}
					errorsMu.Unlock()
					return nil, err
				}
				return convertResponse(value, resultSchema), nil
			},
		}
	}
	if len(fields) == 0 { return graphqlgo.Schema{}, nil, fmt.Errorf("no eligible GraphQL read routes") }
	query := graphqlgo.NewObject(graphqlgo.ObjectConfig{Name: "Query", Description: d("type_descriptions.query"), Fields: fields})
	schema, err := graphqlgo.NewSchema(graphqlgo.SchemaConfig{Query: query})
	if err != nil { return graphqlgo.Schema{}, nil, err }
	extensionsFor := func(message string) map[string]interface{} {
		errorsMu.Lock()
		defer errorsMu.Unlock()
		return fieldErrors[message]
	}
	return schema, extensionsFor, nil
}

func eligibleRoutes(apiVersion, lang string) []swagger.Route {
	all := swagger.LocalizedRoutes(apiVersion, lang)
	eligible := make([]swagger.Route, 0, len(all))
	for _, route := range all {
	if route.Method != http.MethodGet || route.Tag == "compatibility" || route.GraphQLExclude != "" { continue }
		if strings.Contains(route.Path, "/server/preferences") || strings.Contains(route.Path, "/server/auth/") || strings.Contains(route.Path, "/server/contact") { continue }
		if strings.Contains(route.Path, "/cli/binaries/") || strings.Contains(route.Path, "/metrics") || strings.Contains(route.Path, "/debug/") { continue }
		if route.Path == "/api/healthz" || strings.HasSuffix(route.Path, "/server/graphql") || route.Path == "/api/graphql" { continue }
		if route.OperationID == "" { route.OperationID = swagger.OperationID(route.Method, route.Path) }
		if _, ok := route.Responses[200]; !ok { continue }
		eligible = append(eligible, route)
	}
	return eligible
}

func graphqlFieldName(operationID string) string {
	for _, prefix := range []string{"get", "list", "read", "fetch"} {
		if strings.HasPrefix(operationID, prefix) && len(operationID) > len(prefix) {
			stripped := operationID[len(prefix):]
			return strings.ToLower(stripped[:1]) + stripped[1:]
		}
	}
	return operationID
}

func routeTypeName(field string) string {
	if field == "paste" { return "Paste" }
	if field == "pastes" { return "PasteList" }
	return strings.ToUpper(field[:1]) + field[1:]
}

func graphqlResponseSchema(schema map[string]interface{}) map[string]interface{} {
	if schema == nil { return nil }
	properties, _ := schema["properties"].(map[string]interface{})
	if data, ok := properties["data"].(map[string]interface{}); ok { return data }
	return schema
}

func schemaDescription(schema map[string]interface{}, description string) map[string]interface{} {
	copy := make(map[string]interface{}, len(schema)+1)
	for key, value := range schema { copy[key] = value }
	copy["description"] = description
	return copy
}

func schemaTypeDescription(name string, schema map[string]interface{}, lang string) string {
	key := ""
	switch name {
	case "PasteResult": key = "schema_paste_type"
	case "PasteListResult": key = "schema_paste_list_type"
	}
	if key != "" { return i18n.Translate(lang, "graphql."+key) }
	description, _ := schema["description"].(string)
	return description
}

func schemaFieldDescription(typeName, fieldName string, schema map[string]interface{}, lang string) string {
	if description, ok := schema["description"].(string); ok && description != "" { return description }
	if strings.Contains(typeName, "Paste") {
		keys := map[string]string{
			"id": "schema_paste_id", "title": "schema_paste_title", "content": "schema_paste_content",
			"language": "schema_paste_language", "is_link": "schema_paste_is_link", "is_public": "schema_paste_is_public",
			"created_at": "schema_paste_created_at", "expires_at": "schema_paste_expires_at",
			"burn_after_read": "schema_paste_burn_after_read", "burn_after": "schema_paste_burn_after_read",
			"view_count": "schema_paste_view_count", "views": "schema_paste_view_count",
		}
		if key := keys[fieldName]; key != "" { return i18n.Translate(lang, "graphql."+key) }
	}
	return ""
}

func outputType(name string, schema map[string]interface{}, cache map[string]graphqlgo.Type, lang string) (graphqlgo.Type, bool) {
	if schema == nil { return nil, false }
	if typ, ok := cache[name]; ok { return typ, true }
	if oneOf, ok := schema["oneOf"].([]interface{}); ok && len(oneOf) > 0 { return nil, false }
	schemaType, _ := schema["type"].(string)
	switch schemaType {
	case "string": return graphqlgo.String, true
	case "boolean": return graphqlgo.Boolean, true
	case "integer":
		format, _ := schema["format"].(string)
		if format == "int64" { return graphqlInt64, true }
		if format == "uint64" { return graphqlUInt64, true }
		return graphqlgo.Int, true
	case "number": return graphqlgo.Float, true
	case "array":
		itemSchema, ok := schema["items"].(map[string]interface{})
		if !ok { return nil, false }
		itemType, ok := outputType(name+"Item", itemSchema, cache, lang)
		if !ok { return nil, false }
		return graphqlgo.NewList(itemType), true
	case "object":
		if _, ok := schema["x-graphql-health-checks"]; ok {
			entry := graphqlgo.NewObject(graphqlgo.ObjectConfig{Name: "HealthCheckEntry", Fields: graphqlgo.Fields{
				"name": {Type: graphqlgo.NewNonNull(graphqlgo.String)}, "status": {Type: graphqlgo.NewNonNull(graphqlgo.String)}, "message": {Type: graphqlgo.NewNonNull(graphqlgo.String)},
			}})
			cache["HealthCheckEntry"] = entry
			return graphqlgo.NewList(entry), true
		}
		if _, ok := schema["x-graphql-health-stats"]; ok {
			entry := graphqlgo.NewObject(graphqlgo.ObjectConfig{Name: "HealthStatEntry", Fields: graphqlgo.Fields{
				"name": {Type: graphqlgo.NewNonNull(graphqlgo.String)}, "value": {Type: graphqlInt64},
			}})
			cache["HealthStatEntry"] = entry
			return graphqlgo.NewList(entry), true
		}
		if values, ok := schema["additionalProperties"].(map[string]interface{}); ok {
			valueType, valid := outputType(name+"Value", values, cache, lang)
			if !valid { return nil, false }
			entryName := name+"Entry"
			entry := graphqlgo.NewObject(graphqlgo.ObjectConfig{Name: entryName, Fields: graphqlgo.Fields{
				"key": {Type: graphqlgo.NewNonNull(graphqlgo.String)}, "value": {Type: valueType},
			}})
			cache[entryName] = entry
			return graphqlgo.NewList(entry), true
		}
		properties, ok := schema["properties"].(map[string]interface{})
		if !ok || len(properties) == 0 { return nil, false }
		required := map[string]bool{}
		switch names := schema["required"].(type) {
		case []interface{}:
			for _, name := range names { if value, ok := name.(string); ok { required[value] = true } }
		case []string:
			for _, name := range names { required[name] = true }
		}
		objectFields := graphqlgo.Fields{}
		keys := make([]string, 0, len(properties))
		for key := range properties { keys = append(keys, key) }
		sort.Strings(keys)
		for _, key := range keys {
			child, ok := properties[key].(map[string]interface{})
			if !ok { return nil, false }
			childType, ok := outputType(name+upperCamel(key), child, cache, lang)
			if !ok { return nil, false }
			fieldName := lowerCamel(key)
			if required[key] { childType = graphqlgo.NewNonNull(childType) }
			fieldDescription := schemaFieldDescription(name, key, child, lang)
			objectFields[fieldName] = &graphqlgo.Field{Type: childType, Description: fieldDescription, Resolve: func(p graphqlgo.ResolveParams) (interface{}, error) {
				if obj, ok := p.Source.(map[string]interface{}); ok { return obj[fieldName], nil }
				return nil, nil
			}}
		}
		description := schemaTypeDescription(name, schema, lang)
		object := graphqlgo.NewObject(graphqlgo.ObjectConfig{Name: name, Description: description, Fields: objectFields})
		cache[name] = object
		return object, true
	default:
		return nil, false
	}
}

func inputType(schema map[string]interface{}) (graphqlgo.Type, bool) {
	if schema == nil { return nil, false }
	switch schema["type"] {
	case "string": return graphqlgo.String, true
	case "integer": return graphqlgo.Int, true
	case "number": return graphqlgo.Float, true
	case "boolean": return graphqlgo.Boolean, true
	default: return nil, false
	}
}

func executePublicGET(handler http.Handler, original *http.Request, route swagger.Route, args map[string]interface{}, apiVersion string) (interface{}, int, string, error) {
	if handler == nil { return nil, 503, "SERVICE_UNAVAILABLE", routeError{"GraphQL route resolver is unavailable", "SERVICE_UNAVAILABLE", 503} }
	path := route.Path
	query := url.Values{}
	for _, param := range route.Params {
		name := lowerCamel(param.Name)
		value, present := args[name]
		if !present { continue }
		stringValue := fmt.Sprint(value)
		if param.In == "path" { path = strings.ReplaceAll(path, "{"+param.Name+"}", url.PathEscape(stringValue)) }
		if param.In == "query" { query.Set(param.Name, stringValue) }
	}
	path = strings.ReplaceAll(path, "{api_version}", apiVersion)
	target := path
	if encoded := query.Encode(); encoded != "" { target += "?"+encoded }
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if original != nil {
		req.Host = original.Host
		req.RemoteAddr = original.RemoteAddr
		for _, name := range []string{"Accept", "Accept-Language", "Forwarded", "User-Agent", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP"} {
			if value := original.Header.Get(name); value != "" { req.Header.Set(name, value) }
		}
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	status := response.Code
	if status < 200 || status >= 300 {
		code, message := restError(response.Body.Bytes(), status)
		return nil, status, code, routeError{message, code, status}
	}
	if response.Header().Get("Content-Type") == "text/plain; charset=utf-8" || strings.HasPrefix(response.Header().Get("Content-Type"), "text/plain") {
		return response.Body.String(), status, "", nil
	}
	var body interface{}
	decoder := json.NewDecoder(bytes.NewReader(response.Body.Bytes()))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil { return nil, 502, "INVALID_UPSTREAM_RESPONSE", routeError{"public GET returned invalid JSON", "INVALID_UPSTREAM_RESPONSE", 502} }
	if object, ok := body.(map[string]interface{}); ok {
		if data, exists := object["data"]; exists { return data, status, "", nil }
	}
	return body, status, "", nil
}

func resolveDBFallback(res *Resolver, route swagger.Route, args map[string]interface{}, restricted func(string) bool) (interface{}, int, string, error) {
	if res.db == nil { return nil, 503, "SERVICE_UNAVAILABLE", routeError{"public GET handler is unavailable", "SERVICE_UNAVAILABLE", 503} }
	switch route.OperationID {
	case "getPaste":
		id, _ := args["id"].(string)
		if restricted != nil && restricted(id) { return nil, 404, "NOT_FOUND", routeError{"paste not found", "NOT_FOUND", 404} }
		item, err := res.db.GetPasteByID(id)
		if err != nil || item == nil || item.Visibility != 0 { return nil, 404, "NOT_FOUND", routeError{"paste not found", "NOT_FOUND", 404} }
		if item.IsLink { return nil, 302, "REDIRECT", routeError{"public GET returned a redirect", "REDIRECT", 302} }
		return pasteMap(item), 200, "", nil
	case "listPastes":
		page := intArg(args, "page", 1)
		limit := intArg(args, "limit", 20)
		if limit < 1 || limit > 250 { return nil, 400, "VALIDATION_FAILED", routeError{"invalid limit", "VALIDATION_FAILED", 400} }
		items, _, err := res.db.GetPublicPastes(page, limit)
		if err != nil { return nil, 500, "INTERNAL_ERROR", routeError{"database error", "INTERNAL_ERROR", 500} }
		rows := make([]interface{}, 0, len(items))
		for _, item := range items { rows = append(rows, pasteListMap(item)) }
		return rows, 200, "", nil
	default:
		return nil, 503, "SERVICE_UNAVAILABLE", routeError{"public GET handler is unavailable", "SERVICE_UNAVAILABLE", 503}
	}
}

func intArg(args map[string]interface{}, key string, fallback int) int {
	value, ok := args[key]
	if !ok || value == nil {
		return fallback
	}
	switch number := value.(type) {
	case int:
		return number
	case int32:
		return int(number)
	case int64:
		return int(number)
	case json.Number:
		parsed, err := number.Int64()
		if err == nil {
			return int(parsed)
		}
	}
	return fallback
}

func pasteMap(item *model.Paste) map[string]interface{} {
	var expires interface{}
	if item.ExpiresAt != nil { expires = item.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z07:00") }
	return map[string]interface{}{"id": item.ID, "title": item.Title, "content": item.Content, "language": item.Language,
		"is_link": item.IsLink, "is_public": item.Visibility == 0, "created_at": item.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
		"expires_at": expires, "burn_after_read": item.BurnAfter, "view_count": item.Views}
}

func pasteListMap(item model.PasteListItem) map[string]interface{} {
	var expires interface{}
	if item.ExpiresAt != nil { expires = item.ExpiresAt.UTC().Format("2006-01-02T15:04:05Z07:00") }
	return map[string]interface{}{"id": item.ID, "title": item.Title, "language": item.Language, "content_type": item.ContentType,
		"views": item.Views, "burn_after": item.BurnAfter,
		"created_at": item.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"), "expires_at": expires}
}

func restError(body []byte, status int) (string, string) {
	if status >= 300 && status < 400 { return "REDIRECT", "public GET returned a redirect" }
	var envelope map[string]interface{}
	if json.Unmarshal(body, &envelope) == nil {
		if nested, ok := envelope["error"].(map[string]interface{}); ok {
			code, _ := nested["code"].(string)
			message, _ := nested["message"].(string)
			if code == "" { code = "HTTP_ERROR" }
			if message == "" { message = http.StatusText(status) }
			return code, message
		}
		if code, ok := envelope["code"].(string); ok { return code, http.StatusText(status) }
	}
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "VALIDATION_FAILED", http.StatusText(status)
	case http.StatusUnauthorized:
		return "UNAUTHORIZED", http.StatusText(status)
	case http.StatusForbidden:
		return "FORBIDDEN", http.StatusText(status)
	case http.StatusNotFound:
		return "NOT_FOUND", http.StatusText(status)
	case http.StatusTooManyRequests:
		return "RATE_LIMITED", http.StatusText(status)
	case http.StatusServiceUnavailable:
		return "SERVICE_UNAVAILABLE", http.StatusText(status)
	default:
		return "HTTP_ERROR", http.StatusText(status)
	}
}

func convertResponse(value interface{}, schema map[string]interface{}) interface{} {
	if schema == nil { return value }
	switch item := value.(type) {
	case map[string]interface{}:
		if _, ok := schema["x-graphql-health-checks"]; ok {
			keys := make([]string, 0, len(item))
			for key := range item { keys = append(keys, key) }
			sort.Strings(keys)
			entries := make([]interface{}, 0, len(keys))
			for _, key := range keys { entries = append(entries, map[string]interface{}{"name": key, "status": fmt.Sprint(item[key]), "message": ""}) }
			return entries
		}
		if _, ok := schema["x-graphql-health-stats"]; ok {
			keys := make([]string, 0, len(item))
			for key := range item { keys = append(keys, key) }
			sort.Strings(keys)
			entries := make([]interface{}, 0, len(keys))
			for _, key := range keys { entries = append(entries, map[string]interface{}{"name": key, "value": item[key]}) }
			return entries
		}
		if valueSchema, ok := schema["additionalProperties"].(map[string]interface{}); ok {
			keys := make([]string, 0, len(item))
			for key := range item { keys = append(keys, key) }
			sort.Strings(keys)
			entries := make([]interface{}, 0, len(keys))
			for _, key := range keys { entries = append(entries, map[string]interface{}{"key": key, "value": convertResponse(item[key], valueSchema)}) }
			return entries
		}
		properties, _ := schema["properties"].(map[string]interface{})
		keys := make([]string, 0, len(item))
		for key := range properties { keys = append(keys, key) }
		sort.Strings(keys)
		converted := make(map[string]interface{}, len(properties))
		for _, key := range keys {
			childSchema, _ := properties[key].(map[string]interface{})
			converted[lowerCamel(key)] = convertResponse(item[key], childSchema)
		}
		return converted
	case []interface{}:
		converted := make([]interface{}, len(item))
		itemSchema, _ := schema["items"].(map[string]interface{})
		for index, value := range item { converted[index] = convertResponse(value, itemSchema) }
		return converted
	default:
		return value
	}
}

func lowerCamel(value string) string {
	parts := strings.FieldsFunc(value, func(r rune) bool { return r == '_' || r == '-' || r == ' ' })
	if len(parts) == 0 { return value }
	first := strings.ToLower(parts[0])
	for _, part := range parts[1:] { if part != "" { first += strings.ToUpper(part[:1])+part[1:] } }
	return first
}

func upperCamel(value string) string {
	value = lowerCamel(value)
	if value == "" { return "Value" }
	return strings.ToUpper(value[:1])+value[1:]
}
