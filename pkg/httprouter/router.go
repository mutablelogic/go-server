// Package httprouter provides an HTTP request router with built-in cross-origin
// request forgery (CSRF) protection, middleware support, and OpenAPI spec generation.
// Routes are registered under a common path prefix and may optionally pass through
// a middleware chain before reaching the handler.
package httprouter

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"net/http/pprof"
	"path"
	rpprof "runtime/pprof"
	"slices"
	"strings"
	"time"

	// Packages
	httprequest "github.com/mutablelogic/go-server/pkg/httprequest"
	httpresponse "github.com/mutablelogic/go-server/pkg/httpresponse"
	jsonschema "github.com/mutablelogic/go-server/pkg/jsonschema"
	openapi_ops "github.com/mutablelogic/go-server/pkg/openapi"
	openapi "github.com/mutablelogic/go-server/pkg/openapi/schema"
	types "github.com/mutablelogic/go-server/pkg/types"
	version "github.com/mutablelogic/go-server/pkg/version"
)

////////////////////////////////////////////////////////////////////////////////
// TYPES

// Router is an HTTP request multiplexer that wraps [http.ServeMux] with
// cross-origin protection, an optional middleware chain and an [openapi.Spec]
// that is populated as routes are registered.
type Router struct {
	mux        *http.ServeMux
	prefix     string
	origin     string
	middleware middlewareFuncs
	handler    http.Handler
	spec       *openapi.Spec
	security   map[string]SecurityScheme
}

var _ http.Handler = (*Router)(nil)

////////////////////////////////////////////////////////////////////////////////
// LIFECYCLE

// NewRouter creates a new router with the given prefix, origin, title, version
// and middleware. The prefix is normalised to a path. The origin controls
// cross-origin request handling:
//   - Empty string: same-origin requests only (CSRF enabled, no CORS)
//   - "*": allow all cross-origin requests (CORS enabled, CSRF bypassed)
//   - A specific origin in the form "scheme://host[:port]" (CORS and CSRF
//     enabled, with the origin added as a trusted CSRF origin)
//
// The title and version are used to create the OpenAPI spec for the router.
func NewRouter(ctx context.Context, mux *http.ServeMux, prefix, origin, title, version string, middleware ...HTTPMiddlewareFunc) (*Router, error) {
	if mux == nil {
		return nil, httpresponse.ErrBadRequest.With("mux is nil")
	}

	router := new(Router)
	router.mux = mux
	router.prefix = types.NormalisePath(prefix)
	router.origin = origin
	router.middleware = middlewareFuncs(middleware)
	router.security = make(map[string]SecurityScheme)

	// Create a new OpenAPI spec
	router.spec = openapi.NewSpec(title, version)

	// Build the handler chain depending on the origin policy.
	// When origin is "*" CSRF is bypassed entirely because there is no
	// meaningful CSRF protection when all origins are trusted.
	switch {
	case origin == "*":
		// All origins trusted – CORS only, no CSRF
		router.handler = Cors(origin)(router.mux.ServeHTTP)
	case origin != "":
		// Specific origin – CSRF with trusted origin, wrapped by CORS
		crf := http.NewCrossOriginProtection()
		if err := crf.AddTrustedOrigin(origin); err != nil {
			return nil, err
		}
		router.handler = Cors(origin)(crf.Handler(router.mux).ServeHTTP)
	default:
		// Empty origin – same-origin only, CSRF with no trusted origins
		router.handler = http.NewCrossOriginProtection().Handler(router.mux)
	}

	// Return success
	return router, nil
}

////////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS

// AddMiddleware appends fn to the router's middleware chain. Middleware is
// applied in order: the first added becomes the outermost wrapper and
// executes first when a request arrives.  This method must be called before
// any routes are registered, because routes capture the chain at
// registration time.
func (r *Router) AddMiddleware(fn HTTPMiddlewareFunc) {
	r.middleware = append(r.middleware, fn)
}

// Origin returns the trusted origin configured for cross-origin protection.
// It returns an empty string when only same-origin requests are allowed,
// "*" when all origins are trusted, or a specific "scheme://host[:port]" value.
func (r *Router) Origin() string {
	return r.origin
}

// Prefix returns the normalised path prefix that all relative routes are
// registered under.
func (r *Router) Prefix() string {
	return r.prefix
}

// Spec returns the OpenAPI 3.1 specification for this router. The spec is
// built incrementally as routes are registered via [router.RegisterFunc].
func (r *Router) Spec() *openapi.Spec {
	return r.spec
}

// ServeHTTP dispatches the request to the matching registered handler after
// applying cross-origin protection. It implements the [http.Handler] interface.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.handler.ServeHTTP(w, req)
}

// resolvePath returns path unchanged when it is absolute (starts with "/"),
// otherwise it joins it with the router's prefix.
func (r *Router) resolvePath(path string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	return types.JoinPath(r.prefix, path)
}

// safeHandle registers a handler with the router's ServeMux, recovering from
// panics caused by duplicate patterns. Returns an error instead of panicking.
// WebSockets allow the router's origin by default, as the cross-origin
// protection doesn't check a GET request, which upgrades to one. It's set
// once the ServeMux has matched the request, so a handler which wraps the
// router sees the request's pattern.
func (r *Router) safeHandle(pattern string, handler http.HandlerFunc) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = httpresponse.ErrConflict.Withf("%v", v)
		}
	}()
	r.mux.HandleFunc(pattern, func(w http.ResponseWriter, req *http.Request) {
		handler(w, req.WithContext(httpresponse.WithOrigin(req.Context(), r.origin)))
	})
	return nil
}

// RegisterCatchAll registers a structured-404 handler of the path, and of
// every path beneath it, which another handler doesn't match, so they're
// JSON, rather than Go's plain text. The path "/" is every path, as
// http.ServeMux treats it as a catch-all. Another path, such as the API's
// prefix, /api, is caught, and so is the subtree beneath it, /api/, so an
// unknown path of the API, such as /api/unknown, is JSON, even when the UI,
// at /, is served by a file server.
func (r *Router) RegisterCatchAll(path string, middleware bool) error {
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_ = httpresponse.Error(w, httpresponse.ErrNotFound, req.RequestURI)
	})
	if middleware {
		handler = r.middleware.Wrap(handler)
	}
	path = types.NormalisePath(path)
	patterns := []string{path}
	if path != "/" {
		patterns = append(patterns, path+"/")
	}
	for _, pattern := range patterns {
		if err := r.safeHandle(pattern, handler); err != nil && !errors.Is(err, httpresponse.ErrConflict) {
			return err
		}
	}
	return nil
}

// RegisterOpenAPI registers a handler at path that serves the router's
// [openapi.Spec] as JSON on GET requests and returns 405 Method Not Allowed
// for all other HTTP methods. If path is relative the router prefix is
// prepended; if path is absolute it is used as-is. When middleware is true
// the handler is wrapped by the router's middleware chain.
func (r *Router) RegisterOpenAPI(path string, middleware bool) error {
	handler := func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodGet:
			_ = httpresponse.JSON(w, http.StatusOK, httprequest.Indent(req), r.spec)
		default:
			_ = httpresponse.Error(w, httpresponse.Err(http.StatusMethodNotAllowed), req.Method)
		}
	}
	if middleware {
		handler = r.middleware.Wrap(handler)
	}
	return r.safeHandle(r.resolvePath(path), handler)
}

// RegisterPprof registers Go's profiles, as net/http/pprof serves them, at
// path, and beneath it, for go tool pprof, such as {path}/heap, and
// {path}/profile?seconds=30, which needs the server's write timeout to be
// longer. {path}/ is the index of the profiles. If path is relative the
// router prefix is prepended; if path is absolute it is used as-is. The
// profiles aren't in the OpenAPI spec. When middleware is true the handler is
// wrapped by the router's middleware chain.
//
// The profiles say what the program is doing, and cmdline its arguments, so
// they're for a server which isn't public.
func (r *Router) RegisterPprof(path string, middleware bool) error {
	prefix := types.NormalisePath(r.resolvePath(path))
	if prefix != "/" {
		prefix += "/"
	}
	handler := func(w http.ResponseWriter, req *http.Request) {
		switch name := strings.TrimPrefix(req.URL.Path, prefix); name {
		case "":
			pprof.Index(w, req)
		case "cmdline":
			pprof.Cmdline(w, req)
		case "profile":
			pprof.Profile(w, req)
		case "symbol":
			pprof.Symbol(w, req)
		case "trace":
			pprof.Trace(w, req)
		default:
			if rpprof.Lookup(name) == nil {
				_ = httpresponse.Error(w, httpresponse.ErrNotFound, req.RequestURI)
				return
			}
			pprof.Handler(name).ServeHTTP(w, req)
		}
	}
	if middleware {
		handler = r.middleware.Wrap(handler)
	}
	return r.safeHandle(prefix, handler)
}

// RegisterFS registers a file server at path that serves static assets from
// the given [fs.FS]. If path is relative (does not start with "/") the router
// prefix is prepended; if path is absolute it is used as-is. The combined
// prefix is stripped from incoming requests before the file lookup. A trailing
// slash is ensured so that [http.ServeMux] treats it as a subtree pattern,
// matching all sub-paths.
//
// When spec is non-nil the corresponding [openapi.PathItem] is added to the
// router's OpenAPI specification under the resolved path. When middleware is
// true the handler is wrapped by the router's middleware chain.
//
// Files are served with a Last-Modified of the build time. A page's own
// files, its HTML, scripts and styles, and a directory, which serves its
// index.html, are also served with Cache-Control: no-cache, so a browser
// checks them before it uses its copy, and a new build is used as soon as
// it's served. Others, such as fonts and images, can be used without.
func (r *Router) RegisterFS(path string, fs fs.FS, middleware bool, spec *openapi.PathItem) error {
	path = types.NormalisePath(r.resolvePath(path))
	prefix := path
	if prefix != "/" {
		prefix += "/"
	}
	if spec != nil {
		r.spec.AddPath(path, spec)
	}
	handler := withPageNoCache(withLastModified(version.BuildTime(), http.StripPrefix(prefix, http.FileServer(http.FS(fs))))).ServeHTTP
	if middleware {
		handler = r.middleware.Wrap(handler)
	}
	return r.safeHandle(prefix, handler)
}

// Register registers a [PathItem] handler at path. If path is relative
// the router prefix is prepended. A path parameter whose format in params is
// "password", such as a token, is secret, and is left out of the log, and
// the traces, of the path's requests. Any security schemes referenced by the
// path item's OpenAPI operations must already be registered on the router;
// matching handlers are wrapped with those security schemes before the
// router's middleware chain is applied.
func (r *Router) Register(path string, params *jsonschema.Schema, fn func(pathitem httprequest.PathItem)) error {
	// Resolve the path with the router prefix
	path = r.resolvePath(path)
	pathitem := httprequest.NewPathItem("SUMMARY", "DESCRIPTION")

	// Populate the path item by calling the provided function
	fn(pathitem)

	// Register the path item
	return r.RegisterPath(path, params, pathitem)
}

// RegisterPath registers a [PathItem] handler at path. If path is relative
// the router prefix is prepended. A path parameter whose format in params is
// "password", such as a token, is secret, and is left out of the log, and
// the traces, of the path's requests. Any security schemes referenced by the
// path item's OpenAPI operations must already be registered on the router;
// matching handlers are wrapped with those security schemes before the
// router's middleware chain is applied.
func (r *Router) RegisterPath(path string, params *jsonschema.Schema, pathitem httprequest.PathItem) error {
	// Resolve the path with the router prefix
	path = r.resolvePath(path)

	// OpenAPI spec is optional, but if provided, add the path to the spec
	// and wrap per-method handlers with their security requirements
	spec := pathitem.Spec(path, params)
	if spec != nil {
		var registerErr error

		// Look at security requirements for each operation and apply any
		// corresponding middleware to the per-method handler
		openapi_ops.Operations(spec, func(method string, op *openapi.Operation) {
			if registerErr != nil {
				return
			}
			// Each requirement is an alternative, whose schemes are all
			// required, in the order of their names
			alternatives := make([]wrapFunc, 0, len(op.Security))
			for _, requirement := range op.Security {
				names := slices.Sorted(maps.Keys(requirement))
				wraps := make([]wrapFunc, 0, len(names))
				for _, name := range names {
					scheme, ok := r.security[name]
					if !ok {
						registerErr = httpresponse.ErrNotImplemented.Withf("security scheme %q not registered for %s %s", name, method, path)
						return
					}
					scopes := requirement[name]
					wraps = append(wraps, func(next http.HandlerFunc) http.HandlerFunc {
						return scheme.Wrap(next, scopes)
					})
				}
				alternatives = append(alternatives, allOf(wraps))
			}

			// One alternative wraps the handler, and more than one run at
			// once, in a parent
			switch len(alternatives) {
			case 0:
			case 1:
				pathitem.WrapHandler(method, alternatives[0])
			default:
				pathitem.WrapHandler(method, anyOf(alternatives))
			}
		})
		if registerErr != nil {
			return registerErr
		}
		r.spec.AddPath(path, spec)
	}

	// Get handler or fall back to method-not-allowed
	handler := pathitem.Handler()
	if handler == nil {
		return httpresponse.ErrNotImplemented.Withf("path item %q has no handlers", path)
	}

	// Register the handler, whose path parameters which are secret are left
	// out of the log, and the traces, of every request which the path
	// matches, whichever middleware, or method, answers
	wrapped := r.middleware.Wrap(handler)
	if names := secretParameters(spec); len(names) > 0 {
		wrapped = httprequest.Redact(wrapped, names...)
	}
	return r.safeHandle(path, wrapped)
}

////////////////////////////////////////////////////////////////////////////////
// PRIVATE METHODS

// secretParameters returns the names of the path's parameters which are
// secret, whose format is password
func secretParameters(spec *openapi.PathItem) []string {
	if spec == nil {
		return nil
	}
	var names []string
	for _, param := range spec.Parameters {
		if param.In == openapi.ParameterInPath && param.Schema != nil && param.Schema.Format == "password" {
			names = append(names, param.Name)
		}
	}
	return names
}

// pageExts are the extensions of a page's own files, which change with each
// build, and whose names don't
var pageExts = map[string]bool{".html": true, ".htm": true, ".js": true, ".mjs": true, ".css": true}

// withPageNoCache serves a page's own files, and a directory, which serves
// its index.html, with Cache-Control: no-cache, so a browser revalidates
// them before it uses its copy
func withPageNoCache(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if p := req.URL.Path; strings.HasSuffix(p, "/") || pageExts[strings.ToLower(path.Ext(p))] {
			w.Header().Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, req)
	})
}

func withLastModified(modified time.Time, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !modified.IsZero() && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
			w.Header().Set("Last-Modified", modified.UTC().Format(http.TimeFormat))
			if ifModifiedSince(req, modified) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		next.ServeHTTP(w, req)
	})
}

func ifModifiedSince(req *http.Request, modified time.Time) bool {
	if modified.IsZero() {
		return false
	}
	value := req.Header.Get("If-Modified-Since")
	if value == "" {
		return false
	}
	ifModifiedSince, err := http.ParseTime(value)
	if err != nil {
		return false
	}
	modified = modified.Truncate(time.Second)
	return !modified.After(ifModifiedSince)
}
