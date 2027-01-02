package jsonschema_test

import (
	"encoding/json"
	"errors"
	"net/netip"
	"testing"

	// Packages
	uuid "github.com/google/uuid"
	jsonschema "github.com/mutablelogic/go-server/pkg/jsonschema"
	assert "github.com/stretchr/testify/assert"
	require "github.com/stretchr/testify/require"
)

// colour is an integer which marshals as its name
type colour int

func (c colour) MarshalText() ([]byte, error) {
	if c == 1 {
		return []byte("red"), nil
	}
	return []byte("none"), nil
}

func (c *colour) UnmarshalText(data []byte) error {
	switch string(data) {
	case "red":
		*c = 1
	case "none":
		*c = 0
	default:
		return errors.New("invalid colour")
	}
	return nil
}

// ratio is a struct which marshals as text, with a field which can't be
// inferred
type ratio struct {
	Num, Den int
	fn       func()
	Next     *ratio
}

func (ratio) MarshalText() ([]byte, error) { return []byte("1/2"), nil }
func (*ratio) UnmarshalText([]byte) error  { return nil }

// both has a MarshalJSON, which is used rather than its MarshalText
type both int

func (both) MarshalText() ([]byte, error) { return []byte("text"), nil }
func (*both) UnmarshalText([]byte) error  { return nil }
func (both) MarshalJSON() ([]byte, error) { return []byte("1"), nil }

// pointer has a MarshalJSON with a pointer receiver, which is used for a field of
// a struct which is marshaled by a pointer
type pointer int

func (pointer) MarshalText() ([]byte, error)  { return []byte("text"), nil }
func (*pointer) UnmarshalText([]byte) error   { return nil }
func (*pointer) MarshalJSON() ([]byte, error) { return []byte("7"), nil }

// encoded has no UnmarshalText, so it's decoded as an integer
type encoded int

func (encoded) MarshalText() ([]byte, error) { return []byte("text"), nil }

// host embeds a type which is encoded as text, but has its own JSON
type host struct {
	netip.Addr
	Name string `json:"name"`
}

func (host) MarshalJSON() ([]byte, error) { return []byte(`{"name":"a"}`), nil }

// two embeds two types which are encoded as text, so it has neither's methods
type two struct {
	netip.Addr
	netip.Prefix
	Name string      `json:"name"`
	Next netip.Addr  `json:"next"`
	Last *netip.Addr `json:"last,omitempty"`
}

// own gives its own schema, as well as marshaling as text
type own int

func (own) MarshalText() ([]byte, error) { return []byte("a"), nil }
func (own) JSONSchema() *jsonschema.Schema {
	return mustSchema(`{"type":"string","enum":["a","b"]}`)
}

func Test_Text(t *testing.T) {
	t.Run("TopLevel", func(t *testing.T) {
		assert.Equal(t, "string", jsonschema.MustFor[colour]().Type)
		assert.Equal(t, "string", jsonschema.MustFor[ratio]().Type)
		assert.Equal(t, "string", jsonschema.MustFor[netip.Addr]().Type)
	})

	t.Run("Anywhere", func(t *testing.T) {
		// What's marshaled is valid, wherever the type is used
		type fields struct {
			Value   colour            `json:"value" help:"The colour" enum:"red,none" example:"red"`
			Pointer *colour           `json:"pointer,omitempty"`
			List    []colour          `json:"list"`
			ByName  map[string]colour `json:"by_name"`
			ByKey   map[colour]int    `json:"by_key"`
			Ratio   ratio             `json:"ratio" example:"2"`
			Default colour            `json:"default,omitempty" default:"red"`
		}
		schema, err := jsonschema.For[fields]()
		require.NoError(t, err)
		red := colour(1)
		data, err := json.Marshal(fields{Value: red, Pointer: &red, List: []colour{red}, ByName: map[string]colour{"a": red}, ByKey: map[colour]int{red: 1}})
		require.NoError(t, err)
		assert.NoError(t, schema.Validate(data), string(data))

		assert.Equal(t, "string", schema.Properties["value"].Type)
		assert.Equal(t, "The colour", schema.Properties["value"].Description)
		assert.Equal(t, []any{"red", "none"}, schema.Properties["value"].Enum)
		assert.Equal(t, []any{"red"}, schema.Properties["value"].Examples)
		assert.Nil(t, schema.Properties["value"].Minimum)
		assert.Equal(t, []string{"null", "string"}, schema.Properties["pointer"].Types)
		assert.Equal(t, "string", schema.Properties["list"].Items.Type)
		assert.Equal(t, "string", schema.Properties["by_name"].AdditionalProperties.Type)
		assert.Equal(t, []any{"2"}, schema.Properties["ratio"].Examples, "an example is a string")

		// It's decoded from its text, and its default is too
		var value fields
		require.NoError(t, schema.Decode(json.RawMessage(`{"value":"red","list":[],"by_name":{},"by_key":{},"ratio":"1/2"}`), &struct {
			*fields
			Ratio any `json:"ratio"`
		}{fields: &value}))
		assert.Equal(t, red, value.Value)
		assert.Equal(t, red, value.Default)
	})

	t.Run("Others", func(t *testing.T) {
		// The types which have another schema keep it
		assert.Equal(t, "integer", jsonschema.MustFor[both]().Type)
		assert.Equal(t, "integer", jsonschema.MustFor[pointer]().Type)
		assert.Equal(t, []any{"a", "b"}, jsonschema.MustFor[own]().Enum)
		assert.Equal(t, "uuid", jsonschema.MustFor[uuid.UUID]().Format)
	})

	t.Run("Embedded", func(t *testing.T) {
		// A struct which embeds one is still an object, and the type is a
		// string where it isn't embedded
		schema, err := jsonschema.For[host]()
		require.NoError(t, err)
		assert.Equal(t, "object", schema.Type)
		assert.Equal(t, "string", schema.Properties["name"].Type)

		schema, err = jsonschema.For[two]()
		require.NoError(t, err)
		assert.Equal(t, "object", schema.Type)
		assert.Equal(t, "string", schema.Properties["next"].Type)
		assert.Equal(t, []string{"null", "string"}, schema.Properties["last"].Types)
		data, err := json.Marshal(two{Name: "a", Next: netip.MustParseAddr("1.1.1.1")})
		require.NoError(t, err)
		assert.NoError(t, schema.Validate(data), string(data))

		// As is a struct which has both, in either order
		type both struct {
			List []netip.Addr `json:"list"`
			Two  two          `json:"two"`
			Addr netip.Addr   `json:"addr"`
		}
		schema, err = jsonschema.For[both]()
		require.NoError(t, err)
		assert.Equal(t, "string", schema.Properties["list"].Items.Type)
		assert.Equal(t, "string", schema.Properties["addr"].Type)
	})

	t.Run("Decode", func(t *testing.T) {
		// One which is only encoded as text is decoded as its kind
		type fields struct {
			Level encoded `json:"level" default:"1"`
		}
		schema := jsonschema.MustFor[fields]()
		for _, data := range []string{`{}`, `{"level":1}`} {
			var value fields
			require.NoError(t, schema.Decode(json.RawMessage(data), &value), data)
			assert.Equal(t, encoded(1), value.Level, data)
		}
		assert.Error(t, schema.Validate(json.RawMessage(`{"level":"1"}`)))
	})
}
