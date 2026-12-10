package tests

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go/http3"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"

	"gosuda.org/chromenet/client"
)

const requestTimeout = 30 * time.Second

func newTransport(t *testing.T, opts client.Options) *client.Transport {
	t.Helper()
	tr := client.NewTransport(opts)
	t.Cleanup(func() { _ = tr.Close() })
	return tr
}

func newRequest(t *testing.T, ctx context.Context, method, url string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	return req
}

// roundTrip performs one request and reads the whole response body.
func roundTrip(t *testing.T, tr http.RoundTripper, req *http.Request) (*http.Response, []byte) {
	t.Helper()
	resp, err := tr.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip %s %s: %v", req.Method, req.URL, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body of %s %s: %v", req.Method, req.URL, err)
	}
	return resp, body
}

func pseudoRandomBytes(n int, seed int64) []byte {
	b := make([]byte, n)
	_, _ = rand.NewChaCha8([32]byte{byte(seed)}).Read(b)
	return b
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestTransport_HTTP1Get(t *testing.T) {
	var gotMethod, gotURI string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotMethod, gotURI = r.Method, r.URL.RequestURI()
		mu.Unlock()
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Reply", "pong")
		w.Header().Add("Set-Cookie", "a=1")
		w.Header().Add("Set-Cookie", "b=2")
		w.Header().Set("Content-Length", "11")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("hello world"))
	}))
	defer srv.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	resp, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, srv.URL+"/path?q=1&r=a%20b", nil))

	if resp.StatusCode != http.StatusCreated {
		t.Errorf("status = %d; want 201", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Status, "201") {
		t.Errorf("Status = %q; want prefix 201", resp.Status)
	}
	if resp.ProtoMajor != 1 || resp.ProtoMinor != 1 {
		t.Errorf("protocol = %d.%d; want 1.1", resp.ProtoMajor, resp.ProtoMinor)
	}
	if string(body) != "hello world" {
		t.Errorf("body = %q; want %q", body, "hello world")
	}
	if resp.ContentLength != 11 {
		t.Errorf("ContentLength = %d; want 11", resp.ContentLength)
	}
	if got := resp.Header.Get("X-Reply"); got != "pong" {
		t.Errorf("X-Reply = %q; want pong", got)
	}
	if got := resp.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := resp.Header.Values("Set-Cookie"); len(got) != 2 || got[0] != "a=1" || got[1] != "b=2" {
		t.Errorf("Set-Cookie = %q; want [a=1 b=2]", got)
	}
	if resp.Request == nil || resp.Request.URL.String() != srv.URL+"/path?q=1&r=a%20b" {
		t.Errorf("resp.Request = %v; want the request that was sent", resp.Request)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotMethod != http.MethodGet || gotURI != "/path?q=1&r=a%20b" {
		t.Errorf("server saw %s %s; want GET /path?q=1&r=a%%20b", gotMethod, gotURI)
	}
}

func TestTransport_HTTP2(t *testing.T) {
	var serverProto atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverProto.Store(int32(r.ProtoMajor))
		_, _ = io.WriteString(w, "over h2")
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	resp, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, srv.URL, nil))
	if resp.ProtoMajor != 2 {
		t.Errorf("resp.ProtoMajor = %d; want 2", resp.ProtoMajor)
	}
	if got := serverProto.Load(); got != 2 {
		t.Errorf("server saw HTTP/%d; want HTTP/2", got)
	}
	if string(body) != "over h2" {
		t.Errorf("body = %q", body)
	}
}

func TestTransport_HTTP2Disabled(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableHTTP2: true, DisableQUIC: true})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	resp, _ := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, srv.URL, nil))
	if resp.ProtoMajor != 1 {
		t.Errorf("resp.ProtoMajor = %d with DisableHTTP2; want 1", resp.ProtoMajor)
	}
}

func TestTransport_RequestHeaders(t *testing.T) {
	var mu sync.Mutex
	var seen http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = r.Header.Clone()
		mu.Unlock()
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	do := func(t *testing.T, opts client.Options, mutate func(*http.Request)) http.Header {
		t.Helper()
		req := newRequest(t, ctx, http.MethodGet, srv.URL, nil)
		if mutate != nil {
			mutate(req)
		}
		roundTrip(t, newTransport(t, opts), req)
		mu.Lock()
		defer mu.Unlock()
		return seen
	}

	t.Run("custom and repeated headers", func(t *testing.T) {
		h := do(t, client.Options{}, func(r *http.Request) {
			r.Header.Set("X-Custom", "custom-value")
			r.Header.Add("X-Multi", "one")
			r.Header.Add("X-Multi", "two")
			r.Header.Add("Cookie", "a=1")
			r.Header.Add("Cookie", "b=2")
		})
		if got := h.Get("X-Custom"); got != "custom-value" {
			t.Errorf("X-Custom = %q", got)
		}
		if got := h.Get("X-Multi"); got != "one, two" {
			t.Errorf("X-Multi = %q; want %q", got, "one, two")
		}
		if got := h.Values("Cookie"); len(got) != 1 || got[0] != "a=1; b=2" {
			t.Errorf("Cookie = %q; want a single %q", got, "a=1; b=2")
		}
	})

	t.Run("default User-Agent is Chrome", func(t *testing.T) {
		h := do(t, client.Options{}, nil)
		if ua := h.Get("User-Agent"); !strings.Contains(ua, "Chrome/") {
			t.Errorf("User-Agent = %q; want it to contain Chrome/", ua)
		}
	})

	t.Run("Options.UserAgent", func(t *testing.T) {
		const ua = "chromenet-test/1.0 (custom)"
		h := do(t, client.Options{UserAgent: ua}, nil)
		if got := h.Get("User-Agent"); got != ua {
			t.Errorf("User-Agent = %q; want %q", got, ua)
		}
	})

	t.Run("request User-Agent beats Options.UserAgent", func(t *testing.T) {
		h := do(t, client.Options{UserAgent: "from-options"}, func(r *http.Request) {
			r.Header.Set("User-Agent", "from-request")
		})
		if got := h.Get("User-Agent"); got != "from-request" {
			t.Errorf("User-Agent = %q; want from-request", got)
		}
	})

	t.Run("Options.AcceptLanguage", func(t *testing.T) {
		h := do(t, client.Options{AcceptLanguage: "ko-KR,ko;q=0.9"}, nil)
		if got := h.Get("Accept-Language"); got != "ko-KR,ko;q=0.9" {
			t.Errorf("Accept-Language = %q", got)
		}
	})
}

func TestTransport_RejectsHeaderInjection(t *testing.T) {
	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	req := newRequest(t, ctx, http.MethodGet, "http://127.0.0.1:1/", nil)
	req.Header.Set("X-Evil", "a\nHost: evil.example")
	if resp, err := tr.RoundTrip(req); err == nil {
		resp.Body.Close()
		t.Fatal("RoundTrip accepted a header value containing a line break")
	}

	bad := client.Options{UserAgent: "ua\nX-Injected: 1"}
	req = newRequest(t, ctx, http.MethodGet, "http://127.0.0.1:1/", nil)
	if resp, err := newTransport(t, bad).RoundTrip(req); err == nil {
		resp.Body.Close()
		t.Fatal("RoundTrip accepted an Options.UserAgent containing a line break")
	}
}

func TestTransport_PostKnownLength(t *testing.T) {
	// Not a multiple of the 1 MiB chunk size, and spanning several chunks.
	payload := pseudoRandomBytes(3<<20+17, 1)

	var gotLen atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotLen.Store(r.ContentLength)
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, "%d %s", len(b), sha256Hex(b))
	}))
	defer srv.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	req := newRequest(t, ctx, http.MethodPost, srv.URL, bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/octet-stream")
	if req.ContentLength != int64(len(payload)) {
		t.Fatalf("test setup: ContentLength = %d", req.ContentLength)
	}
	resp, body := roundTrip(t, tr, req)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; body %q", resp.StatusCode, body)
	}
	if want := fmt.Sprintf("%d %s", len(payload), sha256Hex(payload)); string(body) != want {
		t.Errorf("server received %q; want %q", body, want)
	}
	if got := gotLen.Load(); got != int64(len(payload)) {
		t.Errorf("server saw Content-Length %d; want %d", got, len(payload))
	}
}

func TestTransport_PostUnknownLength(t *testing.T) {
	payload := pseudoRandomBytes(3<<20+5, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, "%d %s", len(b), sha256Hex(b))
	}))
	defer srv.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	pr, pw := io.Pipe()
	go func() {
		// Irregular write sizes so chunk boundaries never line up with the engine's.
		rest := payload
		for step := 1000; len(rest) > 0; step = step*3 + 7 {
			n := min(step, len(rest))
			if _, err := pw.Write(rest[:n]); err != nil {
				return
			}
			rest = rest[n:]
		}
		_ = pw.Close()
	}()

	req := newRequest(t, ctx, http.MethodPost, srv.URL, pr)
	if req.ContentLength > 0 {
		t.Fatalf("test setup: ContentLength = %d; want unknown", req.ContentLength)
	}
	resp, body := roundTrip(t, tr, req)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d; body %q", resp.StatusCode, body)
	}
	if want := fmt.Sprintf("%d %s", len(payload), sha256Hex(payload)); string(body) != want {
		t.Errorf("server received %q; want %q", body, want)
	}
}

func TestTransport_PostBodyReadError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer srv.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	boom := errors.New("boom")
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("partial"))
		_ = pw.CloseWithError(boom)
	}()
	resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodPost, srv.URL, pr))
	if err == nil {
		resp.Body.Close()
		t.Fatal("RoundTrip succeeded although the request body failed")
	}
	if !errors.Is(err, boom) {
		t.Errorf("RoundTrip error = %v; want it to wrap the body error", err)
	}
}

func TestTransport_RedirectsAreNotFollowed(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/target", http.StatusFound)
	})
	mux.HandleFunc("/target", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "landed")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	resp, _ := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, srv.URL+"/start", nil))
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d; want 302", resp.StatusCode)
	}
	loc, err := resp.Location()
	if err != nil {
		t.Fatalf("Location: %v (header %q)", err, resp.Header.Get("Location"))
	}
	if loc.String() != srv.URL+"/target" {
		t.Errorf("Location = %s; want %s", loc, srv.URL+"/target")
	}
}

func TestTransport_HTTPClientFollowsRedirects(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/target", http.StatusFound)
	})
	mux.HandleFunc("/target", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "landed")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := &http.Client{Transport: newTransport(t, client.Options{}), Timeout: requestTimeout}
	resp, err := c.Get(srv.URL + "/start")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if resp.StatusCode != http.StatusOK || string(body) != "landed" {
		t.Errorf("got %d %q; want 200 %q", resp.StatusCode, body, "landed")
	}
	if got := resp.Request.URL.String(); got != srv.URL+"/target" {
		t.Errorf("final URL = %s; want %s", got, srv.URL+"/target")
	}
}

func TestTransport_GzipIsDecoded(t *testing.T) {
	plain := bytes.Repeat([]byte("compress me, compress me. "), 8192)
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	_, _ = zw.Write(plain)
	_ = zw.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(compressed.Bytes())
	}))
	defer srv.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	resp, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, srv.URL, nil))
	if !bytes.Equal(body, plain) {
		t.Errorf("body is %d bytes, not the %d-byte plain text", len(body), len(plain))
	}
	if !resp.Uncompressed {
		t.Error("resp.Uncompressed = false; want true")
	}
	if got := resp.Header.Get("Content-Encoding"); got != "" {
		t.Errorf("Content-Encoding = %q after decoding; want none", got)
	}
	if got := resp.Header.Get("Content-Length"); got != "" {
		t.Errorf("Content-Length = %q after decoding; want none", got)
	}
}

func TestTransport_ContextCancelWaitingForHeaders(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(300*time.Millisecond, cancel)

	start := time.Now()
	resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodGet, srv.URL, nil))
	if err == nil {
		resp.Body.Close()
		t.Fatal("RoundTrip succeeded against a server that never responds")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v; want context.Canceled", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("cancellation took %v; want < 5s", d)
	}
}

func TestTransport_ContextCancelDuringBody(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodGet, srv.URL, nil))
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()

	buf := make([]byte, 5)
	if _, err := io.ReadFull(resp.Body, buf); err != nil || string(buf) != "first" {
		t.Fatalf("first chunk = %q, %v", buf, err)
	}

	time.AfterFunc(300*time.Millisecond, cancel)
	start := time.Now()
	_, err = io.ReadAll(resp.Body)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("body read error = %v; want context.Canceled", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("cancellation took %v; want < 5s", d)
	}
}

func TestTransport_ContextDeadline(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodGet, srv.URL, nil))
	if err == nil {
		resp.Body.Close()
		t.Fatal("RoundTrip succeeded against a server that never responds")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v; want context.DeadlineExceeded", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("deadline took %v to fire; want < 5s", d)
	}
}

func TestTransport_ConnectionRefused(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	_ = l.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodGet, "http://"+addr+"/", nil))
	if err == nil {
		resp.Body.Close()
		t.Fatal("RoundTrip to a closed port succeeded")
	}
	var ne *client.NetError
	if !errors.As(err, &ne) {
		t.Fatalf("error = %T %v; want *client.NetError", err, err)
	}
	if ne.Name != "ERR_CONNECTION_REFUSED" || ne.Code != -102 {
		t.Errorf("NetError = %s (%d); want ERR_CONNECTION_REFUSED (-102)", ne.Name, ne.Code)
	}
}

func TestTransport_UntrustedCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "secret")
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	t.Run("verification on", func(t *testing.T) {
		tr := newTransport(t, client.Options{})
		resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodGet, srv.URL, nil))
		if err == nil {
			resp.Body.Close()
			t.Fatal("RoundTrip trusted a self-signed certificate")
		}
		var ne *client.NetError
		if !errors.As(err, &ne) {
			t.Fatalf("error = %T %v; want *client.NetError", err, err)
		}
		if !strings.HasPrefix(ne.Name, "ERR_CERT_") {
			t.Errorf("NetError name = %s; want ERR_CERT_*", ne.Name)
		}
	})

	t.Run("InsecureSkipVerify", func(t *testing.T) {
		tr := newTransport(t, client.Options{InsecureSkipVerify: true})
		_, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, srv.URL, nil))
		if string(body) != "secret" {
			t.Errorf("body = %q", body)
		}
	})
}

func TestTransport_ConcurrentRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		_, _ = io.WriteString(w, "echo:"+r.URL.Query().Get("i"))
	}))
	defer srv.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*requestTimeout)
	defer cancel()

	const n = 32
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/?i=%d", srv.URL, i), nil)
			if err != nil {
				errs <- err
				return
			}
			resp, err := tr.RoundTrip(req)
			if err != nil {
				errs <- fmt.Errorf("request %d: %w", i, err)
				return
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				errs <- fmt.Errorf("request %d: read: %w", i, err)
				return
			}
			if want := fmt.Sprintf("echo:%d", i); string(body) != want {
				errs <- fmt.Errorf("request %d: body %q; want %q", i, body, want)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestTransport_ClosedTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "before")
		w.(http.Flusher).Flush()
		time.Sleep(100 * time.Millisecond)
		_, _ = io.WriteString(w, "-after")
	}))
	defer srv.Close()

	tr := client.NewTransport(client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	// A response obtained before Close stays readable.
	resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodGet, srv.URL, nil))
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()

	if err := tr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "before-after" {
		t.Errorf("body after Close = %q, %v; want %q", body, err, "before-after")
	}

	_, err = tr.RoundTrip(newRequest(t, ctx, http.MethodGet, srv.URL, nil))
	if !errors.Is(err, client.ErrTransportClosed) {
		t.Fatalf("RoundTrip after Close = %v; want client.ErrTransportClosed", err)
	}
}

func TestTransport_LargeStreamingResponse(t *testing.T) {
	data := pseudoRandomBytes(8<<20, 3)
	want := sha256Hex(data)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		flusher := w.(http.Flusher)
		for rest := data; len(rest) > 0; {
			n := min(64<<10, len(rest))
			if _, err := w.Write(rest[:n]); err != nil {
				return
			}
			flusher.Flush()
			rest = rest[n:]
		}
	}))
	defer srv.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*requestTimeout)
	defer cancel()

	resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodGet, srv.URL, nil))
	if err != nil {
		t.Fatalf("RoundTrip: %v", err)
	}
	defer resp.Body.Close()

	h := sha256.New()
	// Odd read size so reads straddle the engine's internal chunk boundaries.
	n, err := io.CopyBuffer(h, struct{ io.Reader }{resp.Body}, make([]byte, 100003))
	if err != nil {
		t.Fatalf("read body after %d bytes: %v", n, err)
	}
	if n != int64(len(data)) {
		t.Errorf("received %d bytes; want %d", n, len(data))
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		t.Errorf("sha256 = %s; want %s", got, want)
	}
}

func TestTransport_EarlyBodyCloseReleasesSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("X"), 4<<20))
	}))
	defer srv.Close()

	tr := newTransport(t, client.Options{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*requestTimeout)
	defer cancel()

	// More abandoned responses than the pool has sessions: each Close must return its session.
	for i := range 64 {
		resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodGet, srv.URL, nil))
		if err != nil {
			t.Fatalf("RoundTrip %d: %v", i, err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatalf("Close %d: %v", i, err)
		}
	}
}

func TestTransport_SequentialConnectionReuse(t *testing.T) {
	t.Run("HTTP/1.1", func(t *testing.T) {
		var mu sync.Mutex
		var addrs []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			addrs = append(addrs, r.RemoteAddr)
			mu.Unlock()
			_, _ = io.WriteString(w, "ok")
		}))
		defer srv.Close()

		tr := newTransport(t, client.Options{})
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()

		for i := range 5 {
			resp, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, srv.URL, nil))
			if resp.StatusCode != http.StatusOK || string(body) != "ok" {
				t.Fatalf("req %d: got %d %q", i, resp.StatusCode, body)
			}
			// Brief idle gap so in-flight concurrency drops to 0 between requests.
			time.Sleep(15 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(addrs) != 5 {
			t.Fatalf("got %d requests; want 5", len(addrs))
		}
		for i := 1; i < len(addrs); i++ {
			if addrs[i] != addrs[0] {
				t.Errorf("request %d used RemoteAddr %s; want reused %s (all: %v)", i, addrs[i], addrs[0], addrs)
			}
		}
	})

	t.Run("HTTP/2", func(t *testing.T) {
		var mu sync.Mutex
		var addrs []string
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			addrs = append(addrs, r.RemoteAddr)
			mu.Unlock()
			_, _ = io.WriteString(w, "h2")
		}))
		srv.EnableHTTP2 = true
		srv.StartTLS()
		defer srv.Close()

		tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()

		for i := range 5 {
			resp, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, srv.URL, nil))
			if resp.ProtoMajor != 2 || string(body) != "h2" {
				t.Fatalf("req %d: proto=%d body=%q", i, resp.ProtoMajor, body)
			}
			time.Sleep(15 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(addrs) != 5 {
			t.Fatalf("got %d requests; want 5", len(addrs))
		}
		for i := 1; i < len(addrs); i++ {
			if addrs[i] != addrs[0] {
				t.Errorf("request %d used RemoteAddr %s; want reused %s (all: %v)", i, addrs[i], addrs[0], addrs)
			}
		}
	})

	t.Run("survives zero active engine handles", func(t *testing.T) {
		var mu sync.Mutex
		var addrs []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			addrs = append(addrs, r.RemoteAddr)
			mu.Unlock()
			_, _ = io.WriteString(w, "ok")
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()

		// Use a dedicated options value and close the pool between requests so active engine
		// handles on the server drop to 0; the server's idle SharedContext TTL must preserve the
		// keep-alive socket.
		ua := fmt.Sprintf("chromenet-ttl-test-%d", time.Now().UnixNano())
		for i := range 2 {
			pool := client.NewClientPool(1, client.DefaultOptions())
			tr := client.NewTransport(client.Options{UserAgent: ua, Pool: pool})
			_, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, srv.URL, nil))
			if string(body) != "ok" {
				t.Fatalf("req %d: body=%q", i, body)
			}
			_ = tr.Close()
			_ = pool.Close()
			time.Sleep(50 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(addrs) != 2 || addrs[0] != addrs[1] {
			t.Errorf("expected connection reuse across zero active handles; got RemoteAddrs %v", addrs)
		}
	})
}

// startDropOnceUploadServer accepts HTTP/1.1 connections:
//   - On conn 1: answers GET /warm with keep-alive, then reads headers + dropAfterBytes of the
//     next POST /upload and closes the socket with no response (simulating a stale keep-alive drop).
//   - On conn 2: reads the full POST /upload body and responds 200 with "<len> <sha256>".
func startDropOnceUploadServer(t *testing.T, dropAfterBytes int64) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	readHTTPHead := func(br *bufio.Reader) (string, int64, error) {
		reqLine, err := br.ReadString('\n')
		if err != nil {
			return "", 0, err
		}
		var cl int64
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return "", 0, err
			}
			trimmed := strings.TrimRight(line, "\r\n")
			if trimmed == "" {
				break
			}
			if k, v, ok := strings.Cut(trimmed, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
				cl, _ = strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			}
		}
		return strings.TrimSpace(reqLine), cl, nil
	}

	var connNum atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			id := connNum.Add(1)
			go func(conn net.Conn, connID int32) {
				defer conn.Close()
				br := bufio.NewReaderSize(conn, 64<<10)
				for {
					reqLine, cl, err := readHTTPHead(br)
					if err != nil {
						return
					}
					if strings.HasPrefix(reqLine, "GET /warm ") {
						_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: keep-alive\r\n\r\nok")
						continue
					}
					if connID == 1 {
						// Drop the reused keep-alive connection during/after reading dropAfterBytes.
						toRead := cl
						if dropAfterBytes >= 0 && dropAfterBytes < toRead {
							toRead = dropAfterBytes
						}
						if toRead > 0 {
							_, _ = io.CopyN(io.Discard, br, toRead)
						}
						return
					}
					body := make([]byte, cl)
					if _, err := io.ReadFull(br, body); err != nil {
						return
					}
					reply := fmt.Sprintf("%d %s", len(body), sha256Hex(body))
					_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(reply), reply)
					return
				}
			}(c, id)
		}
	}()
	return "http://" + ln.Addr().String()
}

func TestTransport_UploadRewind(t *testing.T) {
	t.Run("inline small body rewinds without GetBody", func(t *testing.T) {
		baseURL := startDropOnceUploadServer(t, -1)
		tr := newTransport(t, client.Options{})
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()

		_, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, baseURL+"/warm", nil))
		if string(body) != "ok" {
			t.Fatalf("warm body = %q", body)
		}

		payload := pseudoRandomBytes(64<<10+13, 11)
		req := newRequest(t, ctx, http.MethodPost, baseURL+"/upload", io.NopCloser(bytes.NewReader(payload)))
		req.ContentLength = int64(len(payload))
		req.GetBody = nil

		resp, got := roundTrip(t, tr, req)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body %q", resp.StatusCode, got)
		}
		if want := fmt.Sprintf("%d %s", len(payload), sha256Hex(payload)); string(got) != want {
			t.Errorf("server received %q; want %q", got, want)
		}
	})

	t.Run("streaming body mid-upload rewind with GetBody", func(t *testing.T) {
		baseURL := startDropOnceUploadServer(t, 64<<10)
		tr := newTransport(t, client.Options{})
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()

		_, _ = roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, baseURL+"/warm", nil))

		payload := pseudoRandomBytes(2<<20+31, 12)
		var getBodyCalls atomic.Int32
		req := newRequest(t, ctx, http.MethodPost, baseURL+"/upload", bytes.NewReader(payload))
		req.GetBody = func() (io.ReadCloser, error) {
			getBodyCalls.Add(1)
			return io.NopCloser(bytes.NewReader(payload)), nil
		}

		resp, got := roundTrip(t, tr, req)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body %q", resp.StatusCode, got)
		}
		if want := fmt.Sprintf("%d %s", len(payload), sha256Hex(payload)); string(got) != want {
			t.Errorf("server received %q; want %q", got, want)
		}
		if getBodyCalls.Load() < 1 {
			t.Errorf("GetBody called %d times; want >= 1", getBodyCalls.Load())
		}
	})

	t.Run("streaming body post-EOF rewind with GetBody", func(t *testing.T) {
		baseURL := startDropOnceUploadServer(t, -1)
		tr := newTransport(t, client.Options{})
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()

		_, _ = roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, baseURL+"/warm", nil))

		payload := pseudoRandomBytes(2<<20+7, 13)
		var getBodyCalls atomic.Int32
		req := newRequest(t, ctx, http.MethodPost, baseURL+"/upload", bytes.NewReader(payload))
		req.GetBody = func() (io.ReadCloser, error) {
			getBodyCalls.Add(1)
			return io.NopCloser(bytes.NewReader(payload)), nil
		}

		resp, got := roundTrip(t, tr, req)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; body %q", resp.StatusCode, got)
		}
		if want := fmt.Sprintf("%d %s", len(payload), sha256Hex(payload)); string(got) != want {
			t.Errorf("server received %q; want %q", got, want)
		}
		if getBodyCalls.Load() < 1 {
			t.Errorf("GetBody called %d times; want >= 1", getBodyCalls.Load())
		}
	})

	t.Run("streaming body without GetBody returns ERR_UPLOAD_STREAM_REWIND_NOT_SUPPORTED", func(t *testing.T) {
		baseURL := startDropOnceUploadServer(t, 64<<10)
		tr := newTransport(t, client.Options{})
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()

		_, _ = roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, baseURL+"/warm", nil))

		payload := pseudoRandomBytes(2<<20+19, 14)
		req := newRequest(t, ctx, http.MethodPost, baseURL+"/upload", io.NopCloser(bytes.NewReader(payload)))
		req.ContentLength = int64(len(payload))
		req.GetBody = nil

		resp, err := tr.RoundTrip(req)
		if err == nil {
			resp.Body.Close()
			t.Fatal("RoundTrip succeeded without GetBody although reused connection dropped mid-upload")
		}
		var ne *client.NetError
		if !errors.As(err, &ne) {
			t.Fatalf("error = %T %v; want *client.NetError", err, err)
		}
		if ne.Code != -25 {
			t.Errorf("NetError = %s (%d); want ERR_UPLOAD_STREAM_REWIND_NOT_SUPPORTED (-25)", ne.Name, ne.Code)
		}
	})
}

func TestTransport_EarlyResponseDuringUpload(t *testing.T) {
	run := func(t *testing.T, h2 bool, status int, reply string) {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			buf := make([]byte, 16)
			_, _ = io.ReadFull(r.Body, buf)
			if !h2 {
				w.Header().Set("Connection", "close")
			}
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, reply)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		})
		var srv *httptest.Server
		var opts client.Options
		if h2 {
			srv = httptest.NewUnstartedServer(handler)
			srv.EnableHTTP2 = true
			srv.StartTLS()
			opts = client.Options{InsecureSkipVerify: true, DisableQUIC: true}
		} else {
			srv = httptest.NewServer(handler)
		}
		defer srv.Close()

		tr := newTransport(t, opts)
		ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
		defer cancel()

		pr, pw := io.Pipe()
		unblock := make(chan struct{})
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			defer pw.Close()
			if _, err := pw.Write([]byte("0123456789abcdef")); err != nil {
				return
			}
			// Keep writing until the pipe is closed or test finishes.
			chunk := bytes.Repeat([]byte("A"), 16<<10)
			for {
				select {
				case <-unblock:
					return
				default:
					if _, err := pw.Write(chunk); err != nil {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
		}()
		defer func() {
			close(unblock)
			_ = pw.Close()
			<-writerDone
		}()

		start := time.Now()
		resp, err := tr.RoundTrip(newRequest(t, ctx, http.MethodPost, srv.URL, pr))
		if err != nil {
			t.Fatalf("RoundTrip: %v", err)
		}
		if resp.StatusCode != status {
			resp.Body.Close()
			t.Fatalf("status = %d; want %d", resp.StatusCode, status)
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			resp.Body.Close()
			t.Fatalf("ReadAll: %v", err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if string(body) != reply {
			t.Errorf("body = %q; want %q", body, reply)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("early %d response took %v; want < 5s", status, d)
		}
	}

	t.Run("HTTP/1.1 413", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			// On Windows loopback TCP, closing a socket while the client is still writing unread
			// bytes sends a TCP RST that discards the buffered 413 response before HttpStreamParser
			// can read it.
			t.Skip("Windows Winsock RST discards unread HTTP/1.1 response on server close during active upload")
		}
		run(t, false, http.StatusRequestEntityTooLarge, "too large")
	})
	t.Run("HTTP/2 413", func(t *testing.T) { run(t, true, http.StatusRequestEntityTooLarge, "too large") })
	t.Run("HTTP/2 401", func(t *testing.T) { run(t, true, http.StatusUnauthorized, "unauthorized") })
}

func TestTransport_HTTP2StreamingUpload(t *testing.T) {
	payload := pseudoRandomBytes(2<<20+11, 21)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprintf(w, "%d %s", len(b), sha256Hex(b))
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	pr, pw := io.Pipe()
	go func() {
		for rest := payload; len(rest) > 0; {
			n := min(64<<10, len(rest))
			if _, err := pw.Write(rest[:n]); err != nil {
				return
			}
			rest = rest[n:]
		}
		_ = pw.Close()
	}()

	resp, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodPost, srv.URL, pr))
	if resp.ProtoMajor != 2 || resp.StatusCode != http.StatusOK {
		t.Fatalf("got HTTP/%d status %d; want HTTP/2 200", resp.ProtoMajor, resp.StatusCode)
	}
	if want := fmt.Sprintf("%d %s", len(payload), sha256Hex(payload)); string(body) != want {
		t.Errorf("server received %q; want %q", body, want)
	}
}

type h2CapturedRequest struct {
	Fields     []hpack.HeaderField
	RemoteAddr string
}

func (c h2CapturedRequest) names() []string {
	out := make([]string, len(c.Fields))
	for i, f := range c.Fields {
		out[i] = f.Name
	}
	return out
}

func (c h2CapturedRequest) get(name string) (string, bool) {
	for _, f := range c.Fields {
		if f.Name == name {
			return f.Value, true
		}
	}
	return "", false
}

// startRawH2Server starts a TLS HTTP/2 server that captures exact wire header order (including
// CONTINUATION reassembly via MetaHeadersFrame) for every request.
func startRawH2Server(t *testing.T) (string, func() []h2CapturedRequest) {
	t.Helper()
	cert := selfSignedCert(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"h2"},
	})
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}

	var (
		mu       sync.Mutex
		captured []h2CapturedRequest
		conns    []net.Conn
		closed   bool
	)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if closed {
				mu.Unlock()
				_ = c.Close()
				return
			}
			conns = append(conns, c)
			mu.Unlock()
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				preface := make([]byte, len(http2.ClientPreface))
				if _, err := io.ReadFull(conn, preface); err != nil {
					return
				}
				if string(preface) != http2.ClientPreface {
					return
				}
				fr := http2.NewFramer(conn, conn)
				fr.ReadMetaHeaders = hpack.NewDecoder(4096, nil)
				fr.SetMaxReadFrameSize(1 << 20)
				if err := fr.WriteSettings(
					http2.Setting{ID: http2.SettingMaxConcurrentStreams, Val: 128},
					http2.Setting{ID: http2.SettingMaxHeaderListSize, Val: 1 << 20},
				); err != nil {
					return
				}
				var hbuf bytes.Buffer
				henc := hpack.NewEncoder(&hbuf)
				sendOK := func(streamID uint32) error {
					hbuf.Reset()
					_ = henc.WriteField(hpack.HeaderField{Name: ":status", Value: "200"})
					_ = henc.WriteField(hpack.HeaderField{Name: "content-type", Value: "text/plain"})
					if err := fr.WriteHeaders(http2.HeadersFrameParam{
						StreamID:      streamID,
						BlockFragment: hbuf.Bytes(),
						EndHeaders:    true,
					}); err != nil {
						return err
					}
					return fr.WriteData(streamID, true, []byte("ok"))
				}
				pending := make(map[uint32]h2CapturedRequest)
				for {
					f, err := fr.ReadFrame()
					if err != nil {
						return
					}
					switch f := f.(type) {
					case *http2.SettingsFrame:
						if !f.IsAck() {
							if err := fr.WriteSettingsAck(); err != nil {
								return
							}
						}
					case *http2.PingFrame:
						if !f.IsAck() {
							if err := fr.WritePing(true, f.Data); err != nil {
								return
							}
						}
					case *http2.MetaHeadersFrame:
						fields := make([]hpack.HeaderField, len(f.Fields))
						copy(fields, f.Fields)
						rec := h2CapturedRequest{Fields: fields, RemoteAddr: conn.RemoteAddr().String()}
						if f.StreamEnded() {
							mu.Lock()
							captured = append(captured, rec)
							mu.Unlock()
							if err := sendOK(f.StreamID); err != nil {
								return
							}
						} else {
							pending[f.StreamID] = rec
						}
					case *http2.DataFrame:
						if n := uint32(len(f.Data())); n > 0 {
							_ = fr.WriteWindowUpdate(0, n)
							_ = fr.WriteWindowUpdate(f.StreamID, n)
						}
						if f.StreamEnded() {
							if rec, ok := pending[f.StreamID]; ok {
								delete(pending, f.StreamID)
								mu.Lock()
								captured = append(captured, rec)
								mu.Unlock()
							}
							if err := sendOK(f.StreamID); err != nil {
								return
							}
						}
					}
				}
			}(c)
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		closed = true
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})

	getCaptured := func() []h2CapturedRequest {
		mu.Lock()
		defer mu.Unlock()
		out := make([]h2CapturedRequest, len(captured))
		copy(out, captured)
		return out
	}
	return "https://" + ln.Addr().String(), getCaptured
}

func TestTransport_Referer(t *testing.T) {
	baseURL, getH2 := startRawH2Server(t)

	// Plain HTTP/1.1 server for HTTPS -> HTTP downgrade test.
	var (
		http1Mu  sync.Mutex
		http1Ref string
	)
	plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http1Mu.Lock()
		http1Ref = r.Header.Get("Referer")
		http1Mu.Unlock()
		_, _ = io.WriteString(w, "ok")
	}))
	defer plainSrv.Close()

	tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	// 1. Same-origin, cross-origin, sanitization (credentials/fragment/bare origin/>4096B/invalid), multi-value.
	cases := []struct {
		name      string
		rawValues []string
		want      string
		wantFound bool
	}{
		{"same-origin", []string{baseURL + "/from?x=1"}, baseURL + "/from?x=1", true},
		{"cross-origin", []string{"https://origin.example/page?q=1"}, "https://origin.example/page?q=1", true},
		{"strip-user-and-fragment", []string{"https://user:secret@example.com/path?a=1#frag"}, "https://example.com/path?a=1", true},
		{"bare-origin-trailing-slash", []string{"https://bare.example"}, "https://bare.example/", true},
		{"over-4096-truncates-to-origin", []string{"https://long.example/" + strings.Repeat("a", 4200)}, "https://long.example/", true},
		{"non-http-omitted", []string{"javascript:alert(1)"}, "", false},
		{"invalid-url-omitted", []string{"not a valid url"}, "", false},
		{"multi-value-first-only", []string{"https://first.example/a", "https://second.example/b"}, "https://first.example/a", true},
	}
	for i, tc := range cases {
		req := newRequest(t, ctx, http.MethodGet, baseURL+"/"+tc.name, nil)
		req.Header["Referer"] = tc.rawValues
		resp, _ := roundTrip(t, tr, req)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status = %d; want 200", tc.name, resp.StatusCode)
		}
		caps := getH2()
		if len(caps) != i+1 {
			t.Fatalf("%s: captured %d requests; want %d", tc.name, len(caps), i+1)
		}
		got, found := caps[i].get("referer")
		if found != tc.wantFound || got != tc.want {
			t.Errorf("%s: referer = (%q, %v); want (%q, %v)", tc.name, got, found, tc.want, tc.wantFound)
		}
	}

	// 2. HTTPS -> HTTP downgrade preserves Referer under NEVER_CLEAR.
	downgradeReq := newRequest(t, ctx, http.MethodGet, plainSrv.URL+"/downgrade", nil)
	downgradeReq.Header.Set("Referer", "https://secure.example/checkout")
	resp, _ := roundTrip(t, tr, downgradeReq)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("downgrade status = %d; want 200", resp.StatusCode)
	}
	http1Mu.Lock()
	gotDowngrade := http1Ref
	http1Mu.Unlock()
	if gotDowngrade != "https://secure.example/checkout" {
		t.Errorf("HTTPS->HTTP downgrade Referer = %q; want %q", gotDowngrade, "https://secure.example/checkout")
	}
}

func TestTransport_HTTP2ChromeHeaderOrder(t *testing.T) {
	baseURL, getH2 := startRawH2Server(t)
	tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	wantOrder := []string{
		":method",
		":authority",
		":scheme",
		":path",
		"content-length",
		"sec-ch-ua",
		"sec-ch-ua-mobile",
		"sec-ch-ua-platform",
		"user-agent",
		"content-type",
		"accept",
		"origin",
		"sec-fetch-site",
		"sec-fetch-mode",
		"sec-fetch-dest",
		"referer",
		"accept-encoding",
		"accept-language",
		"cookie",
		"priority",
	}

	for i := 0; i < 10; i++ {
		req := newRequest(t, ctx, http.MethodPost, baseURL+"/repro", strings.NewReader("hello=world"))
		req.Header.Set("Referer", "https://origin.example/form")
		req.Header.Set("Sec-Ch-Ua", client.ChromeSecChUa())
		req.Header.Set("Sec-Ch-Ua-Mobile", "?0")
		req.Header.Set("Sec-Ch-Ua-Platform", client.DefaultSecChUaPlatform)
		req.Header.Set("Origin", "https://origin.example")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "*/*")
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Sec-Fetch-Mode", "cors")
		req.Header.Set("Sec-Fetch-Dest", "empty")
		req.Header.Set("Cookie", "sid=abc")
		req.Header.Set("Priority", "u=1, i")
		// Intentionally omit User-Agent, Accept-Encoding, Accept-Language so Chromium injects them.
		resp, _ := roundTrip(t, tr, req)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("iter %d: status = %d", i, resp.StatusCode)
		}
	}

	caps := getH2()
	if len(caps) != 10 {
		t.Fatalf("captured %d requests; want 10", len(caps))
	}
	for i, cap := range caps {
		got := cap.names()
		if !slices.Equal(got, wantOrder) {
			t.Fatalf("iter %d header order mismatch:\ngot:  %v\nwant: %v", i, got, wantOrder)
		}
	}
}

func TestTransport_WithHeaderOrder(t *testing.T) {
	baseURL, getH2 := startRawH2Server(t)
	tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	// 1. Custom order moving engine-injected headers (accept-encoding, referer, user-agent, accept-language) first.
	customCtx := client.WithHeaderOrder(ctx, "accept-encoding", "referer", "x-beta", "user-agent", "accept-language")
	req1 := newRequest(t, customCtx, http.MethodGet, baseURL+"/custom", nil)
	req1.Header.Set("Referer", "https://ref.example/page")
	req1.Header.Set("X-Beta", "b")
	req1.Header.Set("X-Alpha", "a")
	req1.Header.Set("Cookie", "k=v")
	roundTrip(t, tr, req1)

	// 2. Child context WithHeaderOrder(customCtx) (0 args) resets back to Chrome default order.
	resetCtx := client.WithHeaderOrder(customCtx)
	req2 := newRequest(t, resetCtx, http.MethodGet, baseURL+"/reset", nil)
	req2.Header.Set("Referer", "https://ref.example/page")
	req2.Header.Set("X-Beta", "b")
	req2.Header.Set("X-Alpha", "a")
	req2.Header.Set("Cookie", "k=v")
	roundTrip(t, tr, req2)

	// 3. Large header set (>300 custom headers + extra sec-ch-* headers) exercises CONTINUATION
	// frames and proves default Chrome mode has no 256-header cap.
	req3 := newRequest(t, ctx, http.MethodGet, baseURL+"/large", nil)
	for i := 0; i < 310; i++ {
		req3.Header.Set(fmt.Sprintf("X-Custom-%03d", i), "value")
	}
	req3.Header.Set("Sec-Ch-Viewport-Width", "1920")
	req3.Header.Set("Sec-Ch-Dpr", "2")
	req3.Header.Set("Cookie", "big=1")
	roundTrip(t, tr, req3)

	caps := getH2()
	if len(caps) != 3 {
		t.Fatalf("captured %d requests; want 3", len(caps))
	}

	wantCustom := []string{
		":method", ":authority", ":scheme", ":path",
		"accept-encoding", "referer", "x-beta", "user-agent", "accept-language",
		"x-alpha", "cookie", "priority",
	}
	if got := caps[0].names(); !slices.Equal(got, wantCustom) {
		t.Errorf("custom order mismatch:\ngot:  %v\nwant: %v", got, wantCustom)
	}

	wantReset := []string{
		":method", ":authority", ":scheme", ":path",
		"user-agent", "x-alpha", "x-beta", "referer", "accept-encoding", "accept-language", "cookie", "priority",
	}
	if got := caps[1].names(); !slices.Equal(got, wantReset) {
		t.Errorf("reset order mismatch:\ngot:  %v\nwant: %v", got, wantReset)
	}

	largeNames := caps[2].names()
	// Verify sec-ch-* precede user-agent, user-agent precedes x-custom-000..309 in sorted order, and cookie follows accept-language.
	idxDpr := slices.Index(largeNames, "sec-ch-dpr")
	idxVp := slices.Index(largeNames, "sec-ch-viewport-width")
	idxUA := slices.Index(largeNames, "user-agent")
	idxFirst := slices.Index(largeNames, "x-custom-000")
	idxLast := slices.Index(largeNames, "x-custom-309")
	idxCookie := slices.Index(largeNames, "cookie")
	if !(idxDpr >= 0 && idxDpr < idxVp && idxVp < idxUA && idxUA < idxFirst && idxFirst+309 == idxLast && idxLast < idxCookie) {
		t.Errorf("large header ordering invariant violated: dpr=%d vp=%d ua=%d first=%d last=%d cookie=%d total=%d",
			idxDpr, idxVp, idxUA, idxFirst, idxLast, idxCookie, len(largeNames))
	}
}

func TestTransport_HTTP1RawHeaderOrder(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	var (
		mu      sync.Mutex
		headers [][]string
		aeVals  []string
		conns   []net.Conn
		closed  bool
	)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			if closed {
				mu.Unlock()
				_ = c.Close()
				return
			}
			conns = append(conns, c)
			mu.Unlock()
			wg.Add(1)
			go func(conn net.Conn) {
				defer wg.Done()
				defer conn.Close()
				r := bufio.NewReader(conn)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if !strings.HasPrefix(line, "GET ") {
						return
					}
					var names []string
					var ae string
					for {
						hl, err := r.ReadString('\n')
						if err != nil {
							return
						}
						hl = strings.TrimRight(hl, "\r\n")
						if hl == "" {
							break
						}
						k, v, ok := strings.Cut(hl, ":")
						if ok {
							lk := strings.ToLower(strings.TrimSpace(k))
							names = append(names, lk)
							if lk == "accept-encoding" {
								ae = strings.TrimSpace(v)
							}
						}
					}
					mu.Lock()
					headers = append(headers, names)
					aeVals = append(aeVals, ae)
					mu.Unlock()
					if _, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok"); err != nil {
						return
					}
				}
			}(c)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		closed = true
		for _, c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})

	tr := newTransport(t, client.Options{DisableHTTP2: true, DisableQUIC: true})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	for i := 0; i < 5; i++ {
		req := newRequest(t, ctx, http.MethodGet, "http://"+ln.Addr().String()+"/h1", nil)
		req.Header.Set("Referer", "https://ref.example/h1")
		req.Header.Set("Accept", "text/html")
		req.Header.Set("Cookie", "c=1")
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		req.Header.Set("Sec-Fetch-Site", "none")
		resp, _ := roundTrip(t, tr, req)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("iter %d: status = %d", i, resp.StatusCode)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(headers) != 5 {
		t.Fatalf("captured %d HTTP/1.1 requests; want 5", len(headers))
	}
	for i := 1; i < len(headers); i++ {
		if !slices.Equal(headers[i], headers[0]) {
			t.Fatalf("HTTP/1.1 header order varied on iter %d:\ngot:  %v\nwant: %v", i, headers[i], headers[0])
		}
	}
	wantSubseq := []string{"host", "connection", "user-agent", "accept", "sec-fetch-site", "sec-fetch-mode", "referer", "accept-encoding", "accept-language", "cookie"}
	if !slices.Equal(headers[0], wantSubseq) {
		t.Errorf("HTTP/1.1 raw header order mismatch:\ngot:  %v\nwant: %v", headers[0], wantSubseq)
	}
	// Chromium treats 127.0.0.1 as a secure context (IsLocalhost), so brotli and zstd are advertised.
	if aeVals[0] != "gzip, deflate, br, zstd" {
		t.Errorf("HTTP/1.1 Accept-Encoding = %q; want %q", aeVals[0], "gzip, deflate, br, zstd")
	}
}

func TestTransport_OptionsPlatformAndContextSharing(t *testing.T) {
	baseURL, getH2 := startRawH2Server(t)
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	verRe := regexp.MustCompile(`Chrome/(\d+)\.0\.0\.0 Safari/537\.36$`)
	cases := []struct {
		platform  string
		wantToken string
	}{
		{client.PlatformWindows, "Windows NT 10.0; Win64; x64"},
		{client.PlatformMacOS, "Macintosh; Intel Mac OS X 10_15_7"},
		{client.PlatformLinux, "X11; Linux x86_64"},
	}
	for i, tc := range cases {
		tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true, Platform: tc.platform})
		roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, baseURL+"/plat/"+tc.platform, nil))
		caps := getH2()
		ua, ok := caps[i].get("user-agent")
		if !ok {
			t.Fatalf("%s: missing user-agent", tc.platform)
		}
		if !strings.Contains(ua, "("+tc.wantToken+")") {
			t.Errorf("%s: User-Agent = %q; want OS token %q", tc.platform, ua, tc.wantToken)
		}
		m := verRe.FindStringSubmatch(ua)
		if len(m) != 2 {
			t.Fatalf("%s: User-Agent %q did not match Chrome/<major>.0.0.0", tc.platform, ua)
		}
		if os.Getenv("HQQ_CHROME_NET_SERVER") == "" {
			if wantMajor := strconv.Itoa(client.ChromeMajor()); m[1] != wantMajor {
				t.Errorf("%s: UA major = %q; want embedded %q", tc.platform, m[1], wantMajor)
			}
		}
	}

	// Explicit Options.UserAgent takes precedence over Options.Platform.
	customTr := newTransport(t, client.Options{
		InsecureSkipVerify: true,
		DisableQUIC:        true,
		UserAgent:          "CustomUA/1.0",
		Platform:           client.PlatformWindows,
	})
	roundTrip(t, customTr, newRequest(t, ctx, http.MethodGet, baseURL+"/override", nil))
	if ua, _ := getH2()[3].get("user-agent"); ua != "CustomUA/1.0" {
		t.Errorf("UserAgent override got %q; want CustomUA/1.0", ua)
	}

	// Options{} and Options{Platform: hostPlatform} normalize to the same EngineConfig key and
	// share the same URLRequestContext (same TCP/H2 RemoteAddr).
	hostPlatform := client.PlatformLinux
	switch runtime.GOOS {
	case "windows":
		hostPlatform = client.PlatformWindows
	case "darwin":
		hostPlatform = client.PlatformMacOS
	}
	trDefault := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})
	trHost := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true, Platform: hostPlatform})
	roundTrip(t, trDefault, newRequest(t, ctx, http.MethodGet, baseURL+"/share1", nil))
	roundTrip(t, trHost, newRequest(t, ctx, http.MethodGet, baseURL+"/share2", nil))
	caps := getH2()
	if caps[4].RemoteAddr != caps[5].RemoteAddr {
		t.Errorf("default and explicit host platform did not share H2 connection: %q vs %q",
			caps[4].RemoteAddr, caps[5].RemoteAddr)
	}
}

func TestTransport_RequestPriority(t *testing.T) {
	baseURL, getH2 := startRawH2Server(t)
	tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	cases := []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"highest", client.WithRequestPriority(ctx, client.PriorityHighest), "u=0, i"},
		{"medium", client.WithRequestPriority(ctx, client.PriorityMedium), "u=1, i"},
		{"low", client.WithRequestPriority(ctx, client.PriorityLow), "u=2, i"},
		{"lowest", client.WithRequestPriority(ctx, client.PriorityLowest), "i"},
		{"default", client.WithRequestPriority(ctx, client.PriorityDefault), "i"},
		{"idle", client.WithRequestPriority(ctx, client.PriorityIdle), "u=4, i"},
		{"throttled", client.WithRequestPriority(ctx, client.PriorityThrottled), "u=5, i"},
		{"reset-child", client.WithRequestPriority(client.WithRequestPriority(ctx, client.PriorityHighest), client.PriorityDefault), "i"},
	}
	for i, tc := range cases {
		roundTrip(t, tr, newRequest(t, tc.ctx, http.MethodGet, baseURL+"/prio/"+tc.name, nil))
		got, ok := getH2()[i].get("priority")
		if !ok || got != tc.want {
			t.Errorf("%s: priority header = (%q, %v); want (%q, true)", tc.name, got, ok, tc.want)
		}
	}

	// Explicit caller Priority header is preserved.
	req := newRequest(t, client.WithRequestPriority(ctx, client.PriorityMedium), http.MethodGet, baseURL+"/prio/explicit", nil)
	req.Header.Set("Priority", "u=0")
	roundTrip(t, tr, req)
	if got, ok := getH2()[len(cases)].get("priority"); !ok || got != "u=0" {
		t.Errorf("explicit Priority = (%q, %v); want (\"u=0\", true)", got, ok)
	}
}

func TestTransport_HTTP3RefererPlatformPriority(t *testing.T) {
	type seenReq struct {
		referer  string
		ua       string
		priority string
	}
	var (
		mu   sync.Mutex
		seen []seenReq
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/h3", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, seenReq{
			referer:  r.Header.Get("Referer"),
			ua:       r.Header.Get("User-Agent"),
			priority: r.Header.Get("Priority"),
		})
		mu.Unlock()
		_, _ = io.WriteString(w, "h3-ok")
	})
	h3srv := &http3.Server{
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{selfSignedCert(t)},
			NextProtos:   []string{http3.NextProtoH3},
		},
		Handler: mux,
	}
	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("ListenUDP: %v", err)
	}
	go func() { _ = h3srv.Serve(udp) }()
	t.Cleanup(func() {
		_ = h3srv.Close()
		_ = udp.Close()
	})
	target := "https://127.0.0.1:" + strconv.Itoa(udp.LocalAddr().(*net.UDPAddr).Port) + "/h3"

	tr := newTransport(t, client.Options{
		InsecureSkipVerify: true,
		ForceHTTP3:         true,
		Platform:           client.PlatformWindows,
	})
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()

	for _, prio := range []client.RequestPriority{client.PriorityHighest, client.PriorityMedium} {
		req := newRequest(t, client.WithRequestPriority(ctx, prio), http.MethodGet, target, nil)
		req.Header.Set("Referer", "https://ref.example/h3")
		resp, body := roundTrip(t, tr, req)
		if resp.ProtoMajor != 3 || string(body) != "h3-ok" {
			t.Fatalf("HTTP/3 got proto=%d body=%q", resp.ProtoMajor, body)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("HTTP/3 server saw %d requests; want 2", len(seen))
	}
	wantPrios := []string{"u=0, i", "u=1, i"}
	for i, s := range seen {
		if s.referer != "https://ref.example/h3" {
			t.Errorf("H3[%d] Referer = %q; want https://ref.example/h3", i, s.referer)
		}
		if !strings.Contains(s.ua, "(Windows NT 10.0; Win64; x64)") {
			t.Errorf("H3[%d] User-Agent = %q; want Windows token", i, s.ua)
		}
		if s.priority != wantPrios[i] {
			t.Errorf("H3[%d] Priority = %q; want %q", i, s.priority, wantPrios[i])
		}
	}
}

func TestTransport_TLSClientHelloInvariants(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer ln.Close()

	helloCh := make(chan []byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		hdr := make([]byte, 5)
		if _, err := io.ReadFull(c, hdr); err != nil {
			return
		}
		recLen := int(binary.BigEndian.Uint16(hdr[3:5]))
		payload := make([]byte, recLen)
		if _, err := io.ReadFull(c, payload); err != nil {
			return
		}
		helloCh <- payload
		_ = ln.Close()
	}()

	tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = tr.RoundTrip(newRequest(t, ctx, http.MethodGet, "https://"+ln.Addr().String()+"/", nil))

	var payload []byte
	select {
	case payload = <-helloCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for TLS ClientHello")
	}

	// Parse TLS Handshake ClientHello (type 0x01).
	if len(payload) < 42 || payload[0] != 0x01 {
		t.Fatalf("not a ClientHello handshake message (len=%d type=0x%02x)", len(payload), payload[0])
	}
	off := 4 + 2 + 32 // handshake header (4) + legacy_version (2) + random (32)
	if off >= len(payload) {
		t.Fatal("truncated ClientHello before session_id")
	}
	sessLen := int(payload[off])
	off += 1 + sessLen
	if off+2 > len(payload) {
		t.Fatal("truncated ClientHello before cipher_suites")
	}
	csLen := int(binary.BigEndian.Uint16(payload[off : off+2]))
	off += 2 + csLen
	if off+1 > len(payload) {
		t.Fatal("truncated ClientHello before compression_methods")
	}
	compLen := int(payload[off])
	off += 1 + compLen
	if off+2 > len(payload) {
		t.Fatal("truncated ClientHello before extensions")
	}
	extTotal := int(binary.BigEndian.Uint16(payload[off : off+2]))
	off += 2
	end := off + extTotal
	if end > len(payload) {
		t.Fatalf("extensions exceed ClientHello (%d > %d)", end, len(payload))
	}

	var (
		extIDs []uint16
		groups []uint16
		hasALPS bool
		hasMLKEM bool
	)
	for off+4 <= end {
		extType := binary.BigEndian.Uint16(payload[off : off+2])
		extLen := int(binary.BigEndian.Uint16(payload[off+2 : off+4]))
		off += 4
		if off+extLen > end {
			t.Fatalf("extension 0x%04x truncated", extType)
		}
		extData := payload[off : off+extLen]
		off += extLen
		if !client.IsGREASE(extType) {
			extIDs = append(extIDs, extType)
		}
		if extType == 17613 {
			hasALPS = true
		}
		if extType == 0x000a && len(extData) >= 2 {
			listLen := int(binary.BigEndian.Uint16(extData[0:2]))
			for i := 2; i+2 <= len(extData) && i < 2+listLen; i += 2 {
				g := binary.BigEndian.Uint16(extData[i : i+2])
				if !client.IsGREASE(g) {
					groups = append(groups, g)
				}
				if g == client.GroupX25519MLKEM768 {
					hasMLKEM = true
				}
			}
		}
	}
	t.Logf("ClientHello non-GREASE extensions=%v supported_groups=%#x", extIDs, groups)
	if !hasMLKEM {
		t.Errorf("ClientHello supported_groups missing GroupX25519MLKEM768 (0x%04x): got %#x",
			client.GroupX25519MLKEM768, groups)
	}
	if !hasALPS {
		t.Errorf("ClientHello extensions missing ALPS 17613: got %v", extIDs)
	}
}

func TestClient_ChromeNetVersion(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	cl, err := client.OpenWith(ctx, client.DefaultOptions())
	if err != nil {
		t.Fatalf("OpenWith: %v", err)
	}
	defer cl.Close()
	ver, err := cl.ChromeNetVersion()
	if err != nil {
		t.Fatalf("ChromeNetVersion: %v", err)
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+\.\d+$`).MatchString(ver) {
		t.Fatalf("ChromeNetVersion() = %q; want N.N.N.N", ver)
	}
	if os.Getenv("HQQ_CHROME_NET_SERVER") == "" && ver != client.ChromeVersion() {
		t.Errorf("ChromeNetVersion() = %q; want embedded %q", ver, client.ChromeVersion())
	}
}

func TestTransport_HeaderOrderCancelRace(t *testing.T) {
	baseURL, _ := startRawH2Server(t)
	tr := newTransport(t, client.Options{InsecureSkipVerify: true, DisableQUIC: true})

	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			ctx, cancel := context.WithCancel(context.Background())
			ctx = client.WithHeaderOrder(ctx, "accept-encoding", "referer", "user-agent", "cookie")
			req := newRequest(t, ctx, http.MethodGet, fmt.Sprintf("%s/cancel/%d", baseURL, n), nil)
			req.Header.Set("Referer", "https://ref.example/cancel")
			req.Header.Set("Cookie", "k=v")
			go func() {
				time.Sleep(time.Duration(n%5) * time.Millisecond)
				cancel()
			}()
			resp, err := tr.RoundTrip(req)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
			}
		}(i)
	}
	wg.Wait()

	// Verify the worker stays completely healthy after cancellation bursts.
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	resp, body := roundTrip(t, tr, newRequest(t, ctx, http.MethodGet, baseURL+"/after-cancel", nil))
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Fatalf("post-cancel request got %d %q; want 200 ok", resp.StatusCode, body)
	}
}
