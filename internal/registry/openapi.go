package registry

import (
	"encoding/json"
	"fmt"

	"go.yaml.in/yaml/v4"
)

func loadSchemas(openapi, local []byte) (schemaSet, error) {
	var api struct {
		Components struct {
			Schemas map[string]any `yaml:"schemas"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(openapi, &api); err != nil {
		return schemaSet{}, fmt.Errorf("openapi.yaml: %w", err)
	}
	var file struct {
		Schemas map[string]map[string]any `json:"schemas"`
	}
	if err := json.Unmarshal(local, &file); err != nil {
		return schemaSet{}, fmt.Errorf("schemas.json: %w", err)
	}
	set := schemaSet{components: map[string]map[string]any{}, local: file.Schemas}
	for name, schema := range api.Components.Schemas {
		converted, ok := fromOpenAPI(schema).(map[string]any)
		if !ok {
			return schemaSet{}, fmt.Errorf("openapi.yaml: schema %s is not an object", name)
		}
		set.components[name] = converted
	}
	return set, nil
}

// fromOpenAPI rewrites OpenAPI 3.0's `nullable` into JSON Schema: a typed
// schema gains the null type, and a type-less wrapper (`allOf` with one
// reference, which is how OpenAPI 3.0 makes a reference nullable) becomes a
// choice between null and the reference.
func fromOpenAPI(node any) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, value := range v {
			if key != "nullable" {
				out[key] = fromOpenAPI(value)
			}
		}
		if v["nullable"] == true {
			allowNull(out)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, value := range v {
			out[i] = fromOpenAPI(value)
		}
		return out
	default:
		return v
	}
}

func allowNull(schema map[string]any) {
	if t, ok := schema["type"].(string); ok {
		schema["type"] = []any{t, "null"}
		if enum, ok := schema["enum"].([]any); ok {
			schema["enum"] = append(enum, nil)
		}
		return
	}
	choices := []any{map[string]any{"type": "null"}}
	if all, ok := schema["allOf"].([]any); ok && len(all) == 1 {
		delete(schema, "allOf")
		schema["oneOf"] = append(choices, all[0])
		return
	}
	inner := map[string]any{}
	for key, value := range schema {
		if key != "description" {
			inner[key] = value
			delete(schema, key)
		}
	}
	schema["oneOf"] = append(choices, inner)
}
