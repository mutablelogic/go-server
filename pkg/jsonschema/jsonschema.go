package jsonschema

import (
	"bytes"
	"encoding"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	// Packages
	upstream "github.com/google/jsonschema-go/jsonschema"
	uuid "github.com/google/uuid"
	types "github.com/mutablelogic/go-server/pkg/types"
)

///////////////////////////////////////////////////////////////////////////////
// TYPES

// Schemer is a type which gives its own schema, wherever it's used, such
// as one with its own MarshalJSON, whose JSON isn't what its fields say.
// Its schema replaces the one its fields would have, and isn't enriched by
// struct tags, though a field of the type has its own tags, such as help.
// Its value, or a pointer to it, is the zero value, when JSONSchema is
// called.
type Schemer interface {
	JSONSchema() *Schema
}

type Schema struct {
	upstream.Schema
	resolved *upstream.Resolved
}

///////////////////////////////////////////////////////////////////////////////
// GLOBALS

var schemaCache sync.Map // reflect.Type -> *Schema

// durationType is the reflect.Type for time.Duration, used to detect duration
// fields and represent them as JSON strings rather than integers.
var durationType = reflect.TypeFor[time.Duration]()

// timeType is the reflect.Type for time.Time, used to detect time fields
// and represent them as JSON strings with format "date-time".
var timeType = reflect.TypeFor[time.Time]()

// uuidType is the reflect.Type for uuid.UUID, used to detect UUID fields
// and represent them as JSON strings with format "uuid".
var uuidType = reflect.TypeFor[uuid.UUID]()

// urlType is the reflect.Type for url.URL, used to detect URL fields
// and represent them as JSON strings with format "uri".
var urlType = reflect.TypeFor[url.URL]()

// jsonType is the reflect.Type for json.RawMessage, used to detect JSON fields
// and represent them as any JSON value.
var jsonType = reflect.TypeFor[json.RawMessage]()

// dataType is the reflect.Type for []byte, used to detect binary payload fields
// and represent them as JSON strings with format "byte".
var dataType = reflect.TypeFor[[]byte]()

// fileType is the reflect.Type for types.File, a file uploaded in a
// multipart form, used to represent it as a JSON string with format "binary",
// as OpenAPI describes a file.
var fileType = reflect.TypeFor[types.File]()

// jsonMarshalerType is used to detect named []byte types like json.RawMessage
// that marshal as embedded JSON rather than base64-encoded bytes.
var jsonMarshalerType = reflect.TypeFor[json.Marshaler]()

// jsonMarshalerToType is json.Marshaler's equivalent in encoding/json/v2
var jsonMarshalerToType = reflect.TypeFor[jsonv2.MarshalerTo]()

// textMarshalerType and textUnmarshalerType are used to detect types which are
// encoded as text, and so as JSON strings
var (
	textMarshalerType   = reflect.TypeFor[encoding.TextMarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
)

// schemerType is used to detect types which give their own schema
var schemerType = reflect.TypeFor[Schemer]()

///////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS

// Validate validates a JSON value against the schema. The data must be valid JSON.
// It returns nil if validation succeeds, or an error describing the failures.
func (s *Schema) Validate(data json.RawMessage) error {
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	return s.resolved.Validate(v)
}

// Decode unmarshals data into v, applies schema defaults for any missing fields,
// then validates the result. v must be a non-nil pointer; it may point to a
// struct (in which case schema defaults are applied for missing fields), a
// primitive (string, bool, numeric), a slice, or a *time.Duration, which can
// be a duration string, such as "5s", or integer nanoseconds.
func (s *Schema) Decode(data json.RawMessage, v any) error {
	// Decode with exact numbers, so integers larger than 2^53 are validated
	// and decoded with their precision
	instance, err := decodeExact(data)
	if err != nil {
		return err
	}
	// For objects, use a map[string]any intermediate so ApplyDefaults can fill
	// in defaults and Validate can accept the value (it rejects structs).
	if m, ok := instance.(map[string]any); ok {
		if err := s.resolved.ApplyDefaults(&m); err != nil {
			return err
		}
		if err := s.resolved.Validate(m); err != nil {
			return err
		}
		// Re-encode the enriched map and decode into the typed target.
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		return unmarshal(b, v)
	}
	// For primitives and arrays, validate directly then decode into target.
	if err := s.resolved.Validate(instance); err != nil {
		return err
	}
	return unmarshal(data, v)
}

// FromJSON parses a JSON Schema document and returns a resolved *Schema ready
// for use with Validate and Decode. Unlike For[T](), the result is not cached
// since there is no type key to cache against.
func FromJSON(data json.RawMessage) (*Schema, error) {
	var s upstream.Schema
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	res := &Schema{s, nil}
	resolved, err := res.Resolve(nil)
	if err != nil {
		return nil, err
	}
	res.resolved = resolved
	return res, nil
}

// For generates a JSON Schema for the given type T, enriches it with struct
// tag annotations, resolves any $ref references, and caches the result.
// Subsequent calls for the same type return the cached schema at no cost.
func For[T any]() (*Schema, error) {
	t := reflect.TypeFor[T]()
	if v, ok := schemaCache.Load(t); ok {
		return v.(*Schema), nil
	}
	// The types which give their own schema are used as they are, rather
	// than inferred, and the schema is copied, so no use shares a value
	own, err := ownSchemas(t)
	if err != nil {
		return nil, err
	}
	s, err := upstream.For[T](&upstream.ForOptions{TypeSchemas: own})
	if err != nil {
		return nil, err
	}
	if s, err = deepCopy(s); err != nil {
		return nil, err
	}
	// enrichSchema only applies to struct types; skip for primitives, slices, etc.
	ft := t
	for ft.Kind() == reflect.Pointer {
		ft = ft.Elem()
	}
	if applySpecialTypeSchema(s, ft) {
		// Special native types override the upstream schema shape.
	} else if ft.Kind() == reflect.Struct {
		if err := enrichSchema(s, t); err != nil {
			return nil, err
		}
	} else if ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
		// T itself is a slice/array (e.g. a named "type FooList []Foo"), not a
		// field of some enriched struct - enrichArrayItems is otherwise only
		// reached via enrichSchema for slice-typed fields, so without this
		// branch a top-level slice type's element schema never gets its
		// struct tag annotations (help, example, etc.) applied.
		if err := enrichArrayItems(s, ft); err != nil {
			return nil, err
		}

		// As with slice-typed fields (see enrichSchema), the upstream library
		// adds "null" because Go slices have a nil zero value, but a JSON API
		// returns an absent list as [], never null - and a schema advertising
		// "null" as a possibility leads tooling (e.g. example generators) to
		// treat null as a valid, even preferred, response shape.
		removeNullType(s)
	} else if ft.Kind() == reflect.Map {
		// T itself is a map, so enrich the schema for its values
		if err := enrichMapValues(s, ft); err != nil {
			return nil, err
		}
	}
	res := &Schema{*s, nil}
	resolved, err := res.Resolve(nil)
	if err != nil {
		return nil, err
	}
	res.resolved = resolved

	// Store in cache
	schemaCache.Store(t, res)

	// Return the enriched schema
	return res, nil
}

// MustFor is like [For] but panics if schema generation fails.
func MustFor[T any]() *Schema {
	s, err := For[T]()
	if err != nil {
		panic(fmt.Sprintf("jsonschema.MustFor: %v", err))
	}
	return s
}

// Property returns the schema for the named property, or nil if the property
// is not present. The returned schema wraps the upstream property schema;
// it is not resolved and should only be used for schema generation, not
// for Validate or Decode.
func (s *Schema) Property(name string) *Schema {
	if prop, ok := s.Properties[name]; ok {
		return &Schema{Schema: *prop}
	}
	return nil
}

///////////////////////////////////////////////////////////////////////////////
// PRIVATE METHODS

func enrichSchema(s *upstream.Schema, t reflect.Type) error {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)

		// Skip if the field is unexported or has a json tag that excludes it.
		jsonName := jsonFieldName(field)
		if jsonName == "-" || jsonName == "" {
			continue
		}

		// Dereference pointer types once for type-based tag dispatch.
		ft := field.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}

		// Anonymous embedded structs are flattened by the upstream schema generator,
		// so recurse into the parent schema to enrich their promoted fields.
		if field.Anonymous && ft.Kind() == reflect.Struct {
			if err := enrichSchema(s, ft); err != nil {
				return err
			}
			continue
		}

		// Look up the property in the schema. If it's not present, skip it.
		prop := s.Properties[jsonName]
		if prop == nil {
			continue
		}

		special := applySpecialTypeSchema(prop, ft)

		// The enum of a slice or array applies to its items, which are the
		// values, rather than to the slice itself
		if vals := parseEnumTag(field.Tag.Get("enum")); len(vals) > 0 {
			if (ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array) && prop.Items != nil {
				prop.Items.Enum = vals
			} else {
				prop.Enum = vals
			}
		}
		if v := field.Tag.Get("format"); v != "" {
			prop.Format = v
		}

		// Parse the "default" tag according to the field's type, and set the schema default if successful.
		if v := field.Tag.Get("default"); v != "" {
			if raw := marshalDefault(field.Type, v); raw != nil {
				prop.Default = raw
			}
		}

		// Default to the "help" tag if Description is not already set.
		if prop.Description == "" {
			prop.Description = field.Tag.Get("help")
		}

		// required / optional via kong standalone tags.
		// A field with a default is implicitly optional (ApplyDefaults only fills
		// in non-required fields), unless explicitly tagged required:"".
		_, isExplicitRequired := field.Tag.Lookup("required")
		_, isExplicitOptional := field.Tag.Lookup("optional")
		hasDefault := prop.Default != nil
		if isExplicitOptional || (hasDefault && !isExplicitRequired) {
			s.Required = removeString(s.Required, jsonName)
		} else if isExplicitRequired {
			s.Required = appendUnique(s.Required, jsonName)
		}

		// A pointer field that is required (explicitly or by upstream default)
		// must not allow null: remove "null" from Types.
		if field.Type.Kind() == reflect.Pointer {
			isRequired := false
			for _, r := range s.Required {
				if r == jsonName {
					isRequired = true
					break
				}
			}
			if isRequired {
				removeNullType(prop)
			}
		}

		// Slice fields should not allow null. The upstream library adds "null"
		// because Go slices have a nil zero value, but in JSON APIs an absent
		// slice is omitted or [], never null.
		if ft.Kind() == reflect.Slice {
			removeNullType(prop)
		}

		if v := field.Tag.Get("min"); v != "" {
			applyMin(prop, ft, v)
		}
		if v := field.Tag.Get("max"); v != "" {
			applyMax(prop, ft, v)
		}
		if _, ok := field.Tag.Lookup("deprecated"); ok {
			prop.Deprecated = true
		}
		if v := field.Tag.Get("pattern"); v != "" {
			prop.Pattern = v
		}
		if _, ok := field.Tag.Lookup("readonly"); ok {
			prop.ReadOnly = true
		}
		if v := field.Tag.Get("example"); v != "" {
			var parsed any
			if err := json.Unmarshal([]byte(v), &parsed); err == nil && !isTextType(ft) {
				prop.Examples = append(prop.Examples, parsed)
			} else if raw := marshalDefault(field.Type, v); raw != nil {
				var decoded any
				if err := json.Unmarshal(raw, &decoded); err == nil {
					prop.Examples = append(prop.Examples, decoded)
				}
			}
		}

		// If the field's type is a struct or pointer to struct, recursively enrich it.
		if !special && ft.Kind() == reflect.Struct {
			if err := enrichSchema(prop, ft); err != nil {
				return err
			}
		} else if !special && (ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array) {
			if err := enrichArrayItems(prop, ft); err != nil {
				return err
			}
		} else if !special && ft.Kind() == reflect.Map {
			if err := enrichMapValues(prop, ft); err != nil {
				return err
			}
		}
	}

	// Return success
	return nil
}

func enrichArrayItems(prop *upstream.Schema, t reflect.Type) error {
	elem := t.Elem()
	isPointer := false
	for elem.Kind() == reflect.Pointer {
		isPointer = true
		elem = elem.Elem()
	}

	// A slice of pointers (e.g. []*Format) gets "null" added to each item's
	// schema because a *Format can be nil - but a JSON array representing a
	// dynamically-sized list never actually contains null placeholders for
	// its elements, so left in, it leads tooling (e.g. example generators)
	// to render a null element instead of a real one.
	if prop.Items != nil {
		if err := enrichValue(prop.Items, elem); err != nil {
			return err
		}
		if isPointer {
			removeNullType(prop.Items)
		}
	}
	for _, item := range prop.ItemsArray {
		if item == nil {
			continue
		}
		if err := enrichValue(item, elem); err != nil {
			return err
		}
		if isPointer {
			removeNullType(item)
		}
	}

	return nil
}

// enrichMapValues enriches the schema for the values of a map, which the
// upstream library describes with additionalProperties. Unlike slice items, a
// nil pointer value is kept in a map, and encoded as null, so the value schema
// allows null.
func enrichMapValues(prop *upstream.Schema, t reflect.Type) error {
	if prop.AdditionalProperties == nil {
		return nil
	}
	elem := t.Elem()
	isPointer := false
	for elem.Kind() == reflect.Pointer {
		isPointer = true
		elem = elem.Elem()
	}
	if err := enrichValue(prop.AdditionalProperties, elem); err != nil {
		return err
	}
	if isPointer {
		addNullType(prop.AdditionalProperties)
	}
	return nil
}

// enrichValue enriches the schema for a slice item or map value of type t,
// which is not a pointer: special types replace the upstream schema, struct
// tags are applied to structs, and slices and maps are enriched recursively.
func enrichValue(s *upstream.Schema, t reflect.Type) error {
	if applySpecialTypeSchema(s, t) {
		return nil
	}
	switch t.Kind() {
	case reflect.Struct:
		return enrichSchema(s, t)
	case reflect.Slice, reflect.Array:
		return enrichArrayItems(s, t)
	case reflect.Map:
		return enrichMapValues(s, t)
	default:
		return nil
	}
}

func applySpecialTypeSchema(s *upstream.Schema, t reflect.Type) bool {
	// A type which gives its own schema, which For gave upstream, is used
	// as it is, with a field's description, rather than enriched
	if isSchemer(t) {
		return true
	}
	switch t {
	case durationType:
		// time.Duration is encoded by encoding/json as integer nanoseconds,
		// and decoded from a duration string, such as "5s", or nanoseconds.
		resetToDurationSchema(s)
		return true
	case timeType:
		// time.Time is represented as an RFC3339 string.
		resetToScalarStringSchema(s, "date-time")
		return true
	case uuidType:
		// uuid.UUID is represented as a uuid string.
		resetToScalarStringSchema(s, "uuid")
		return true
	case urlType:
		// url.URL is represented as a URI string.
		resetToScalarStringSchema(s, "uri")
		return true
	case jsonType:
		// json.RawMessage is embedded JSON, so may be any JSON value.
		resetToAnySchema(s)
		return true
	case dataType:
		// []byte is represented as a byte-format string.
		resetToScalarStringSchema(s, "byte")
		return true
	case fileType:
		// types.File is a file in a multipart form, which OpenAPI describes
		// as a binary-format string.
		resetToScalarStringSchema(s, "binary")
		return true
	default:
		if isUUIDLikeType(t) {
			resetToScalarStringSchema(s, "uuid")
			return true
		}
		if isJSONBytesType(t) {
			resetToAnySchema(s)
			return true
		}
		if isDurationLikeType(t) {
			resetToScalarStringSchema(s, "duration")
			return true
		}
		// A type which is encoded as text is a string. For gave upstream its
		// schema, unless it's embedded in a struct too.
		if isTextType(t) {
			resetToTextSchema(s)
			return true
		}
		return false
	}
}

// isSchemer returns whether the type, or a pointer to it, gives its own
// schema, as a Schemer
func isSchemer(t reflect.Type) bool {
	return t.Kind() != reflect.Interface && (t.Implements(schemerType) || reflect.PointerTo(t).Implements(schemerType))
}

// isTextType returns whether the type is encoded as text, with MarshalText and
// UnmarshalText, so it's a JSON string, whatever its kind. MarshalJSON is used
// before MarshalText, so a type, or a pointer to it, with both isn't. Nor is one
// whose MarshalText has a pointer receiver, as it's not used for every value, or
// which has no UnmarshalText, as it's decoded as its kind.
func isTextType(t reflect.Type) bool {
	if t.Kind() == reflect.Interface || !t.Implements(textMarshalerType) {
		return false
	}
	// A pointer has the methods of its type too
	pointer := reflect.PointerTo(t)
	return pointer.Implements(textUnmarshalerType) &&
		!pointer.Implements(jsonMarshalerType) && !pointer.Implements(jsonMarshalerToType)
}

// ownSchemas returns the schemas of the types which give their own, or
// which are encoded as text, which the type is, or has, in its fields,
// slices, arrays, maps and pointers, by type, without pointers, as
// upstream's TypeSchemas has them. These types aren't looked into, so their
// fields needn't be inferable.
//
// A type which is encoded as text and is embedded in a struct isn't one of
// them, as the struct has its fields, and upstream only takes the schema of
// an object for it. applySpecialTypeSchema makes it a string elsewhere.
func ownSchemas(t reflect.Type) (map[reflect.Type]*upstream.Schema, error) {
	type visit struct {
		reflect.Type
		embedded bool
	}
	result := make(map[reflect.Type]*upstream.Schema)
	seen := make(map[visit]bool)
	var embedded []reflect.Type
	var walk func(reflect.Type, bool) error
	walk = func(t reflect.Type, isEmbedded bool) error {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if seen[visit{t, isEmbedded}] {
			return nil
		}
		seen[visit{t, isEmbedded}] = true
		if isSchemer(t) {
			schema, err := ownSchema(t)
			if err != nil {
				return err
			} else if schema != nil {
				result[t] = schema
				return nil
			}
		}
		if isTextType(t) {
			if !isEmbedded {
				result[t] = &upstream.Schema{Type: "string"}
				return nil
			}
			embedded = append(embedded, t)
		}
		switch t.Kind() {
		case reflect.Struct:
			for i := 0; i < t.NumField(); i++ {
				if field := t.Field(i); field.IsExported() || field.Anonymous {
					if err := walk(field.Type, field.Anonymous); err != nil {
						return err
					}
				}
			}
		case reflect.Slice, reflect.Array:
			return walk(t.Elem(), false)
		case reflect.Map:
			if err := walk(t.Key(), false); err != nil {
				return err
			}
			return walk(t.Elem(), false)
		}
		return nil
	}
	if err := walk(t, false); err != nil {
		return nil, err
	}
	for _, t := range embedded {
		delete(result, t)
	}
	return result, nil
}

// ownSchema returns a deep copy of the schema which the type gives, or a
// pointer to it does, as a Schemer, or nil. Its local references, to its
// own definitions, would point elsewhere where it's used, so they're an
// error.
func ownSchema(t reflect.Type) (*upstream.Schema, error) {
	value := reflect.New(t)
	if t.Implements(schemerType) {
		value = value.Elem()
	}
	schema := value.Interface().(Schemer).JSONSchema()
	if schema == nil {
		return nil, nil
	}
	copied, err := deepCopy(&schema.Schema)
	if err != nil {
		return nil, fmt.Errorf("jsonschema: %v's own schema: %w", t, err)
	}
	if hasLocalReferences(copied) {
		return nil, fmt.Errorf("jsonschema: %v's own schema has local references, or definitions, which wouldn't be where it's used", t)
	}
	return copied, nil
}

// deepCopy returns a copy of the schema which shares nothing with it, such
// as its enum, examples or constraints
func deepCopy(s *upstream.Schema) (*upstream.Schema, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var copied upstream.Schema
	if err := json.Unmarshal(data, &copied); err != nil {
		return nil, err
	}
	return &copied, nil
}

// hasLocalReferences returns whether the schema, or one within it, has a
// local reference, or definitions, from its JSON, which has every schema
// within it
func hasLocalReferences(s *upstream.Schema) bool {
	data, err := json.Marshal(s)
	if err != nil {
		return false
	}
	var tree any
	if err := json.Unmarshal(data, &tree); err != nil {
		return false
	}
	var walk func(node any, property bool) bool
	walk = func(node any, property bool) bool {
		switch node := node.(type) {
		case map[string]any:
			for key, value := range node {
				// The names of properties aren't keywords
				if !property {
					if ref, ok := value.(string); ok && key == "$ref" && strings.HasPrefix(ref, "#") {
						return true
					} else if key == "$defs" || key == "definitions" {
						return true
					}
				}
				if walk(value, !property && (key == "properties" || key == "patternProperties")) {
					return true
				}
			}
		case []any:
			for _, value := range node {
				if walk(value, false) {
					return true
				}
			}
		}
		return false
	}
	return walk(tree, false)
}

func isUUIDLikeType(t reflect.Type) bool {
	return t.Kind() == reflect.Array &&
		uuidType.Kind() == reflect.Array &&
		t.Len() == uuidType.Len() &&
		t.Elem() == uuidType.Elem() &&
		t.ConvertibleTo(uuidType)
}

func isJSONBytesType(t reflect.Type) bool {
	return t != dataType && t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 && t.Implements(jsonMarshalerType)
}

// isDurationLikeType reports whether t is a named type derived from
// time.Duration (e.g. `type Foo time.Duration`) that provides its own JSON
// encoding - many packages define a local duration type this way rather
// than exposing time.Duration on the wire directly, typically to render it
// as a duration string via a custom MarshalJSON. Requiring both the exact
// underlying kind and a custom Marshaler (rather than just Kind==Int64,
// which any unrelated int64 type would trivially satisfy via
// ConvertibleTo) keeps this from misfiring on arbitrary int64 fields that
// have nothing to do with durations.
func isDurationLikeType(t reflect.Type) bool {
	return t != durationType &&
		t.Kind() == reflect.Int64 &&
		t.ConvertibleTo(durationType) &&
		t.Implements(jsonMarshalerType)
}

// resetToDurationSchema sets the schema to a duration, which is integer
// nanoseconds, as encoding/json encodes a time.Duration, or a duration
// string, such as "5s", which Decode accepts
func resetToDurationSchema(s *upstream.Schema) {
	// Keep null, such as for a pointer to a duration: a required field
	// removes it afterwards
	nullable := s.Type == "null" || slices.Contains(s.Types, "null")
	resetToAnySchema(s)
	s.Types = []string{"integer", "string"}
	if nullable {
		s.Types = []string{"null", "integer", "string"}
	}
	s.Format = "duration"
}

// resetToTextSchema sets the schema to a string, and keeps null, such as for
// a pointer, as resetToDurationSchema does
func resetToTextSchema(s *upstream.Schema) {
	nullable := s.Type == "null" || slices.Contains(s.Types, "null")
	resetToAnySchema(s)
	s.Minimum, s.Maximum = nil, nil
	s.Type = "string"
	if nullable {
		addNullType(s)
	}
}

func resetToScalarStringSchema(s *upstream.Schema, format string) {
	resetToAnySchema(s)
	s.Type = "string"
	s.Format = format
}

// resetToAnySchema clears the type and the type-specific keywords, so the
// schema accepts any JSON value.
func resetToAnySchema(s *upstream.Schema) {
	s.Type = ""
	s.Types = nil
	s.Format = ""

	// Clear array-specific keywords.
	s.PrefixItems = nil
	s.Items = nil
	s.ItemsArray = nil
	s.MinItems = nil
	s.MaxItems = nil
	s.AdditionalItems = nil
	s.UniqueItems = false
	s.Contains = nil
	s.MinContains = nil
	s.MaxContains = nil
	s.UnevaluatedItems = nil

	// Clear object-specific keywords.
	s.MinProperties = nil
	s.MaxProperties = nil
	s.Required = nil
	s.DependentRequired = nil
	s.Properties = nil
	s.PatternProperties = nil
	s.AdditionalProperties = nil
	s.PropertyNames = nil
	s.UnevaluatedProperties = nil
	s.DependentSchemas = nil
}

// marshalDefault converts a string tag value to json.RawMessage using the
// field type to choose the correct JSON representation.
func marshalDefault(t reflect.Type, val string) json.RawMessage {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	// time.Duration (and duration-like named types, e.g. `type Foo
	// time.Duration` with its own MarshalJSON) defaults are stored as
	// duration strings (e.g. "5s"), not integers. A type which is encoded
	// as text is a string too.
	if t == durationType || isDurationLikeType(t) || isTextType(t) {
		if b, err := json.Marshal(val); err == nil {
			return b
		}
		return nil
	}
	switch t.Kind() {
	case reflect.Bool:
		if b, err := strconv.ParseBool(val); err == nil {
			if b {
				return json.RawMessage("true")
			}
			return json.RawMessage("false")
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if n, err := strconv.ParseInt(val, 10, 64); err == nil {
			return json.RawMessage(strconv.FormatInt(n, 10))
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if n, err := strconv.ParseUint(val, 10, 64); err == nil {
			return json.RawMessage(strconv.FormatUint(n, 10))
		}
	case reflect.Float32, reflect.Float64:
		if f, err := strconv.ParseFloat(val, 64); err == nil {
			if b, err := json.Marshal(f); err == nil {
				return b
			}
		}
	}
	// fallback: encode as JSON string
	if b, err := json.Marshal(val); err == nil {
		return b
	}
	return nil
}

func applyMin(prop *upstream.Schema, ft reflect.Type, v string) {
	switch ft.Kind() {
	case reflect.String:
		if n, err := strconv.Atoi(v); err == nil {
			prop.MinLength = &n
		}
	case reflect.Slice, reflect.Array:
		if n, err := strconv.Atoi(v); err == nil {
			prop.MinItems = &n
		}
	default:
		if isNumericKind(ft.Kind()) {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				prop.Minimum = &f
			}
		}
	}
}

func applyMax(prop *upstream.Schema, ft reflect.Type, v string) {
	switch ft.Kind() {
	case reflect.String:
		if n, err := strconv.Atoi(v); err == nil {
			prop.MaxLength = &n
		}
	case reflect.Slice, reflect.Array:
		if n, err := strconv.Atoi(v); err == nil {
			prop.MaxItems = &n
		}
	default:
		if isNumericKind(ft.Kind()) {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				prop.Maximum = &f
			}
		}
	}
}

func isNumericKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

func appendUnique(ss []string, s string) []string {
	for _, v := range ss {
		if v == s {
			return ss
		}
	}
	return append(ss, s)
}

// removeNullType strips "null" from a schema's Types, and separately clears
// Type if it is exactly "null" (Type and Types are mutually exclusive - one
// holds a single type, the other a union - so both are handled). This is for
// cases where the upstream library allows null (typically because the Go
// zero value - a nil slice or pointer - permits it) but the JSON API
// contract does not.
// addNullType adds "null" to the types the schema allows, unless it allows
// any type
func addNullType(s *upstream.Schema) {
	if s.Type != "" {
		s.Types = []string{"null", s.Type}
		s.Type = ""
	} else if len(s.Types) > 0 && !slices.Contains(s.Types, "null") {
		s.Types = append([]string{"null"}, s.Types...)
	}
}

func removeNullType(s *upstream.Schema) {
	s.Types = removeString(s.Types, "null")
	if s.Type == "null" {
		s.Type = ""
	}
}

func removeString(ss []string, s string) []string {
	out := ss[:0:0] // fresh slice, no shared backing array
	for _, v := range ss {
		if v != s {
			out = append(out, v)
		}
	}
	return out
}

// decodeExact decodes a JSON value with its numbers as int64 or uint64 when
// they're integers which fit, so they're exact, and otherwise as float64. The
// validator checks Go integers exactly, but treats a json.Number as a string.
func decodeExact(data json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return exactNumbers(value), nil
}

// exactNumbers returns the value with its json.Number values converted to
// int64, uint64 or float64
func exactNumbers(value any) any {
	switch value := value.(type) {
	case json.Number:
		if n, err := strconv.ParseInt(value.String(), 10, 64); err == nil {
			return n
		} else if n, err := strconv.ParseUint(value.String(), 10, 64); err == nil {
			return n
		} else if f, err := value.Float64(); err == nil {
			return f
		}
		return value.String()
	case map[string]any:
		for key, item := range value {
			value[key] = exactNumbers(item)
		}
	case []any:
		for i, item := range value {
			value[i] = exactNumbers(item)
		}
	}
	return value
}

// unmarshal decodes the JSON into v, as encoding/json does, except that a
// time.Duration in v can be a duration string, such as "5s", as well as
// integer nanoseconds
func unmarshal(data []byte, v any) error {
	return jsonv2.Unmarshal(data, v, jsonv2.JoinOptions(json.DefaultOptionsV1(), jsonv2.WithUnmarshalers(types.DurationUnmarshalers)))
}

// parseEnumTag splits a comma-separated enum tag value into a slice of
// non-empty, trimmed strings. Returns nil or an empty slice if the tag
// contains no non-whitespace values.
func parseEnumTag(tag string) []any {
	if tag == "" {
		return nil
	}
	parts := strings.Split(tag, ",")
	vals := make([]any, 0, len(parts))
	for _, v := range parts {
		if v = strings.TrimSpace(v); v != "" {
			vals = append(vals, v)
		}
	}
	return vals
}

// jsonFieldName extracts the JSON field name from a struct field's "json" tag.
func jsonFieldName(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	if tag == "" {
		return f.Name
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		return f.Name
	}
	return name
}
