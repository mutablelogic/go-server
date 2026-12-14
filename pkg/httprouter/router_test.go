package httprouter

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	// Packages
	websocket "github.com/coder/websocket"
	httprequest "github.com/mutablelogic/go-server/pkg/httprequest"
	httpresponse "github.com/mutablelogic/go-server/pkg/httpresponse"
	jsonschema "github.com/mutablelogic/go-server/pkg/jsonschema"
	openapi "github.com/mutablelogic/go-server/pkg/openapi/schema"
	assert "github.com/stretchr/testify/assert"
	require "github.com/stretchr/testify/require"
)

func newTestRouter(t *testing.T, prefix, origin string, middleware ...HTTPMiddlewareFunc) *Router {
	t.Helper()
	router, err := NewRouter(context.Background(), http.NewServeMux(), prefix, origin, "Test API", "1.0.0", middleware...)
	if err != nil {
		t.Fatalf("NewRouter: %v", err)
	}
	return router
}

func Test_Router_001(t *testing.T) {
	assert := assert.New(t)

	// Create a new router with no origin
	router := newTestRouter(t, "/", "")
	assert.NotNil(router)
}

func Test_Router_002(t *testing.T) {
	assert := assert.New(t)

	// Create a new router with wildcard origin
	router := newTestRouter(t, "/", "*")
	assert.NotNil(router)
	assert.Equal("*", router.Origin())
}

func Test_Router_003(t *testing.T) {
	assert := assert.New(t)

	// Create a new router with a specific origin
	router := newTestRouter(t, "/", "https://example.com")
	assert.NotNil(router)
	assert.Equal("https://example.com", router.Origin())
}

func Test_Router_004(t *testing.T) {
	assert := assert.New(t)

	// Create a new router with an invalid origin
	_, err := NewRouter(context.Background(), http.NewServeMux(), "/", "not-a-valid-origin", "Test API", "1.0.0")
	assert.Error(err)
}

func Test_Router_005(t *testing.T) {
	assert := assert.New(t)

	// A nil ServeMux should fail cleanly instead of panicking later.
	_, err := NewRouter(context.Background(), nil, "/", "", "Test API", "1.0.0")
	assert.Error(err)
	assert.Contains(err.Error(), "mux is nil")
}

func Test_RegisterCatchAll_001(t *testing.T) {
	assert := assert.New(t)

	router := newTestRouter(t, "/", "")
	assert.NoError(router.RegisterCatchAll("/", false))

	// Request a path that doesn't match any specific handler
	req := httptest.NewRequest(http.MethodGet, "/unknown-path", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusNotFound, rec.Code)
}

func Test_RegisterOpenAPI_001(t *testing.T) {
	assert := assert.New(t)

	router := newTestRouter(t, "/", "")
	assert.NoError(router.RegisterOpenAPI("/api/v1", false))

	// GET should return the OpenAPI spec as JSON
	req := httptest.NewRequest(http.MethodGet, "/api/v1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusOK, rec.Code)
	assert.Contains(rec.Header().Get("Content-Type"), "application/json")

	// Decode the response body and check the spec
	var spec map[string]any
	err := json.Unmarshal(rec.Body.Bytes(), &spec)
	assert.NoError(err)
	assert.Equal("3.1.1", spec["openapi"])

	info, ok := spec["info"].(map[string]any)
	assert.True(ok)
	assert.Equal("Test API", info["title"])
	assert.Equal("1.0.0", info["version"])
}

func Test_RegisterOpenAPI_002(t *testing.T) {
	assert := assert.New(t)

	router := newTestRouter(t, "/", "")
	assert.NoError(router.RegisterOpenAPI("/api/v1", false))

	// POST should return method not allowed
	req := httptest.NewRequest(http.MethodPost, "/api/v1", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusMethodNotAllowed, rec.Code)
}

func Test_RegisterFS_001(t *testing.T) {
	assert := assert.New(t)

	router := newTestRouter(t, "/", "")

	// Create an in-memory filesystem with a test file
	fsys := fstest.MapFS{
		"test.txt": &fstest.MapFile{
			Data: []byte("Hello"),
		},
	}
	assert.NoError(router.RegisterFS("/", fs.FS(fsys), false, nil))

	// Request the file from the root-served filesystem
	req := httptest.NewRequest(http.MethodGet, "/test.txt", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusOK, rec.Code)
	assert.Contains(rec.Body.String(), "Hello")
}

func Test_RegisterFS_002(t *testing.T) {
	assert := assert.New(t)
	modified := time.Date(2026, time.April, 22, 12, 0, 0, 0, time.UTC)
	handler := withLastModified(modified, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Hello"))
	}))

	condReq := httptest.NewRequest(http.MethodGet, "/test.txt", nil)
	condReq.Header.Set("If-Modified-Since", modified.Format(http.TimeFormat))
	condRec := httptest.NewRecorder()
	handler.ServeHTTP(condRec, condReq)

	assert.Equal(http.StatusNotModified, condRec.Code)
	assert.Empty(condRec.Body.String())
	assert.Equal(modified.Format(http.TimeFormat), condRec.Header().Get("Last-Modified"))
}

func Test_RegisterPath_UsingGet_001(t *testing.T) {
	assert := assert.New(t)

	router := newTestRouter(t, "/", "")

	item := httprequest.NewPathItem("Hello", "Hello route")
	item.Get(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello world"))
	}, func(op httprequest.PathOperation) { op.Summary("Get hello") })
	assert.NoError(router.RegisterPath("/hello", nil, item))

	// Request the handler
	req := httptest.NewRequest(http.MethodGet, "/hello", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusOK, rec.Code)
	assert.Equal("hello world", rec.Body.String())
}

func Test_RegisterPath_UsingGet_002(t *testing.T) {
	assert := assert.New(t)

	// Create a router with middleware that adds a custom header
	mw := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Test", "middleware")
			next(w, r)
		}
	}

	router := newTestRouter(t, "/", "", mw)

	item := httprequest.NewPathItem("Hello", "Hello route")
	item.Get(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}, func(op httprequest.PathOperation) { op.Summary("Get hello") })
	assert.NoError(router.RegisterPath("/hello", nil, item))

	req := httptest.NewRequest(http.MethodGet, "/hello", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusOK, rec.Code)
	assert.Equal("middleware", rec.Header().Get("X-Test"))
}

func Test_RegisterPath_UsingGet_003(t *testing.T) {
	assert := assert.New(t)

	// Create a router with a prefix
	router := newTestRouter(t, "/api/v1", "")

	// Register a relative path - should be joined with the prefix
	item := httprequest.NewPathItem("Items", "Items route")
	item.Get(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("items"))
	}, func(op httprequest.PathOperation) { op.Summary("Get items") })
	assert.NoError(router.RegisterPath("items", nil, item))

	// Request using the full prefixed path
	req := httptest.NewRequest(http.MethodGet, "/api/v1/items", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusOK, rec.Code)
	assert.Equal("items", rec.Body.String())
}

func Test_RegisterPath_UsingGet_004(t *testing.T) {
	assert := assert.New(t)

	// Create a router with a prefix
	router := newTestRouter(t, "/api/v1", "")

	// Register an absolute path - prefix should not be prepended
	item := httprequest.NewPathItem("Health", "Health route")
	item.Get(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}, func(op httprequest.PathOperation) { op.Summary("Get health") })
	assert.NoError(router.RegisterPath("/health", nil, item))

	// Request at the absolute path, not under the prefix
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusOK, rec.Code)
	assert.Equal("ok", rec.Body.String())
}

// mockPathItem is a minimal implementation of httprequest.PathItem for testing.
type mockPathItem struct {
	handler  http.HandlerFunc
	handlers map[string]http.HandlerFunc
	spec     *openapi.PathItem
}

type testSecurityScheme struct{}

// The methods which register handlers are not used by the router, and do
// nothing in the mock
func (m *mockPathItem) Tag(...string) httprequest.PathItem { return m }
func (m *mockPathItem) Get(http.HandlerFunc, func(httprequest.PathOperation)) httprequest.PathItem {
	return m
}
func (m *mockPathItem) Put(http.HandlerFunc, func(httprequest.PathOperation)) httprequest.PathItem {
	return m
}
func (m *mockPathItem) Post(http.HandlerFunc, func(httprequest.PathOperation)) httprequest.PathItem {
	return m
}
func (m *mockPathItem) Delete(http.HandlerFunc, func(httprequest.PathOperation)) httprequest.PathItem {
	return m
}
func (m *mockPathItem) Patch(http.HandlerFunc, func(httprequest.PathOperation)) httprequest.PathItem {
	return m
}
func (m *mockPathItem) Options(http.HandlerFunc, func(httprequest.PathOperation)) httprequest.PathItem {
	return m
}
func (m *mockPathItem) Head(http.HandlerFunc, func(httprequest.PathOperation)) httprequest.PathItem {
	return m
}
func (m *mockPathItem) Trace(http.HandlerFunc, func(httprequest.PathOperation)) httprequest.PathItem {
	return m
}

func (m *mockPathItem) Handler() http.HandlerFunc {
	if len(m.handlers) == 0 {
		return m.handler
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if handler, ok := m.handlers[r.Method]; ok && handler != nil {
			handler(w, r)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (m *mockPathItem) Spec(path string, params *jsonschema.Schema) *openapi.PathItem {
	return m.spec
}

func (m *mockPathItem) WrapHandler(method string, fn func(http.HandlerFunc) http.HandlerFunc) {
	if h, ok := m.handlers[method]; ok && h != nil {
		m.handlers[method] = fn(h)
	}
}

// headerSecurityScheme records that it was applied in a response header
type headerSecurityScheme string

func (headerSecurityScheme) Spec() openapi.SecurityScheme {
	return openapi.SecurityScheme{Type: "http", Scheme: "bearer"}
}

func (h headerSecurityScheme) Wrap(handler http.HandlerFunc, scopes []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Scheme-"+string(h), strings.Join(scopes, ","))
		handler(w, r)
	}
}

func (testSecurityScheme) Wrap(handler http.HandlerFunc, scopes []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Security-Scopes", strings.Join(scopes, ","))
		handler(w, r)
	}
}

func (testSecurityScheme) Spec() openapi.SecurityScheme {
	return openapi.SecurityScheme{Type: "http", Scheme: "bearer"}
}

func Test_RegisterPath_001(t *testing.T) {
	assert := assert.New(t)

	// RegisterPath with a relative path joins the prefix
	router := newTestRouter(t, "/api/v1", "")

	called := false
	item := &mockPathItem{
		handler: func(w http.ResponseWriter, r *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		},
		spec: &openapi.PathItem{Summary: "Test"},
	}
	assert.NoError(router.RegisterPath("items", nil, item))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/items", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.True(called)
	assert.Equal(http.StatusOK, rec.Code)
}

func Test_RegisterPath_002(t *testing.T) {
	assert := assert.New(t)

	// RegisterPath with an absolute path ignores the prefix
	router := newTestRouter(t, "/api/v1", "")

	item := &mockPathItem{
		handler: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte("absolute"))
		},
	}
	assert.NoError(router.RegisterPath("/health", nil, item))

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusOK, rec.Code)
	assert.Equal("absolute", rec.Body.String())
}

func Test_RegisterPath_003(t *testing.T) {
	assert := assert.New(t)

	// RegisterPath adds spec to the OpenAPI document
	router := newTestRouter(t, "/api", "")

	item := &mockPathItem{
		handler: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
		spec: &openapi.PathItem{
			Summary: "List widgets",
			Get:     &openapi.Operation{Summary: "Get widgets"},
		},
	}
	assert.NoError(router.RegisterPath("widgets", nil, item))

	spec := router.Spec()
	assert.NotNil(spec)

	// Marshal and check the spec contains the path
	data, err := json.Marshal(spec)
	assert.NoError(err)

	var raw map[string]any
	assert.NoError(json.Unmarshal(data, &raw))
	paths, ok := raw["paths"].(map[string]any)
	assert.True(ok)
	_, ok = paths["/api/widgets"]
	assert.True(ok, "expected /api/widgets in spec paths")
}

func Test_RegisterPath_004(t *testing.T) {
	assert := assert.New(t)

	// RegisterPath with nil handler returns an error
	router := newTestRouter(t, "/", "")

	item := &mockPathItem{handler: nil}
	err := router.RegisterPath("broken", nil, item)
	assert.Error(err)
}

func Test_RegisterPath_005(t *testing.T) {
	assert := assert.New(t)

	// RegisterPath always applies middleware
	mw := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Test", "middleware")
			next(w, r)
		}
	}

	router := newTestRouter(t, "/", "", mw)

	item := &mockPathItem{
		handler: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		},
	}
	assert.NoError(router.RegisterPath("test", nil, item))

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusOK, rec.Code)
	assert.Equal("middleware", rec.Header().Get("X-Test"))
}

func Test_RegisterPath_006(t *testing.T) {
	assert := assert.New(t)

	router := newTestRouter(t, "/", "")
	assert.NoError(router.RegisterSecurityScheme("bearerAuth", testSecurityScheme{}))

	item := httprequest.NewPathItem("Secure", "Secure route")
	item.Get(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}, func(op httprequest.PathOperation) { op.Summary("Get secure route").Security("bearerAuth", "read") })

	assert.NoError(router.RegisterPath("secure", nil, item))

	req := httptest.NewRequest(http.MethodGet, "/secure", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(http.StatusNoContent, rec.Code)
	assert.Equal("read", rec.Header().Get("X-Security-Scopes"))
}

func Test_RegisterPath_007(t *testing.T) {
	assert := assert.New(t)

	router := newTestRouter(t, "/", "")

	item := httprequest.NewPathItem("Secure", "Secure route")
	item.Get(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}, func(op httprequest.PathOperation) { op.Summary("Get secure route").Security("missingAuth", "read") })

	err := router.RegisterPath("secure", nil, item)
	assert.Error(err)
	assert.Contains(err.Error(), "security scheme \"missingAuth\" not registered")
}

func Test_RegisterPath_008(t *testing.T) {
	assert := assert.New(t)

	router := newTestRouter(t, "/", "")

	item := httprequest.NewPathItem("Secure", "Secure route")
	item.Get(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}, func(op httprequest.PathOperation) { op.Summary("Get secure route").Security("missingAuth", "read") })

	err := router.RegisterPath("secure", nil, item)
	assert.Error(err)

	spec := router.Spec()
	if assert.NotNil(spec) {
		if spec.Paths != nil {
			_, exists := spec.Paths.MapOfPathItemValues["/secure"]
			assert.False(exists)
		}
	}
}

func Test_mockPathItem_WrapHandler_001(t *testing.T) {
	assert := assert.New(t)

	called := false
	item := &mockPathItem{
		handlers: map[string]http.HandlerFunc{
			http.MethodGet: func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			},
		},
	}

	item.WrapHandler(http.MethodPost, func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Wrapped", "true")
			next(w, r)
		}
	})

	req := httptest.NewRequest(http.MethodGet, "/items", nil)
	rec := httptest.NewRecorder()
	item.Handler()(rec, req)

	assert.True(called)
	assert.Equal(http.StatusNoContent, rec.Code)
	assert.Empty(rec.Header().Get("X-Wrapped"))

	called = false
	item.WrapHandler(http.MethodGet, func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Wrapped", "true")
			next(w, r)
		}
	})

	req = httptest.NewRequest(http.MethodGet, "/items", nil)
	rec = httptest.NewRecorder()
	item.Handler()(rec, req)

	assert.True(called)
	assert.Equal(http.StatusNoContent, rec.Code)
	assert.Equal("true", rec.Header().Get("X-Wrapped"))
}

func Test_RegisterPath_SecurityAlternatives(t *testing.T) {
	assert := assert.New(t)

	router := newTestRouter(t, "/", "")
	assert.NoError(router.RegisterSecurityScheme("apiKey", headerSecurityScheme("Apikey")))
	assert.NoError(router.RegisterSecurityScheme("oauth", headerSecurityScheme("Oauth")))

	item := httprequest.NewPathItem("Secure", "Secure route")
	item.Get(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}, func(op httprequest.PathOperation) {
		op.Summary("Get secure route").Security("apiKey").Security("oauth", "read")
	})
	assert.NoError(router.RegisterPath("secure", nil, item))

	// Both grant access, so the first does, and its headers are kept
	req := httptest.NewRequest(http.MethodGet, "/secure", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	assert.Equal(http.StatusNoContent, rec.Code)
	assert.Contains(rec.Header(), "X-Scheme-Apikey")
	assert.NotContains(rec.Header(), "X-Scheme-Oauth")

	// The specification documents them as alternatives
	op := router.Spec().Paths.MapOfPathItemValues["/secure"].Get
	if assert.NotNil(op) && assert.Len(op.Security, 2) {
		assert.Contains(op.Security[0], "apiKey")
		assert.Contains(op.Security[1], "oauth")
	}
}

// httprouterWithContextCheck returns a router whose route needs either
// scheme, and whose handler writes its context's error
func httprouterWithContextCheck(t *testing.T, token, key *grantScheme) http.Handler {
	t.Helper()
	router := newTestRouter(t, "/", "")
	require.NoError(t, router.RegisterSecurityScheme("token", token))
	require.NoError(t, router.RegisterSecurityScheme("key", key))
	require.NoError(t, router.Register("secure", nil, func(path httprequest.PathItem) {
		path.Get(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprintf(w, "context: %v", r.Context().Err())
		}, func(op httprequest.PathOperation) {
			op.Security("token", "read").Security("key", "read")
		})
	}))
	return router
}

// grantScheme grants access to a request with its header, which is valid,
// and the scopes in X-Scopes, after its delay, and puts its name in the
// request's context, or blocks until its context is cancelled, when it's
// told to
type grantScheme struct {
	name, header string
	delay        time.Duration
	block        bool
	cancelled    chan struct{}
	panic        any    // panics with it, after its delay
	strip        string // deletes the header from its request
	derive       bool   // calls the handler with a context it cancels after
}

type grantedKey struct{}

func (s *grantScheme) Spec() openapi.SecurityScheme {
	return openapi.SecurityScheme{Type: "apiKey", In: "header", Name: s.header}
}

func (s *grantScheme) Wrap(handler http.HandlerFunc, scopes []string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.block {
			<-r.Context().Done()
			close(s.cancelled)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		time.Sleep(s.delay)
		if s.panic != nil {
			panic(s.panic)
		}
		if s.strip != "" {
			r.Header.Del(s.strip)
		}
		if s.derive {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			r = r.WithContext(ctx)
		}
		switch {
		case r.Header.Get(s.header) == "":
			w.WriteHeader(http.StatusUnauthorized)
		case r.Header.Get(s.header) != "valid":
			w.Header().Set("WWW-Authenticate", s.name)
			w.WriteHeader(http.StatusUnauthorized)
		case !slices.Contains(strings.Split(r.Header.Get("X-Scopes"), ","), strings.Join(scopes, ",")):
			http.Error(w, "forbidden by "+s.name, http.StatusForbidden)
		default:
			w.Header().Set("X-Granted-By", s.name)
			handler(w, r.WithContext(context.WithValue(r.Context(), grantedKey{}, s.name)))
		}
	}
}

func Test_SecurityAlternatives(t *testing.T) {
	// serve returns a router whose route needs a token or an API key, and
	// the handler's response, which is the scheme which granted access
	serve := func(t *testing.T, token, key *grantScheme) http.Handler {
		t.Helper()
		router := newTestRouter(t, "/", "")
		require.NoError(t, router.RegisterSecurityScheme("token", token))
		require.NoError(t, router.RegisterSecurityScheme("key", key))
		require.NoError(t, router.Register("secure", nil, func(path httprequest.PathItem) {
			path.Get(func(w http.ResponseWriter, r *http.Request) {
				granted, _ := r.Context().Value(grantedKey{}).(string)
				_, _ = w.Write([]byte(granted))
			}, func(op httprequest.PathOperation) {
				op.Security("token", "read").Security("key", "read")
			})
		}))
		return router
	}
	get := func(handler http.Handler, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/secure", nil)
		for key, value := range headers {
			req.Header.Set(key, value)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	router := serve(t, &grantScheme{name: "token", header: "X-Token"}, &grantScheme{name: "key", header: "X-Key"})

	t.Run("Either", func(t *testing.T) {
		rec := get(router, map[string]string{"X-Token": "valid", "X-Scopes": "read"})
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "token", rec.Body.String(), "the context of the scheme which granted it")
		assert.Equal(t, "token", rec.Header().Get("X-Granted-By"), "with its headers")

		rec = get(router, map[string]string{"X-Key": "valid", "X-Scopes": "read"})
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "key", rec.Body.String())
	})

	t.Run("Both", func(t *testing.T) {
		rec := get(router, map[string]string{"X-Token": "valid", "X-Key": "valid", "X-Scopes": "read"})
		assert.Equal(t, "token", rec.Body.String(), "the first, in order")
	})

	t.Run("Neither", func(t *testing.T) {
		rec := get(router, nil)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		rec = get(router, map[string]string{"X-Key": "invalid"})
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Empty(t, rec.Header().Get("WWW-Authenticate"), "the first's response, not the second's, which has a header")
	})

	t.Run("Forbidden", func(t *testing.T) {
		// Valid, but without the scope, is forbidden, rather than
		// unauthorized, which the other is
		rec := get(router, map[string]string{"X-Key": "valid", "X-Scopes": "write"})
		assert.Equal(t, http.StatusForbidden, rec.Code)
		assert.Contains(t, rec.Body.String(), "forbidden by key")
	})

	t.Run("Order", func(t *testing.T) {
		// The first in order, though it's slower
		slow := serve(t, &grantScheme{name: "token", header: "X-Token", delay: 50 * time.Millisecond}, &grantScheme{name: "key", header: "X-Key"})
		rec := get(slow, map[string]string{"X-Token": "valid", "X-Key": "valid", "X-Scopes": "read"})
		assert.Equal(t, "token", rec.Body.String())
	})

	t.Run("Panic", func(t *testing.T) {
		// A scheme's panic, which is waited for, is the request's, as it is
		// for one scheme, such as to abort it
		panicked := serve(t, &grantScheme{name: "token", header: "X-Token", panic: http.ErrAbortHandler}, &grantScheme{name: "key", header: "X-Key"})
		assert.PanicsWithValue(t, http.ErrAbortHandler, func() {
			get(panicked, map[string]string{"X-Key": "valid", "X-Scopes": "read"})
		})

		// One, after another granted access, is dropped
		later := serve(t, &grantScheme{name: "token", header: "X-Token"}, &grantScheme{name: "key", header: "X-Key", delay: 20 * time.Millisecond, panic: "later"})
		assert.NotPanics(t, func() {
			rec := get(later, map[string]string{"X-Token": "valid", "X-Scopes": "read"})
			assert.Equal(t, "token", rec.Body.String())
		})
	})

	t.Run("Cloned", func(t *testing.T) {
		// A scheme which changes its request's headers doesn't change the
		// others', or the handler's
		stripped := serve(t, &grantScheme{name: "token", header: "X-Token", strip: "X-Key"}, &grantScheme{name: "key", header: "X-Key"})
		for range 20 {
			rec := get(stripped, map[string]string{"X-Key": "valid", "X-Scopes": "read"})
			assert.Equal(t, "key", rec.Body.String())
		}
	})

	t.Run("Cleanup", func(t *testing.T) {
		// The handler runs before the scheme's deferred cleanup, which
		// cancels the context it called it with
		derived := httprouterWithContextCheck(t, &grantScheme{name: "token", header: "X-Token", derive: true}, &grantScheme{name: "key", header: "X-Key"})
		rec := get(derived, map[string]string{"X-Token": "valid", "X-Scopes": "read"})
		assert.Equal(t, "context: <nil>", rec.Body.String())
	})

	t.Run("Cancelled", func(t *testing.T) {
		// Another, which hasn't finished, is cancelled
		blocked := &grantScheme{name: "key", header: "X-Key", block: true, cancelled: make(chan struct{})}
		rec := get(serve(t, &grantScheme{name: "token", header: "X-Token"}, blocked), map[string]string{"X-Token": "valid", "X-Scopes": "read"})
		assert.Equal(t, "token", rec.Body.String())
		select {
		case <-blocked.cancelled:
		case <-time.After(5 * time.Second):
			t.Fatal("the other alternative wasn't cancelled")
		}
	})
}

func Test_RegisterCatchAll_Subtree(t *testing.T) {
	// The prefix, and every path beneath it, which no handler matches, is
	// a JSON 404, even when a file server serves the root, which serves the
	// paths outside the prefix
	router := newTestRouter(t, "/api", "")
	require.NoError(t, router.Register("thing", nil, func(path httprequest.PathItem) {
		path.Get(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}, nil)
	}))
	require.NoError(t, router.RegisterFS("/", fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}, false, nil))
	require.NoError(t, router.RegisterCatchAll("/api", false))
	require.NoError(t, router.RegisterCatchAll("/api", false), "registering it again isn't an error")

	for path, want := range map[string]int{
		"/api/thing":       http.StatusNoContent,
		"/api":             http.StatusNotFound,
		"/api/":            http.StatusNotFound,
		"/api/unknown":     http.StatusNotFound,
		"/api/unknown/too": http.StatusNotFound,
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, want, rec.Code, path)
		if want == http.StatusNotFound {
			assert.Contains(t, rec.Header().Get("Content-Type"), "application/json", path)
		}
	}

	// The root is the file server's
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/missing.css", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, rec.Header().Get("Content-Type"), "application/json")
}

// A page's own files, and a directory, which serves its index.html, are
// revalidated before they're used, and others, such as fonts, aren't
func Test_RegisterFS_003(t *testing.T) {
	assert := assert.New(t)
	router := newTestRouter(t, "/", "")
	fsys := fstest.MapFS{
		"index.html":         &fstest.MapFile{Data: []byte("<html></html>")},
		"index.js":           &fstest.MapFile{Data: []byte("console.log(1)")},
		"index.css":          &fstest.MapFile{Data: []byte("body{}")},
		"fonts/plex.woff2":   &fstest.MapFile{Data: []byte("font")},
		"images/logo.svg":    &fstest.MapFile{Data: []byte("<svg/>")},
		"docs/INDEX.HTML":    &fstest.MapFile{Data: []byte("<html></html>")},
		"docs/sub/index.htm": &fstest.MapFile{Data: []byte("<html></html>")},
	}
	assert.NoError(router.RegisterFS("/", fs.FS(fsys), false, nil))

	for path, want := range map[string]string{
		"/":                 "no-cache",
		"/index.js":         "no-cache",
		"/index.css":        "no-cache",
		"/docs/INDEX.HTML":  "no-cache",
		"/fonts/plex.woff2": "",
		"/images/logo.svg":  "",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(http.StatusOK, rec.Code, path)
		assert.Equal(want, rec.Header().Get("Cache-Control"), path)
	}
}

func TestRouterWebSocketOrigin(t *testing.T) {
	// A WebSocket allows the router's origin, and no other
	router := newTestRouter(t, "/", "https://example.com")
	require.NoError(t, router.safeHandle("/ws", httpresponse.NewWebSocketHandler(func(_ *http.Request, ws httpresponse.WebSocket) error {
		return nil
	}).ServeHTTP))
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws"

	for origin, status := range map[string]int{
		"https://example.com": http.StatusSwitchingProtocols,
		"https://other.com":   http.StatusForbidden,
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
		cancel()
		if assert.NotNil(t, resp, origin) {
			assert.Equal(t, status, resp.StatusCode, origin)
		}
		if err == nil {
			conn.CloseNow()
		}
	}
}

func Test_RegisterPprof(t *testing.T) {
	router := newTestRouter(t, "/api", "")
	require.NoError(t, router.RegisterPprof("debug/pprof", false))
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}

	// The index of the profiles, under the prefix
	rec := get("/api/debug/pprof/")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "goroutine")

	// A profile, as text, and the goroutines' stacks
	rec = get("/api/debug/pprof/heap?debug=1")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "heap profile")
	rec = get("/api/debug/pprof/goroutine?debug=2")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Test_RegisterPprof")

	// The command line, and symbols
	assert.Equal(t, http.StatusOK, get("/api/debug/pprof/cmdline").Code)
	assert.Equal(t, http.StatusOK, get("/api/debug/pprof/symbol").Code)

	// A profile which isn't one is not found
	assert.Equal(t, http.StatusNotFound, get("/api/debug/pprof/unknown").Code)

	// An absolute path, with a trailing slash, is the same path
	router = newTestRouter(t, "/api", "")
	require.NoError(t, router.RegisterPprof("/debug/pprof/", false))
	assert.Equal(t, http.StatusOK, get("/debug/pprof/").Code)
	assert.Equal(t, http.StatusOK, get("/debug/pprof/heap?debug=1").Code)
}

func Test_RegisterFS_TrailingSlash(t *testing.T) {
	fsys := fstest.MapFS{"test.txt": &fstest.MapFile{Data: []byte("Hello")}}

	// An absolute path, or a relative one, with a trailing slash, is the same
	// path, for the files, and in the spec
	for _, path := range []string{"/static/", "static/"} {
		t.Run(path, func(t *testing.T) {
			router := newTestRouter(t, "/", "")
			require.NoError(t, router.RegisterFS(path, fs.FS(fsys), false, &openapi.PathItem{Summary: "Static"}))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/test.txt", nil))
			assert.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Body.String(), "Hello")
			_, exists := router.Spec().Paths.MapOfPathItemValues["/static"]
			assert.True(t, exists, "the spec's path has no trailing slash")
		})
	}
}
