package ai

import (
	"encoding/json"
	"math"
	"strings"
	"sync"

	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jsonschema"
	"github.com/aleksandrgradoboev-svg/bismarck-engine/internal/jstext"
)

// Validation and coercion of values by a Schema, through internal/jsonschema,
// the port of pi's pi-schema package.

// ValidationError is a single schema violation: the dotted path of the value
// that failed ("edits.0.oldText", "root" for the value itself) and why.
type ValidationError struct {
	Path    string
	Message string
}

// validators holds the compiled validator of each schema by its JSON text, so
// a schema changed in place gets its own. It starts over when full.
var validators = struct {
	sync.Mutex
	bySchema map[string]*jsonschema.Validator
}{bySchema: map[string]*jsonschema.Validator{}}

const maxValidators = 1024

// validator compiles the schema as pi's getValidator does: the standard
// formats are checked, and a $ref that names nothing (a dangling definition
// in an MCP server's schema) rejects only values at its place.
func (s *Schema) validator() (*jsonschema.Validator, error) {
	raw, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	key := string(raw)
	validators.Lock()
	v := validators.bySchema[key]
	validators.Unlock()
	if v != nil {
		return v, nil
	}
	decoded, err := parseOrdered(raw)
	if err != nil {
		return nil, err
	}
	v, err = jsonschema.Compile(schemaValue(decoded), jsonschema.Options{Formats: jsonschema.Formats, RejectUnresolved: true})
	if err != nil {
		return nil, err
	}
	validators.Lock()
	defer validators.Unlock()
	if len(validators.bySchema) >= maxValidators {
		clear(validators.bySchema)
	}
	validators.bySchema[key] = v
	return v, nil
}

// Coerce returns value coerced towards the schema: numeric strings to
// numbers, a single value to a one-item array, a null for an omitted optional
// property dropped. A value that cannot be coerced stays as it is, and so does
// any value when the schema is malformed. value itself is never modified.
func (s *Schema) Coerce(value any) any {
	v, err := s.validator()
	if err != nil {
		return value
	}
	coerced, err := v.Coerce(schemaValue(value))
	if err != nil {
		return value
	}
	return goValue(coerced)
}

// Check reports whether value satisfies the schema; no value satisfies a
// malformed one.
func (s *Schema) Check(value any) bool {
	v, err := s.validator()
	if err != nil {
		return false
	}
	ok, err := v.Check(schemaValue(value))
	return ok && err == nil
}

// ValidationErrors are value's violations of the schema, one per failing
// keyword. It takes any value, where ValidateToolArguments takes an object:
// for tool arguments that are not one, which pi validates as they are. A
// malformed schema is reported as a violation of the root.
func (s *Schema) ValidationErrors(value any) []ValidationError {
	v, err := s.validator()
	if err == nil {
		var errs []jsonschema.Error
		if errs, err = v.Errors(schemaValue(value)); err == nil {
			return validationErrors(errs)
		}
	}
	return []ValidationError{{Path: "root", Message: err.Error()}}
}

func validationErrors(errs []jsonschema.Error) []ValidationError {
	var out []ValidationError
	for _, e := range errs {
		out = append(out, ValidationError{Path: formatValidationPath(e.Path), Message: e.Message})
	}
	return out
}

// formatValidationPath is a JSON Pointer as the dotted path the model sees:
// /edits/0/oldText is edits.0.oldText.
func formatValidationPath(pointer string) string {
	if pointer == "" {
		return "root"
	}
	segments := strings.Split(pointer[1:], "/")
	for i, segment := range segments {
		segments[i] = strings.ReplaceAll(strings.ReplaceAll(segment, "~1", "/"), "~0", "~")
	}
	return strings.Join(segments, ".")
}

// schemaValue is a decoded JSON value as jsonschema reads it. A map has no
// order of its own and lists its keys as JavaScript would list them added
// alphabetically.
func schemaValue(value any) any {
	switch v := value.(type) {
	case nil, bool, string, float64:
		return v
	case json.Number:
		return jstext.Number(v)
	case int:
		return float64(v)
	case []any:
		if v == nil {
			return nil
		}
		items := make([]any, len(v))
		for i, item := range v {
			items[i] = schemaValue(item)
		}
		return &jsonschema.Array{Items: items}
	case OrderedObject:
		object := jsonschema.NewObject(len(v))
		for _, f := range v {
			object.Set(f.Key, schemaValue(f.Value))
		}
		return object
	case map[string]any:
		if v == nil {
			return nil
		}
		object := jsonschema.NewObject(len(v))
		for _, key := range jstext.SortedKeys(v) {
			object.Set(key, schemaValue(v[key]))
		}
		return object
	}
	// Any other Go value is what its JSON says.
	raw, err := json.Marshal(value)
	if err != nil {
		return &jsonschema.Opaque{Value: value}
	}
	decoded, err := parseOrdered(raw)
	if err != nil {
		return &jsonschema.Opaque{Value: value}
	}
	return schemaValue(decoded)
}

// goValue is a jsonschema value in encoding/json's shapes.
func goValue(value any) any {
	switch v := value.(type) {
	case float64:
		if v == 0 {
			return math.Abs(v) // JSON.stringify writes negative zero as 0
		}
	case *jsonschema.Array:
		items := make([]any, len(v.Items))
		for i, item := range v.Items {
			items[i] = goValue(item)
		}
		return items
	case *jsonschema.Object:
		object := make(map[string]any, len(v.Keys()))
		for _, key := range v.Keys() {
			member, _ := v.Get(key)
			object[key] = goValue(member)
		}
		return object
	case *jsonschema.Opaque:
		return v.Value
	}
	return value
}

// deepCopy copies a decoded JSON value, the order of its objects included.
func deepCopy(value any) any {
	switch v := value.(type) {
	case nil, bool, string, float64:
		return v
	case []any:
		if v == nil {
			return v
		}
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = deepCopy(item)
		}
		return out
	case map[string]any:
		if v == nil {
			return v
		}
		out := make(map[string]any, len(v))
		for key, member := range v {
			out[key] = deepCopy(member)
		}
		return out
	case OrderedObject:
		if v == nil {
			return v
		}
		out := make(OrderedObject, len(v))
		for i, f := range v {
			out[i] = OrderedField{Key: f.Key, Value: deepCopy(f.Value)}
		}
		return out
	}
	return goValue(schemaValue(value))
}
