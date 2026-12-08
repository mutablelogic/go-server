package httprequest

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	// Packages
	httpresponse "github.com/mutablelogic/go-server/pkg/httpresponse"
	jsonschema "github.com/mutablelogic/go-server/pkg/jsonschema"
	openapi_op "github.com/mutablelogic/go-server/pkg/openapi"
	openapi "github.com/mutablelogic/go-server/pkg/openapi/schema"
	types "github.com/mutablelogic/go-server/pkg/types"
)

///////////////////////////////////////////////////////////////////////////////
// INTERFACES

type PathItem interface {
	// Add one or more tags to the path item.
	// Tags are used to group operations in the OpenAPI document.
	Tag(...string) PathItem

	// Get registers a GET handler with the given summary and operation options.
	Get(handler http.HandlerFunc, fn func(PathOperation)) PathItem

	// Put registers a PUT handler with the given summary and operation options.
	Put(handler http.HandlerFunc, fn func(PathOperation)) PathItem

	// Post registers a POST handler with the given summary and operation options.
	Post(handler http.HandlerFunc, fn func(PathOperation)) PathItem

	// Delete registers a DELETE handler with the given summary and operation options.
	Delete(handler http.HandlerFunc, fn func(PathOperation)) PathItem

	// Patch registers a PATCH handler with the given summary and operation options.
	Patch(handler http.HandlerFunc, fn func(PathOperation)) PathItem

	// Options registers an OPTIONS handler with the given summary and operation options.
	Options(handler http.HandlerFunc, fn func(PathOperation)) PathItem

	// Head registers a HEAD handler with the given summary and operation options.
	Head(handler http.HandlerFunc, fn func(PathOperation)) PathItem

	// Trace registers a TRACE handler with the given summary and operation options.
	Trace(handler http.HandlerFunc, fn func(PathOperation)) PathItem

	// Handler returns the http.HandlerFunc that handles the PathItem
	Handler() http.HandlerFunc

	// Spec returns the openapi.PathItem for a path with optional path parameters
	Spec(string, *jsonschema.Schema) *openapi.PathItem

	// WrapHandler wraps the handler for a specific HTTP method with middleware.
	// The method should be an uppercase HTTP method name (GET, POST, etc.).
	// If no handler is registered for the method, the call is a no-op.
	WrapHandler(method string, fn func(http.HandlerFunc) http.HandlerFunc)
}

type PathOperation interface {
	// Add one or more tags to the operation.
	Tags(...string) PathOperation

	// Set the summary for the operation.
	Summary(string) PathOperation

	// Set the description for the operation.
	Description(string) PathOperation

	// Set the query parameters for the operation from a JSON schema.
	Query(*jsonschema.Schema) PathOperation

	// Mark the operation as deprecated.
	Deprecated() PathOperation

	// Add a request body for the operation with the given schema, for each of the
	// content types, or "application/json" if none is provided. It can be called
	// more than once, to accept content types with different schemas, such as
	// JSON and a multipart form.
	RequestBody(schema *jsonschema.Schema, contentType ...string) PathOperation

	// Add a JSON response for the operation with the given status code and schema.
	// An optional description can be provided; if not, the default HTTP status text will be used.
	// A response with another content type for the same status code is kept, so a status code
	// can have more than one content type.
	JSONResponse(status int, schema *jsonschema.Schema, description ...string) PathOperation

	// Add a text/event-stream response for the operation with the given status code, for a
	// stream of server-sent events. An optional description can be provided; if not, the
	// default HTTP status text will be used. A response with another content type for the
	// same status code is kept.
	TextStreamResponse(status int, description ...string) PathOperation

	// Add a 101 Switching Protocols response, without content, for an operation which
	// upgrades to a WebSocket. An optional description, such as of the messages, can be
	// provided; if not, the default HTTP status text will be used.
	WebSocketResponse(description ...string) PathOperation

	// Add an error response for the operation with the given status code.
	// An optional description can be provided; if not, the default HTTP status text will be used.
	ErrorResponse(status int, description ...string) PathOperation

	// Add a 204 No Content response, without content, for the operation. An optional
	// description can be provided; if not, the default HTTP status text will be used.
	EmptyResponse(description ...string) PathOperation

	// Return a response for the operation with the given status code and content type.
	// An optional description can be provided; if not, the default HTTP status text will be used.
	// A response with another content type for the same status code is kept. An empty content
	// type is a response without content, such as 304 Not Modified.
	Response(status int, contentType string, description ...string) PathOperation

	// Require the named security scheme, with optional scopes, for the operation.
	// The scheme must be registered with the router before the path is registered.
	// Calling Security more than once adds alternatives, any of which grants
	// access, which the router runs at once, as SecurityScheme says.
	Security(scheme string, scopes ...string) PathOperation
}

///////////////////////////////////////////////////////////////////////////////
// TYPES

type pathitem struct {
	spec     openapi.PathItem
	tags     []string
	handlers map[string]http.HandlerFunc
}

type pathoperation struct {
	spec *openapi.Operation
}

var _ PathItem = (*pathitem)(nil)

///////////////////////////////////////////////////////////////////////////////
// LIFECYCLE

// NewPathItem creates a new path item with the given summary, description and tags.
func NewPathItem(summary, description string, tags ...string) *pathitem {
	self := new(pathitem)

	// Set the spec, parameters and handler
	self.spec = openapi.PathItem{
		Summary:     summary,
		Description: description,
	}
	self.handlers = make(map[string]http.HandlerFunc, 5)
	self.tags = tags

	// Return success
	return self
}

///////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS - PATH ITEM

// Add one or more tags to the path item.
// Tags are used to group operations in the OpenAPI document.
func (p *pathitem) Tag(tags ...string) PathItem {
	p.tags = append(p.tags, tags...)
	return p
}

// Return a new PathOperation for the path item.
func (p *pathitem) Get(handler http.HandlerFunc, fn func(PathOperation)) PathItem {
	p.handlers[http.MethodGet] = handler
	p.spec.Get = types.Ptr(openapi_op.Operation(http.MethodGet, openapi_op.WithTags(p.tags...)))
	if fn != nil {
		fn(&pathoperation{spec: p.spec.Get})
	}
	return p
}

// Return a new PathOperation for the path item.
func (p *pathitem) Put(handler http.HandlerFunc, fn func(PathOperation)) PathItem {
	p.handlers[http.MethodPut] = handler
	p.spec.Put = types.Ptr(openapi_op.Operation(http.MethodPut, openapi_op.WithTags(p.tags...)))
	if fn != nil {
		fn(&pathoperation{spec: p.spec.Put})
	}
	return p
}

// Return a new PathOperation for the path item.
func (p *pathitem) Post(handler http.HandlerFunc, fn func(PathOperation)) PathItem {
	p.handlers[http.MethodPost] = handler
	p.spec.Post = types.Ptr(openapi_op.Operation(http.MethodPost, openapi_op.WithTags(p.tags...)))
	if fn != nil {
		fn(&pathoperation{spec: p.spec.Post})
	}
	return p
}

// Return a new PathOperation for the path item.
func (p *pathitem) Delete(handler http.HandlerFunc, fn func(PathOperation)) PathItem {
	p.handlers[http.MethodDelete] = handler
	p.spec.Delete = types.Ptr(openapi_op.Operation(http.MethodDelete, openapi_op.WithTags(p.tags...)))
	if fn != nil {
		fn(&pathoperation{spec: p.spec.Delete})
	}
	return p
}

// Return a new PathOperation for the path item.
func (p *pathitem) Patch(handler http.HandlerFunc, fn func(PathOperation)) PathItem {
	p.handlers[http.MethodPatch] = handler
	p.spec.Patch = types.Ptr(openapi_op.Operation(http.MethodPatch, openapi_op.WithTags(p.tags...)))
	if fn != nil {
		fn(&pathoperation{spec: p.spec.Patch})
	}
	return p
}

// Return a new PathOperation for the path item.
func (p *pathitem) Options(handler http.HandlerFunc, fn func(PathOperation)) PathItem {
	p.handlers[http.MethodOptions] = handler
	p.spec.Options = types.Ptr(openapi_op.Operation(http.MethodOptions, openapi_op.WithTags(p.tags...)))
	if fn != nil {
		fn(&pathoperation{spec: p.spec.Options})
	}
	return p
}

// Return a new PathOperation for the path item.
func (p *pathitem) Head(handler http.HandlerFunc, fn func(PathOperation)) PathItem {
	p.handlers[http.MethodHead] = handler
	p.spec.Head = types.Ptr(openapi_op.Operation(http.MethodHead, openapi_op.WithTags(p.tags...)))
	if fn != nil {
		fn(&pathoperation{spec: p.spec.Head})
	}
	return p
}

// Return a new PathOperation for the path item.
func (p *pathitem) Trace(handler http.HandlerFunc, fn func(PathOperation)) PathItem {
	p.handlers[http.MethodTrace] = handler
	p.spec.Trace = types.Ptr(openapi_op.Operation(http.MethodTrace, openapi_op.WithTags(p.tags...)))
	if fn != nil {
		fn(&pathoperation{spec: p.spec.Trace})
	}
	return p
}

///////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS

// Handler returns an http.HandlerFunc that dispatches to the registered method handler.
// Methods registered with a nil handler are treated as spec-only (they appear in the
// OpenAPI document but return 405 Method Not Allowed at runtime).
func (p *pathitem) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		method := strings.ToUpper(r.Method)
		if handler, ok := p.handlers[method]; ok && handler != nil {
			handler(w, r)
			return
		}
		_ = httpresponse.Error(w, httpresponse.Err(http.StatusMethodNotAllowed), r.Method)
	}
}

// Spec returns the OpenAPI PathItem with path parameters resolved from the pattern.
func (p *pathitem) Spec(path string, params *jsonschema.Schema) *openapi.PathItem {
	p.spec.Parameters = parametersFromPath(path, params)
	return types.Ptr(p.spec)
}

// WrapHandler wraps the handler for a specific HTTP method with the given middleware function.
func (p *pathitem) WrapHandler(method string, fn func(http.HandlerFunc) http.HandlerFunc) {
	if h, ok := p.handlers[method]; ok && h != nil {
		p.handlers[method] = fn(h)
	}
}

///////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS - PATH OPERATION

func (p *pathoperation) Tags(tags ...string) PathOperation {
	p.spec.Tags = append(p.spec.Tags, tags...)
	return p
}

func (p *pathoperation) Summary(summary string) PathOperation {
	p.spec.Summary = summary
	return p
}

func (p *pathoperation) Description(description string) PathOperation {
	p.spec.Description = description
	return p
}

func (p *pathoperation) Query(q *jsonschema.Schema) PathOperation {
	p.spec.Parameters = append(p.spec.Parameters, parametersFromQuery(q)...)
	return p
}

func (p *pathoperation) Deprecated() PathOperation {
	p.spec.Deprecated = true
	return p
}

func (p *pathoperation) JSONResponse(status int, schema *jsonschema.Schema, description ...string) PathOperation {
	p.addResponse(status, types.ContentTypeJSON, schema, description...)
	return p
}

func (p *pathoperation) TextStreamResponse(status int, description ...string) PathOperation {
	p.addResponse(status, types.ContentTypeTextStream, jsonschema.MustFor[string](), description...)
	return p
}

func (p *pathoperation) WebSocketResponse(description ...string) PathOperation {
	p.response(http.StatusSwitchingProtocols, description...)
	return p
}

func (p *pathoperation) Security(scheme string, scopes ...string) PathOperation {
	if scopes == nil {
		scopes = []string{}
	}

	// In OpenAPI, separate security requirements are alternatives, any of
	// which grants access, so each scheme is its own requirement. Its scopes
	// are replaced, when it's added again.
	for _, requirement := range p.spec.Security {
		if _, exists := requirement[scheme]; exists && len(requirement) == 1 {
			requirement[scheme] = slices.Clone(scopes)
			return p
		}
	}
	p.spec.Security = append(p.spec.Security, openapi.SecurityRequirement{scheme: slices.Clone(scopes)})
	return p
}

func (p *pathoperation) ErrorResponse(status int, description ...string) PathOperation {
	return p.JSONResponse(status, jsonschema.MustFor[httpresponse.ErrResponse](), description...)
}

func (p *pathoperation) Response(status int, contentType string, description ...string) PathOperation {
	if contentType == "" {
		p.response(status, description...)
	} else {
		p.addResponse(status, contentType, nil, description...)
	}
	return p
}

func (p *pathoperation) EmptyResponse(description ...string) PathOperation {
	// A 204 response has no content, so any content added for it is removed,
	// and the response keeps its description
	response := p.response(http.StatusNoContent, description...)
	response.Content = nil
	p.spec.Responses[strconv.FormatInt(http.StatusNoContent, 10)] = response
	return p
}

// addResponse adds the content type, with its schema, to the response for
// the status code. A response which already exists for the status code keeps
// its other content types, and its description.
func (p *pathoperation) addResponse(status int, contentType string, schema *jsonschema.Schema, description ...string) {
	response := p.response(status, description...)
	if response.Content == nil {
		response.Content = make(map[string]openapi.MediaType)
	}
	response.Content[contentType] = openapi.MediaType{Schema: schema}
	p.spec.Responses[strconv.FormatInt(int64(status), 10)] = response
}

// response returns the response for the status code, adding it with the
// description, or the default HTTP status text, when it doesn't exist. A
// response which already exists keeps its description.
func (p *pathoperation) response(status int, description ...string) openapi.Response {
	if p.spec.Responses == nil {
		p.spec.Responses = make(map[string]openapi.Response)
	}
	statusNum := strconv.FormatInt(int64(status), 10)
	response, exists := p.spec.Responses[statusNum]
	if !exists {
		response.Description = strings.Join(description, " ")
		if response.Description == "" {
			response.Description = http.StatusText(status)
		}
		p.spec.Responses[statusNum] = response
	}
	return response
}

func (p *pathoperation) RequestBody(schema *jsonschema.Schema, contentType ...string) PathOperation {
	if len(contentType) == 0 {
		contentType = []string{types.ContentTypeJSON}
	}
	if p.spec.RequestBody == nil {
		p.spec.RequestBody = &openapi.RequestBody{}
	}
	if p.spec.RequestBody.Content == nil {
		p.spec.RequestBody.Content = make(map[string]openapi.MediaType, len(contentType))
	}
	for _, ct := range contentType {
		p.spec.RequestBody.Content[ct] = openapi.MediaType{
			Schema: schema,
		}
	}
	return p
}

///////////////////////////////////////////////////////////////////////////////
// PRIVATE METHODS

var stringSchema = jsonschema.MustFor[string]()

func parametersFromPath(path string, schema *jsonschema.Schema) []openapi.Parameter {
	path = strings.TrimSpace(types.NormalisePath(path))
	if path == "" || path == "/" {
		return nil
	}

	segments := strings.Split(path, "/")
	params := make([]openapi.Parameter, 0, len(segments))
	seen := make(map[string]struct{}, len(segments))

	for _, segment := range segments {
		if len(segment) < 3 || segment[0] != '{' || segment[len(segment)-1] != '}' {
			continue
		}
		// A wildcard "{name...}" matches the rest of the path, and is named
		// "name". "{$}" matches the end of the path, and is not a parameter.
		name := strings.TrimSpace(segment[1 : len(segment)-1])
		name = strings.TrimSuffix(name, "...")
		if name == "" || name == "$" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}

		params = append(params, openapi.Parameter{
			Name:     name,
			In:       openapi.ParameterInPath,
			Required: true,
			Schema:   stringSchema,
		})

		if schema != nil {
			if prop := schema.Property(name); prop != nil {
				params[len(params)-1].Schema = prop
			}
		}

	}

	return params
}

func parametersFromQuery(q *jsonschema.Schema) []openapi.Parameter {
	if q == nil {
		return nil
	}
	names := make([]string, 0, len(q.Properties))
	for name := range q.Properties {
		names = append(names, name)
	}
	slices.Sort(names)
	params := make([]openapi.Parameter, 0, len(names))
	for _, name := range names {
		params = append(params, openapi.Parameter{
			Name:     name,
			In:       openapi.ParameterInQuery,
			Required: slices.Contains(q.Required, name),
			Schema:   q.Property(name),
		})
	}
	return params
}
