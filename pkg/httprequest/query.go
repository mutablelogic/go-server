package httprequest

import (
	"encoding"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	// Packages
	httpresponse "github.com/mutablelogic/go-server/pkg/httpresponse"
	types "github.com/mutablelogic/go-server/pkg/types"
)

////////////////////////////////////////////////////////////////////////////////
// GLOBALS

const (
	tagName       = "json"
	errBadRequest = httpresponse.ErrBadRequest
)

var (
	typeTime            = reflect.TypeOf(time.Time{})
	typeDuration        = reflect.TypeOf(time.Duration(0))
	typeTextUnmarshaler = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()
)

///////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS

// Read the request query parameters into a structure
func Query(q url.Values, v any) error {
	rv, err := structValue(v)
	if err != nil {
		return err
	}

	// Enumerate fields
	fields := reflect.VisibleFields(rv.Type())
	if len(fields) == 0 {
		return errBadRequest.With("v has no public fields")
	}
	for _, field := range fields {
		// TODO: support nested structs better. For example, if an embedded struct is called Format
		// and has a field called Format, it will be ignored. Maybe this is a golang bug...
		// need to check.
		tag := jsonName(field)
		if tag == "" {
			continue
		}
		v := rv.FieldByName(field.Name)
		if !v.CanSet() {
			continue
		}
		if value, exists := q[tag]; exists {
			if err := setQueryValue(tag, rv.FieldByIndex(field.Index), value); err != nil {
				return err
			}
		} else {
			if err := setQueryValue(tag, rv.FieldByIndex(field.Index), nil); err != nil {
				return err
			}
		}
	}

	// Return success
	return nil
}

///////////////////////////////////////////////////////////////////////////////
// PRIVATE METHODS

func structValue(v any) (reflect.Value, error) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Ptr {
		return reflect.ValueOf(nil), errBadRequest.With("v must be a pointer")
	} else {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return reflect.ValueOf(nil), errBadRequest.With("v must be a pointer to a struct")
	}
	return rv, nil
}

func jsonName(field reflect.StructField) string {
	tag := field.Tag.Get(tagName)
	if tag == "-" {
		return ""
	}
	if fields := strings.Split(tag, ","); len(fields) > 0 && fields[0] != "" {
		return fields[0]
	}
	return field.Name
}

func writableFieldForName(v any, name string) (reflect.Value, error) {
	rv, err := structValue(v)
	if err != nil {
		return reflect.ValueOf(nil), err
	}

	// Enumerate fields
	for _, field := range reflect.VisibleFields(rv.Type()) {
		tag := jsonName(field)
		if tag == "" || tag != name {
			continue
		}

		// Get the value - return success
		v := rv.FieldByIndex(field.Index)
		if v.CanSet() {
			return v, nil
		}
	}

	// Return failure
	return reflect.ValueOf(nil), errBadRequest.Withf("field %q not found or not writable", name)
}

func setQueryValue(tag string, v reflect.Value, value []string) error {
	// Set zero-value
	if len(value) == 0 {
		v.Set(reflect.Zero(v.Type()))
		return nil
	}
	// Create a new value for pointers
	if v.Kind() == reflect.Ptr {
		v.Set(reflect.New(v.Type().Elem()))
		v = v.Elem()
	}
	// A slice which decodes its own text, such as net.IP, is one value
	if v.Kind() == reflect.Slice {
		if ok, err := setQueryText(tag, v, value[0]); ok {
			return err
		}
		items := reflect.MakeSlice(v.Type(), len(value), len(value))
		for i, item := range value {
			if err := setQueryScalar(tag, items.Index(i), item); err != nil {
				return err
			}
		}
		v.Set(items)
		return nil
	}

	return setQueryScalar(tag, v, value[0])
}

func setQueryScalar(tag string, v reflect.Value, value string) error {
	// A type which implements encoding.TextUnmarshaler decodes its own text,
	// apart from time.Time, which is decoded below
	if v.Type() != typeTime {
		if ok, err := setQueryText(tag, v, value); ok {
			return err
		}
	}

	// A time.Duration is integer nanoseconds, or a duration string, such as
	// "5s"
	if v.Type() == typeDuration {
		d, err := types.ParseDuration(value)
		if err != nil {
			return errBadRequest.Withf("%q: Parse error (expected a duration value)", tag)
		}
		v.SetInt(int64(d))
		return nil
	}

	// Set the value
	switch v.Kind() {
	case reflect.String:
		v.SetString(value)
	case reflect.Bool:
		value, err := strconv.ParseBool(value)
		if err != nil {
			return errBadRequest.Withf("%q: Parse error (expected a bool value)", tag)
		}
		v.SetBool(value)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		value, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return errBadRequest.Withf("%q: Parse error (expected a int value)", tag)
		}
		v.SetInt(value)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		value, err := strconv.ParseUint(value, 10, 64)
		if err != nil {
			return errBadRequest.Withf("%q: Parse error (expected a uint value)", tag)
		}
		v.SetUint(value)
	case reflect.Float32, reflect.Float64:
		value, err := strconv.ParseFloat(value, v.Type().Bits())
		if err != nil {
			return errBadRequest.Withf("%q: Parse error (expected a float value)", tag)
		}
		v.SetFloat(value)
	case reflect.Struct:
		switch v.Type() {
		case typeTime:
			t := new(time.Time)
			quoted := strconv.Quote(value)
			if err := t.UnmarshalJSON([]byte(quoted)); err != nil {
				return errBadRequest.Withf("%q: Parse error (expected a time value)", tag)
			}
			v.Set(reflect.ValueOf(t).Elem())
		default:
			return errBadRequest.Withf("%q: unsupported type (%q)", tag, v.Type())
		}
	default:
		return errBadRequest.Withf("%q: unsupported kind (%q)", tag, v.Kind())
	}

	// Return success
	return nil
}

// setQueryText sets the value from its text, when its type implements
// encoding.TextUnmarshaler, such as a UUID. Returns false if it doesn't.
func setQueryText(tag string, v reflect.Value, value string) (bool, error) {
	if !v.CanAddr() || !v.Addr().Type().Implements(typeTextUnmarshaler) {
		return false, nil
	}
	if err := v.Addr().Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(value)); err != nil {
		return true, errBadRequest.Withf("%q: Parse error (%v)", tag, err)
	}
	return true, nil
}
