package responses

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
)

// nativeSchema converts only schemas that can be represented without losing a
// constraint. The caller uses parametersJsonSchema/responseJsonSchema otherwise.
// Unlike removing unknown keys, the fallback also preserves recursive $defs,
// numeric enum values, boolean schemas and JSON Schema-specific conditionals.
func nativeSchema(value any) (Object, bool) {
	return nativeSchemaAt(value, true)
}

func nativeSchemaAt(value any, root bool) (Object, bool) {
	s, ok := asObject(value)
	if !ok {
		return nil, false
	}
	out := Object{}
	for k, v := range s {
		switch k {
		case "$comment", "examples", "readOnly", "writeOnly", "deprecated":
			// Annotation-only keys do not constrain accepted arguments.
			continue
		case "type":
			if t, ok := v.(string); ok {
				switch t {
				case "string", "number", "integer", "boolean", "array", "object", "null":
					out["type"] = strings.ToUpper(t)
				default:
					return nil, false
				}
			} else if types, ok := v.([]any); ok {
				if _, hasEnum := s["enum"]; hasEnum {
					return nil, false
				}
				var t string
				for _, tv := range types {
					name, ok := tv.(string)
					if !ok {
						return nil, false
					}
					if name == "null" {
						out["nullable"] = true
						continue
					}
					if t != "" {
						return nil, false
					}
					t = name
				}
				if t == "" {
					t = "null"
					delete(out, "nullable")
				}
				converted, ok := nativeSchemaAt(Object{"type": t}, false)
				if !ok {
					return nil, false
				}
				for k, v := range converted {
					out[k] = v
				}
			} else {
				return nil, false
			}
		case "properties", "$defs", "definitions":
			if k != "properties" && !root {
				return nil, false
			}
			if k == "$defs" {
				if _, duplicate := s["definitions"]; duplicate {
					return nil, false
				}
			}
			props, ok := asObject(v)
			if !ok {
				return nil, false
			}
			dest := Object{}
			for name, child := range props {
				converted, ok := nativeSchemaAt(child, false)
				if !ok {
					return nil, false
				}
				dest[name] = converted
			}
			if k == "properties" {
				out[k] = dest
			} else {
				out["defs"] = dest
			}
		case "$ref":
			reference, ok := v.(string)
			if !ok {
				return nil, false
			}
			reference = strings.Replace(reference, "#/$defs/", "#/defs/", 1)
			reference = strings.Replace(reference, "#/definitions/", "#/defs/", 1)
			if !strings.HasPrefix(reference, "#/defs/") || strings.Contains(strings.TrimPrefix(reference, "#/defs/"), "/") {
				return nil, false
			}
			out["ref"] = reference
		case "items", "not":
			converted, ok := nativeSchemaAt(v, false)
			if !ok {
				return nil, false
			}
			out[k] = converted
		case "oneOf", "anyOf", "allOf", "prefixItems":
			list, ok := v.([]any)
			if !ok {
				return nil, false
			}
			converted := make([]Object, 0, len(list))
			for _, child := range list {
				item, ok := nativeSchemaAt(child, false)
				if !ok {
					return nil, false
				}
				converted = append(converted, item)
			}
			out[k] = converted
		case "enum":
			values, ok := v.([]any)
			if !ok {
				if a, yes := v.([]string); yes {
					out[k] = a
					continue
				}
				return nil, false
			}
			for _, val := range values {
				if _, ok := val.(string); !ok {
					return nil, false
				}
			}
			out[k] = values
		case "additionalProperties":
			if b, ok := v.(bool); ok {
				out[k] = b
			} else if child, ok := nativeSchemaAt(v, false); ok {
				out["additionalPropertiesSchema"] = child
			} else {
				return nil, false
			}
		case "format", "title", "description", "nullable", "default", "required", "minItems", "maxItems", "minProperties", "maxProperties", "minimum", "maximum", "minLength", "maxLength", "pattern", "propertyOrdering", "example":
			out[k] = protocol.Clone(v)
		default:
			return nil, false
		}
	}
	return out, true
}

func schemasEqual(a, b any) bool {
	aa, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return string(aa) == string(bb)
}

// semanticItemHash tolerates SDK rewrites of status, annotations and JSON
// whitespace, but never silently replaces edited visible content with a signed
// capsule's original contents.
func semanticItemHash(item Object) (string, error) {
	var semantic Object
	switch kind := str(item["type"]); kind {
	case "message", "":
		parts, err := contentParts(item["content"], "input.content")
		if err != nil {
			return "", err
		}
		semantic = Object{"type": "message", "role": item["role"], "parts": parts}
	case "function_call":
		args, err := arguments(item["arguments"], "input.arguments")
		if err != nil {
			return "", err
		}
		semantic = Object{"type": "function_call", "call_id": item["call_id"], "name": item["name"], "args": args}
	default:
		return "", nil
	}
	data, err := json.Marshal(semantic)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}
