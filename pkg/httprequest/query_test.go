package httprequest_test

import (
	"fmt"
	"net"
	"net/url"
	"testing"
	"time"

	// Packages
	uuid "github.com/google/uuid"
	httprequest "github.com/mutablelogic/go-server/pkg/httprequest"
	httpresponse "github.com/mutablelogic/go-server/pkg/httpresponse"
	assert "github.com/stretchr/testify/assert"
	require "github.com/stretchr/testify/require"
)

func Test_Query_String(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Name string `json:"name"`
	}

	t.Run("SetString", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"name": {"alice"}}, &p)
		assert.NoError(err)
		assert.Equal("alice", p.Name)
	})

	t.Run("MissingKey", func(t *testing.T) {
		var p params
		p.Name = "default"
		err := httprequest.Query(url.Values{}, &p)
		assert.NoError(err)
		assert.Equal("", p.Name) // zeroed
	})

	t.Run("EmptyValues", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"name": {}}, &p)
		assert.NoError(err)
		assert.Equal("", p.Name) // zeroed by empty slice
	})
}

func Test_Query_Bool(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Active bool `json:"active"`
	}

	t.Run("True", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"active": {"true"}}, &p)
		assert.NoError(err)
		assert.True(p.Active)
	})

	t.Run("False", func(t *testing.T) {
		var p params
		p.Active = true
		err := httprequest.Query(url.Values{"active": {"false"}}, &p)
		assert.NoError(err)
		assert.False(p.Active)
	})

	t.Run("Invalid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"active": {"yes-please"}}, &p)
		assert.Error(err)
	})
}

func Test_Query_Int(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Count int   `json:"count"`
		Small int8  `json:"small"`
		Big   int64 `json:"big"`
	}

	t.Run("SetInt", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"count": {"42"}, "small": {"-5"}, "big": {"9999999"}}, &p)
		assert.NoError(err)
		assert.Equal(42, p.Count)
		assert.Equal(int8(-5), p.Small)
		assert.Equal(int64(9999999), p.Big)
	})

	t.Run("Invalid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"count": {"abc"}}, &p)
		assert.Error(err)
	})
}

func Test_Query_Uint(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Offset uint   `json:"offset"`
		Limit  uint64 `json:"limit"`
	}

	t.Run("SetUint", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"offset": {"10"}, "limit": {"100"}}, &p)
		assert.NoError(err)
		assert.Equal(uint(10), p.Offset)
		assert.Equal(uint64(100), p.Limit)
	})

	t.Run("Invalid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"offset": {"-1"}}, &p)
		assert.Error(err)
	})
}

func Test_Query_Float(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Score   float64 `json:"score"`
		Score32 float32 `json:"score32"`
	}

	t.Run("SetFloat", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"score": {"3.14"}, "score32": {"2.5"}}, &p)
		assert.NoError(err)
		assert.InDelta(3.14, p.Score, 0.001)
		assert.InDelta(2.5, p.Score32, 0.001)
	})

	t.Run("Invalid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"score": {"abc"}}, &p)
		assert.Error(err)
	})
}

func Test_Query_Time(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		CreatedAt time.Time `json:"created_at"`
	}

	t.Run("RFC3339", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"created_at": {"2025-01-15T10:30:00Z"}}, &p)
		assert.NoError(err)
		assert.Equal(2025, p.CreatedAt.Year())
		assert.Equal(time.Month(1), p.CreatedAt.Month())
		assert.Equal(15, p.CreatedAt.Day())
	})

	t.Run("Invalid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"created_at": {"not-a-date"}}, &p)
		assert.Error(err)
	})
}

func Test_Query_TextUnmarshaler(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		ID     uuid.UUID   `json:"id"`
		Parent *uuid.UUID  `json:"parent"`
		IDs    []uuid.UUID `json:"ids"`
	}

	t.Run("Value", func(t *testing.T) {
		var p params
		id := uuid.New()
		err := httprequest.Query(url.Values{"id": {id.String()}}, &p)
		assert.NoError(err)
		assert.Equal(id, p.ID)
	})

	t.Run("Pointer", func(t *testing.T) {
		var p params
		id := uuid.New()
		err := httprequest.Query(url.Values{"parent": {id.String()}}, &p)
		assert.NoError(err)
		if assert.NotNil(p.Parent) {
			assert.Equal(id, *p.Parent)
		}
	})

	t.Run("NilWhenMissing", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{}, &p)
		assert.NoError(err)
		assert.Nil(p.Parent)
	})

	t.Run("Slice", func(t *testing.T) {
		var p params
		a, b := uuid.New(), uuid.New()
		err := httprequest.Query(url.Values{"ids": {a.String(), b.String()}}, &p)
		assert.NoError(err)
		assert.Equal([]uuid.UUID{a, b}, p.IDs)
	})

	t.Run("Invalid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"id": {"not-a-uuid"}}, &p)
		assert.Error(err)
	})
}

// status is a string which only accepts "on" or "off" as text
type status string

func (s *status) UnmarshalText(text []byte) error {
	switch string(text) {
	case "on", "off":
		*s = status(text)
		return nil
	default:
		return fmt.Errorf("invalid status %q", text)
	}
}

func Test_Query_TextUnmarshalerScalar(t *testing.T) {
	assert := assert.New(t)

	// A type whose kind is otherwise decoded uses its UnmarshalText
	type params struct {
		Status   status   `json:"status"`
		Statuses []status `json:"statuses"`
	}

	t.Run("Valid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"status": {"on"}, "statuses": {"on", "off"}}, &p)
		assert.NoError(err)
		assert.Equal(status("on"), p.Status)
		assert.Equal([]status{"on", "off"}, p.Statuses)
	})

	t.Run("Invalid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"status": {"maybe"}}, &p)
		assert.Error(err)
	})

	t.Run("InvalidSlice", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"statuses": {"on", "maybe"}}, &p)
		assert.Error(err)
	})
}

func Test_Query_Pointer(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Name *string `json:"name"`
	}

	t.Run("SetPointer", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"name": {"bob"}}, &p)
		assert.NoError(err)
		if assert.NotNil(p.Name) {
			assert.Equal("bob", *p.Name)
		}
	})

	t.Run("NilWhenMissing", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{}, &p)
		assert.NoError(err)
		assert.Nil(p.Name)
	})
}

func Test_Query_StringSlice(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Tags []string `json:"tags"`
	}

	t.Run("MultipleValues", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"tags": {"a", "b", "c"}}, &p)
		assert.NoError(err)
		assert.Equal([]string{"a", "b", "c"}, p.Tags)
	})

	t.Run("NamedStringSlice", func(t *testing.T) {
		type status string
		type namedParams struct {
			Status []status `json:"status"`
		}

		var p namedParams
		err := httprequest.Query(url.Values{"status": {"active", "suspended"}}, &p)
		assert.NoError(err)
		assert.Equal([]status{"active", "suspended"}, p.Status)
	})
}

func Test_Query_IntSlice(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		IDs []int `json:"ids"`
	}

	t.Run("MultipleValues", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"ids": {"1", "2", "3"}}, &p)
		assert.NoError(err)
		assert.Equal([]int{1, 2, 3}, p.IDs)
	})

	t.Run("SingleValue", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"ids": {"42"}}, &p)
		assert.NoError(err)
		assert.Equal([]int{42}, p.IDs)
	})

	t.Run("Invalid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"ids": {"1", "abc", "3"}}, &p)
		assert.Error(err)
	})
}

func Test_Query_TimeSlice(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Dates []time.Time `json:"dates"`
	}

	t.Run("MultipleValues", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"dates": {"2025-01-15T10:30:00Z", "2025-06-01T00:00:00Z"}}, &p)
		assert.NoError(err)
		if assert.Len(p.Dates, 2) {
			assert.Equal(2025, p.Dates[0].Year())
			assert.Equal(time.Month(1), p.Dates[0].Month())
			assert.Equal(2025, p.Dates[1].Year())
			assert.Equal(time.Month(6), p.Dates[1].Month())
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"dates": {"2025-01-15T10:30:00Z", "not-a-date"}}, &p)
		assert.Error(err)
	})
}

func Test_Query_TagIgnore(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Name    string `json:"name"`
		Ignored string `json:"-"`
	}

	t.Run("IgnoredField", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"name": {"alice"}, "Ignored": {"should-not-set"}}, &p)
		assert.NoError(err)
		assert.Equal("alice", p.Name)
		assert.Equal("", p.Ignored)
	})
}

func Test_Query_UnsupportedType(t *testing.T) {
	assert := assert.New(t)

	type inner struct {
		X int
	}

	type params struct {
		Nested inner `json:"nested"`
	}

	t.Run("UnsupportedStruct", func(t *testing.T) {
		var p params
		err := httprequest.Query(url.Values{"nested": {"value"}}, &p)
		assert.Error(err)
	})
}

func Test_Query_Errors(t *testing.T) {
	assert := assert.New(t)

	t.Run("NotAPointer", func(t *testing.T) {
		type params struct{ Name string }
		var p params
		err := httprequest.Query(url.Values{}, p)
		assert.Error(err)
	})

	t.Run("NotAStruct", func(t *testing.T) {
		s := "hello"
		err := httprequest.Query(url.Values{}, &s)
		assert.Error(err)
	})
}

func Test_Query_NoTagUsesFieldName(t *testing.T) {
	assert := assert.New(t)

	type params struct {
		Name string
	}

	var p params
	err := httprequest.Query(url.Values{"Name": {"alice"}}, &p)
	assert.NoError(err)
	assert.Equal("alice", p.Name)
}

func Test_Query_Duration(t *testing.T) {
	type query struct {
		Timeout time.Duration   `json:"timeout"`
		TTL     *time.Duration  `json:"ttl,omitempty"`
		Delays  []time.Duration `json:"delays,omitempty"`
	}

	t.Run("String", func(t *testing.T) {
		var q query
		require.NoError(t, httprequest.Query(url.Values{"timeout": {"5s"}, "ttl": {"1h30m"}, "delays": {"1s", "2000000000"}}, &q))
		assert.Equal(t, 5*time.Second, q.Timeout)
		require.NotNil(t, q.TTL)
		assert.Equal(t, 90*time.Minute, *q.TTL)
		assert.Equal(t, []time.Duration{time.Second, 2 * time.Second}, q.Delays)
	})

	t.Run("Integer", func(t *testing.T) {
		var q query
		require.NoError(t, httprequest.Query(url.Values{"timeout": {"5000000000"}}, &q))
		assert.Equal(t, 5*time.Second, q.Timeout)
	})

	t.Run("Invalid", func(t *testing.T) {
		var q query
		err := httprequest.Query(url.Values{"timeout": {"soon"}}, &q)
		assert.ErrorIs(t, err, httpresponse.ErrBadRequest)
		assert.ErrorContains(t, err, "timeout")
	})
}

func Test_Query_TextSlice(t *testing.T) {
	// A slice which decodes its own text is one value, and a slice of them is
	// one for each
	type params struct {
		IP      net.IP   `json:"ip"`
		Pointer *net.IP  `json:"pointer"`
		List    []net.IP `json:"list"`
	}
	var p params
	require.NoError(t, httprequest.Query(url.Values{"ip": {"1.1.1.1"}, "pointer": {"::1"}, "list": {"1.1.1.1", "8.8.8.8"}}, &p))
	assert.Equal(t, "1.1.1.1", p.IP.String())
	if assert.NotNil(t, p.Pointer) {
		assert.Equal(t, "::1", p.Pointer.String())
	}
	if assert.Len(t, p.List, 2) {
		assert.Equal(t, "8.8.8.8", p.List[1].String())
	}
	assert.ErrorIs(t, httprequest.Query(url.Values{"ip": {"abacus"}}, &p), httpresponse.ErrBadRequest)
}
