package httpresponse

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	// Packages
	websocket "github.com/coder/websocket"
)

///////////////////////////////////////////////////////////////////////////////
// TYPES

// WebSocket mirrors JSONStream: Recv yields each message from the client,
// and Send writes one message to it.
type WebSocket interface {
	Recv() <-chan WebSocketMessage
	Send(WebSocketMessage) error
}

// WebSocketConn is the richer connection returned by NewWebSocket. It adds
// access to the connection's context and explicit close semantics.
type WebSocketConn interface {
	WebSocket

	// Context is cancelled when the connection closes, the request's
	// context is, or the server shuts down
	Context() context.Context

	// Close closes the connection normally, or as going away when the server
	// is shutting down. It can be called more than once.
	Close() error
}

// WebSocketMessage is a message, which is text, which is UTF-8, or binary
type WebSocketMessage struct {
	Binary bool
	Data   []byte
}

// WebSocketHandlerFunc handles a WebSocket. The error it returns closes the
// connection, as NewWebSocketHandler describes.
type WebSocketHandlerFunc func(req *http.Request, ws WebSocket) error

// WebSocketOpt is an option for NewWebSocket
type WebSocketOpt func(*websocketOpts) error

type websocketOpts struct {
	accept websocket.AcceptOptions
	limit  int64
	ping   time.Duration
}

type websocketConn struct {
	conn     *websocket.Conn
	ctx      context.Context
	cancel   context.CancelFunc
	recvCh   chan WebSocketMessage
	recvOnce sync.Once
	close    sync.Once
	err      error
	shutdown <-chan struct{}
}

///////////////////////////////////////////////////////////////////////////////
// GLOBALS

const (
	// DefaultWebSocketReadLimit is the largest message read, by default
	DefaultWebSocketReadLimit = 1 << 20

	// DefaultWebSocketPing is how often the client is pinged, by default, so
	// a connection which has gone away is closed
	DefaultWebSocketPing = 30 * time.Second

	// websocketErrBase is added to an error's HTTP status code, as the code
	// it closes a connection with: 4000 to 4999 are for applications
	websocketErrBase = 4000

	// maxCloseReason is the most bytes of a close frame's reason
	maxCloseReason = 123
)

///////////////////////////////////////////////////////////////////////////////
// LIFECYCLE

// NewWebSocket upgrades the request to a WebSocket. The server's read and
// write deadlines are cleared, as a WebSocket is open for as long as it's
// used, and the client is pinged instead, so a connection which has gone
// away is closed. By default, only the request's host is an allowed
// origin, and messages are at most DefaultWebSocketReadLimit bytes.
//
// When the request isn't a WebSocket request, or its origin isn't allowed,
// the error has been written as the response, and an error is returned.
func NewWebSocket(w http.ResponseWriter, r *http.Request, opts ...WebSocketOpt) (WebSocketConn, error) {
	if w == nil {
		return nil, ErrBadRequest.With("response writer is nil")
	}
	if r == nil {
		return nil, ErrBadRequest.With("request is nil")
	}
	o := websocketOpts{limit: DefaultWebSocketReadLimit, ping: DefaultWebSocketPing}
	for _, opt := range opts {
		if err := opt(&o); err != nil {
			return nil, err
		}
	}

	// The deadlines stay with the connection when it's taken over, so
	// they're cleared first
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	// Upgrade the connection, which writes the error when it can't be
	conn, err := websocket.Accept(w, r, &o.accept)
	if err != nil {
		return nil, ErrBadRequest.With(err.Error())
	}
	conn.SetReadLimit(o.limit)

	// The connection's context, which is cancelled when it closes
	ctx, cancel := context.WithCancel(r.Context())
	self := &websocketConn{
		conn:     conn,
		ctx:      ctx,
		cancel:   cancel,
		recvCh:   make(chan WebSocketMessage),
		shutdown: shuttingDown(r.Context()),
	}
	go self.watch(o.ping)

	// Return success
	return self, nil
}

// NewWebSocketHandler returns a handler which upgrades a request to a
// WebSocket, and calls fn with it. When fn returns, the connection is
// closed: normally, when it returns nil, or else with its error as the
// reason, and as the code 4000 plus its HTTP status, such as 4404 for
// ErrNotFound, or 1011, an internal error, when it hasn't one. When the
// server is shutting down, it's closed as going away.
func NewWebSocketHandler(fn WebSocketHandlerFunc, opts ...WebSocketOpt) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fn == nil {
			_ = Error(w, ErrInternalError.With("websocket handler is nil"))
			return
		}
		ws, err := NewWebSocket(w, r, opts...)
		if err != nil {
			return
		}
		ws.(*websocketConn).closeWith(fn(r, ws))
	})
}

///////////////////////////////////////////////////////////////////////////////
// OPTIONS

// WithWebSocketOrigin sets the origins which are allowed, as a router's
// origin is: an empty string for the request's host only, "*" for any, or
// a scheme and host, such as https://example.com, for that one too
func WithWebSocketOrigin(origin string) WebSocketOpt {
	return func(o *websocketOpts) error {
		switch origin = strings.TrimSpace(origin); origin {
		case "":
			o.accept.InsecureSkipVerify = false
		case "*":
			o.accept.InsecureSkipVerify = true
		default:
			o.accept.OriginPatterns = append(o.accept.OriginPatterns, origin)
		}
		return nil
	}
}

// WithWebSocketSubprotocols sets the subprotocols which are agreed with the
// client, in order of preference
func WithWebSocketSubprotocols(protocols ...string) WebSocketOpt {
	return func(o *websocketOpts) error {
		o.accept.Subprotocols = append(o.accept.Subprotocols, protocols...)
		return nil
	}
}

// WithWebSocketReadLimit sets the largest message read, in bytes. A larger
// message closes the connection.
func WithWebSocketReadLimit(n int64) WebSocketOpt {
	return func(o *websocketOpts) error {
		if n <= 0 {
			return ErrBadRequest.Withf("read limit must be positive, got %d", n)
		}
		o.limit = n
		return nil
	}
}

// WithWebSocketPing sets how often the client is pinged, and how long it
// has to answer, or zero for never
func WithWebSocketPing(d time.Duration) WebSocketOpt {
	return func(o *websocketOpts) error {
		if d < 0 {
			return ErrBadRequest.Withf("ping must not be negative, got %v", d)
		}
		o.ping = d
		return nil
	}
}

///////////////////////////////////////////////////////////////////////////////
// PUBLIC METHODS

// Context returns the connection's context
func (ws *websocketConn) Context() context.Context {
	return ws.ctx
}

// Recv returns a channel of the messages from the client, which is closed
// when the connection is. Messages are read as the channel is received
// from, so a pong is only read between them.
func (ws *websocketConn) Recv() <-chan WebSocketMessage {
	ws.recvOnce.Do(func() {
		go ws.recvLoop()
	})
	return ws.recvCh
}

// Send writes a message to the client
func (ws *websocketConn) Send(message WebSocketMessage) error {
	typ := websocket.MessageText
	if message.Binary {
		typ = websocket.MessageBinary
	} else if !utf8.Valid(message.Data) {
		return ErrBadRequest.With("text message isn't UTF-8")
	}
	return ws.conn.Write(ws.ctx, typ, message.Data)
}

// Close closes the connection normally, or as going away when the server is
// shutting down
func (ws *websocketConn) Close() error {
	return ws.closeWith(nil)
}

///////////////////////////////////////////////////////////////////////////////
// PRIVATE METHODS

// recvLoop sends each message read to the channel, until the connection
// closes
func (ws *websocketConn) recvLoop() {
	defer close(ws.recvCh)
	for {
		typ, data, err := ws.conn.Read(ws.ctx)
		if err != nil {
			ws.cancel()
			return
		}
		select {
		case <-ws.ctx.Done():
			return
		case ws.recvCh <- WebSocketMessage{Binary: typ == websocket.MessageBinary, Data: data}:
		}
	}
}

// watch pings the client, and closes the connection when it doesn't
// answer, or the server shuts down, until the connection closes
func (ws *websocketConn) watch(interval time.Duration) {
	var tick <-chan time.Time
	if interval > 0 {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		tick = ticker.C
	}
	for {
		select {
		case <-ws.ctx.Done():
			return
		case <-ws.shutdown:
			_ = ws.closeWith(nil)
			return
		case <-tick:
			ctx, cancel := context.WithTimeout(ws.ctx, interval)
			err := ws.conn.Ping(ctx)
			cancel()
			if err != nil && ws.ctx.Err() == nil {
				_ = ws.conn.CloseNow()
				ws.cancel()
				return
			}
		}
	}
}

// closeWith closes the connection, once, with the code and reason of the
// error, or normally, or as going away when the server is shutting down
func (ws *websocketConn) closeWith(err error) error {
	ws.close.Do(func() {
		code, reason := closeStatus(err)
		if ws.shutdown != nil && err == nil {
			select {
			case <-ws.shutdown:
				code, reason = websocket.StatusGoingAway, "server is shutting down"
			default:
			}
		}
		ws.err = ws.conn.Close(code, reason)
		ws.cancel()
		if errors.As(ws.err, new(websocket.CloseError)) || errors.Is(ws.err, context.Canceled) {
			ws.err = nil
		}
	})
	return ws.err
}

///////////////////////////////////////////////////////////////////////////////
// PRIVATE FUNCTIONS

// closeStatus returns the code and reason a connection is closed with, for
// an error: normal without one, 4000 plus its HTTP status with one, or an
// internal error
func closeStatus(err error) (websocket.StatusCode, string) {
	if err == nil {
		return websocket.StatusNormalClosure, ""
	}
	code := websocket.StatusInternalError
	var status Err
	if errors.As(err, &status) && status >= 100 && status < 1000 {
		code = websocket.StatusCode(websocketErrBase + int(status))
	}
	return code, truncate(err.Error(), maxCloseReason)
}

// truncate returns s in at most n bytes, without cutting a character
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
