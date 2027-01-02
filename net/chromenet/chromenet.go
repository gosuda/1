package chromenet

import (
	"context"
	"net/http"

	"gosuda.org/chromenet/client"
)

// Options configures browser signature and engine behavior.
type Options = client.Options

// Transport implements net/http.RoundTripper using the isolated Chromium network engine.
type Transport = client.Transport

// NetError is a request failure reported by Chromium's network stack.
type NetError = client.NetError

// SessionError is the close of a WebTransport session.
type SessionError = client.SessionError

// StreamError is a WebTransport stream aborted by the peer.
type StreamError = client.StreamError

// WebTransportSession defines the public session interface for WebTransport.
type WebTransportSession = client.WebTransportSession

// WebSocketConn defines the WebSocket client interface.
type WebSocketConn = client.WebSocketConn

// RequestPriority controls Chromium's net::RequestPriority for HTTP/2 and HTTP/3 stream
// scheduling and RFC 9218 Priority header generation.
type RequestPriority = client.RequestPriority

// Platform values for Options.Platform.
const (
	PlatformWindows = client.PlatformWindows
	PlatformMacOS   = client.PlatformMacOS
	PlatformLinux   = client.PlatformLinux
)

// Request priorities for WithRequestPriority.
const (
	PriorityDefault   = client.PriorityDefault
	PriorityThrottled = client.PriorityThrottled
	PriorityIdle      = client.PriorityIdle
	PriorityLowest    = client.PriorityLowest
	PriorityLow       = client.PriorityLow
	PriorityMedium    = client.PriorityMedium
	PriorityHighest   = client.PriorityHighest
)

// WebSocket message types.
const (
	TextMessage   = client.TextMessage
	BinaryMessage = client.BinaryMessage
	CloseMessage  = client.CloseMessage
	PingMessage   = client.PingMessage
	PongMessage   = client.PongMessage
)

// NewTransport constructs a new Transport configured with the given Options.
func NewTransport(opts Options) *Transport {
	return client.NewTransport(opts)
}

// ChromeVersion returns the full Chromium version of the embedded engine (e.g. "157.0.8103.78").
func ChromeVersion() string {
	return client.ChromeVersion()
}

// ChromeMajor returns the Chromium major version of the embedded engine (e.g. 157).
func ChromeMajor() int {
	return client.ChromeMajor()
}

// ChromeSecChUa returns the Sec-CH-UA header value (including Chromium's deterministic GREASE
// brand and permutation) for the embedded Chromium version.
func ChromeSecChUa() string {
	return client.ChromeSecChUa()
}

// WithHeaderOrder returns a copy of ctx instructing Transport.RoundTrip to emit request headers
// in the given order (matched case-insensitively). Calling WithHeaderOrder(ctx) with no arguments
// resets any inherited custom order back to Chrome's default.
func WithHeaderOrder(ctx context.Context, order ...string) context.Context {
	return client.WithHeaderOrder(ctx, order...)
}

// WithRequestPriority returns a copy of ctx with the given Chromium RequestPriority for
// Transport.RoundTrip. Passing PriorityDefault resets an inherited priority back to default.
func WithRequestPriority(ctx context.Context, p RequestPriority) context.Context {
	return client.WithRequestPriority(ctx, p)
}

// DialWebTransportHeader is DialWebTransport with extra CONNECT request headers.
func DialWebTransportHeader(ctx context.Context, url string, header http.Header, opts Options) (WebTransportSession, error) {
	return client.DialWebTransportHeader(ctx, url, header, opts)
}

// DialWebTransport establishes a WebTransport session over HTTP/3 through the Chromium network stack.
func DialWebTransport(ctx context.Context, url string, opts Options) (WebTransportSession, error) {
	return client.DialWebTransport(ctx, url, opts)
}

// DialWebSocketHeader is DialWebSocket with extra handshake request headers, such as
// Sec-WebSocket-Protocol and Origin.
func DialWebSocketHeader(ctx context.Context, url string, header http.Header, opts Options) (WebSocketConn, *http.Response, error) {
	return client.DialWebSocketHeader(ctx, url, header, opts)
}

// DialWebSocket establishes a WebSocket connection through the Chromium network stack.
func DialWebSocket(ctx context.Context, url string, opts Options) (WebSocketConn, *http.Response, error) {
	return client.DialWebSocket(ctx, url, opts)
}
