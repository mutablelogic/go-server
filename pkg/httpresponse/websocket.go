package httpresponse

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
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
	origin bool // An origin option was given
	limit  int64
	ping   time.Duration
}

// originKey is the context key of the origins a WebSocket allows by default
type originKey struct{}

type websocketConn struct {
	conn    *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	recvCh  chan WebSocketMessage
	reading atomic.Bool // The reader is waiting for a message, so it reads a pong
	close   sync.Once
	err     error
	signal  *shutdownSignal // The server's shutdown signal, or nil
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
// away is closed. By default, the allowed origins are those of the
// request's context, which a router sets, as WithOrigin does, or else only
// the request's host, and messages are at most DefaultWebSocketReadLimit
// bytes.
//
// Messages are read as soon as the connection is open. A message which
// hasn't been received from Recv holds back the next, and the client isn't
// pinged while it does, as a pong isn't read.
//
// When an option isn't valid, the request isn't a WebSocket request, or its
// origin isn't allowed, the error is written as the response, and returned.
func NewWebSocket(w http.ResponseWriter, r *http.Request, opts ...WebSocketOpt) (WebSocketConn, error) {
	if w == nil {
		return nil, ErrBadRequest.With("response writer is nil")
	}
	if r == nil {
		err := ErrBadRequest.With("request is nil")
		_ = Error(w, err)
		return nil, err
	}
	o := websocketOpts{limit: DefaultWebSocketReadLimit, ping: DefaultWebSocketPing}
	for _, opt := range opts {
		if err := opt(&o); err != nil {
			_ = Error(w, err)
			return nil, err
		}
	}
	if origin, ok := r.Context().Value(originKey{}).(string); ok && !o.origin {
		_ = WithWebSocketOrigin(origin)(&o)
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
		conn:   conn,
		ctx:    ctx,
		cancel: cancel,
		recvCh: make(chan WebSocketMessage),
		signal: signalFor(r.Context()),
	}
	if !self.signal.add() {
		// The server is already shutting down
		_ = self.closeWith(nil)
		return nil, ErrServiceUnavailable.With("server is shutting down")
	}
	go self.recvLoop()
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

// WithOrigin returns a context whose WebSockets allow the origin, unless
// WithWebSocketOrigin is given, as that option sets it. A router sets its
// origin on each request's context.
func WithOrigin(ctx context.Context, origin string) context.Context {
	return context.WithValue(ctx, originKey{}, origin)
}

// WithWebSocketOrigin sets the origins which are allowed, as a router's
// origin is: an empty string for the request's host only, "*" for any, or
// a scheme and host, such as https://example.com, for that one too. It
// replaces the origin of the request's context, and can be given more than
// once.
func WithWebSocketOrigin(origin string) WebSocketOpt {
	return func(o *websocketOpts) error {
		o.origin = true
		switch value := strings.TrimSpace(origin); value {
		case "":
			o.accept.InsecureSkipVerify = false
		case "*":
			o.accept.InsecureSkipVerify = true
		default:
			o.accept.OriginPatterns = append(o.accept.OriginPatterns, value)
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
// when the connection is
func (ws *websocketConn) Recv() <-chan WebSocketMessage {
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

// recvLoop reads each message, and sends it to the channel, until the
// connection closes. It reads pongs while it waits for a message.
func (ws *websocketConn) recvLoop() {
	defer close(ws.recvCh)
	for {
		ws.reading.Store(true)
		typ, data, err := ws.conn.Read(ws.ctx)
		ws.reading.Store(false)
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

// watch pings the client, while the reader can read its pong, and closes
// the connection when it doesn't answer, or as going away when the server
// shuts down. When the connection's context is done, for any reason, the
// connection is closed.
func (ws *websocketConn) watch(interval time.Duration) {
	defer ws.signal.release()
	defer ws.closeNow()

	var tick <-chan time.Time
	if interval > 0 {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		tick = ticker.C
	}
	var pong chan error // The answer to the ping in progress, or nil
	for {
		select {
		case <-ws.ctx.Done():
			return
		case <-ws.signal.closing():
			// The ping in progress is in its own goroutine, so it doesn't
			// hold up the close
			_ = ws.closeWith(nil)
			return
		case <-tick:
			if pong != nil || !ws.reading.Load() {
				continue
			}
			pong = make(chan error, 1)
			go func(pong chan<- error) {
				ctx, cancel := context.WithTimeout(ws.ctx, interval)
				defer cancel()
				pong <- ws.conn.Ping(ctx)
			}(pong)
		case err := <-pong:
			pong = nil
			// A pong isn't read while the reader holds a message, so the
			// client is only closed when the reader was waiting for one
			if err != nil && ws.ctx.Err() == nil && ws.reading.Load() {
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
		if err == nil {
			select {
			case <-ws.signal.closing():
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

// closeNow closes the connection without a close handshake, unless it's
// closed, and cancels its context
func (ws *websocketConn) closeNow() {
	_ = ws.conn.CloseNow()
	ws.cancel()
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
