package registry

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/markmals/hangar"
)

//go:embed schemas.json
var localSchemasJSON []byte

const (
	componentRef = "#/components/schemas/"
	defsRef      = "#/$defs/"
	dialect      = "https://json-schema.org/draft/2020-12/schema"
)

// schemaSet is every named schema a command result can use: openapi.yaml's
// components, converted from OpenAPI 3.0 to JSON Schema, and schemas.json.
type schemaSet struct {
	components map[string]map[string]any
	local      map[string]map[string]any
}

// schemas parses the embedded documents once. They are build inputs, so a
// parse failure is a broken build, which the registry's tests report.
var schemas = sync.OnceValue(func() schemaSet {
	set, err := loadSchemas(hangar.OpenAPI, localSchemasJSON)
	if err != nil {
		panic(err)
	}
	return set
})

func (s schemaSet) lookup(name string) (map[string]any, bool) {
	if schema, ok := s.local[name]; ok {
		return deepCopy(schema).(map[string]any), true
	}
	if schema, ok := s.components[name]; ok {
		return deepCopy(schema).(map[string]any), true
	}
	return nil, false
}

// OutputSchema is the JSON Schema of what the command prints on stdout,
// self-contained: every schema it references is under $defs.
func OutputSchema(c Command) (map[string]any, error) {
	set := schemas()
	root, err := set.output(c)
	if err != nil {
		return nil, err
	}
	return set.document(root)
}

// ErrorSchema is the JSON Schema of the error envelope every failure prints.
func ErrorSchema() map[string]any {
	set := schemas()
	envelope, _ := set.lookup("ErrorEnvelope")
	doc, err := set.document(envelope)
	if err != nil {
		panic(err)
	}
	return doc
}

func (s schemaSet) output(c Command) (map[string]any, error) {
	base, ok := s.lookup(c.Result)
	if !ok {
		return nil, fmt.Errorf("no schema named %q in openapi.yaml or schemas.json", c.Result)
	}
	switch {
	case c.Runs != Host:
		return base, nil
	case !c.Fanout:
		return withHost(base), nil
	default:
		return s.hostItems(base)
	}
}

// hostItems wraps a fanout read's result: a page's items, or the one object
// each host returns, each labeled with its host.
func (s schemaSet) hostItems(base map[string]any) (map[string]any, error) {
	wrapper, _ := s.lookup("HostItems")
	properties := wrapper["properties"].(map[string]any)
	item := base
	if isPage(base) {
		ref, _ := base["properties"].(map[string]any)["items"].(map[string]any)["items"].(map[string]any)["$ref"].(string)
		resolved, ok := s.lookup(strings.TrimPrefix(ref, componentRef))
		if !ok {
			return nil, fmt.Errorf("page items %q do not resolve", ref)
		}
		item = resolved
		wrapper["required"] = append(wrapper["required"].([]any), "hasMore", "nextCursor")
	} else {
		delete(properties, "hasMore")
		delete(properties, "nextCursor")
	}
	properties["items"] = map[string]any{"type": "array", "items": withHost(item)}
	return wrapper, nil
}

func isPage(schema map[string]any) bool {
	properties, _ := schema["properties"].(map[string]any)
	for _, key := range []string{"items", "hasMore", "nextCursor"} {
		if _, ok := properties[key]; !ok {
			return false
		}
	}
	return true
}

func withHost(schema map[string]any) map[string]any {
	properties, _ := schema["properties"].(map[string]any)
	if properties == nil {
		properties = map[string]any{}
		schema["properties"] = properties
	}
	properties["host"] = map[string]any{"type": "string", "description": "The host the result came from."}
	required, _ := schema["required"].([]any)
	schema["required"] = append([]any{"host"}, required...)
	return schema
}

// document gathers every schema root references, transitively, under $defs
// and points the references there.
func (s schemaSet) document(root map[string]any) (map[string]any, error) {
	defs := map[string]any{}
	pending := refs(root, nil)
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		if _, done := defs[name]; done {
			continue
		}
		schema, ok := s.lookup(name)
		if !ok {
			return nil, fmt.Errorf("reference to %q does not resolve", name)
		}
		defs[name] = schema
		pending = refs(schema, pending)
	}
	retarget(root)
	for _, schema := range defs {
		retarget(schema)
	}
	root["$schema"] = dialect
	if len(defs) > 0 {
		root["$defs"] = defs
	}
	return root, nil
}

func refs(node any, found []string) []string {
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok && strings.HasPrefix(ref, componentRef) {
			found = append(found, strings.TrimPrefix(ref, componentRef))
		}
		for _, key := range sortedKeys(v) {
			found = refs(v[key], found)
		}
	case []any:
		for _, value := range v {
			found = refs(value, found)
		}
	}
	return found
}

func retarget(node any) {
	switch v := node.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok && strings.HasPrefix(ref, componentRef) {
			v["$ref"] = defsRef + strings.TrimPrefix(ref, componentRef)
		}
		for _, value := range v {
			retarget(value)
		}
	case []any:
		for _, value := range v {
			retarget(value)
		}
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func deepCopy(node any) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, value := range v {
			out[key] = deepCopy(value)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, value := range v {
			out[i] = deepCopy(value)
		}
		return out
	default:
		return v
	}
}
