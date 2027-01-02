package client

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"gosuda.org/chromenet/internal/embedded"
)

// Compile-time assertion that DefaultUserAgent, DefaultSecChUa, and DefaultSecChUaPlatform remain
// true Go constants.
const _ = DefaultUserAgent + DefaultSecChUa + DefaultSecChUaPlatform

func TestChromeVersionMetadata(t *testing.T) {
	if got := ChromeVersion(); got != embedded.ChromiumVersion {
		t.Fatalf("ChromeVersion() = %q; want %q", got, embedded.ChromiumVersion)
	}
	if ChromeMajor() <= 0 {
		t.Fatalf("ChromeMajor() = %d; want > 0", ChromeMajor())
	}
	if got := strconv.Itoa(ChromeMajor()); got != embedded.ChromiumMajor {
		t.Fatalf("ChromeMajor() = %q; embedded.ChromiumMajor = %q", got, embedded.ChromiumMajor)
	}
	if got, want := ChromeSecChUa(), chromeSecChUaForMajor(ChromeMajor()); got != want {
		t.Fatalf("ChromeSecChUa() = %q; want %q", got, want)
	}
	if got := ChromeSecChUa(); got != embedded.ChromiumSecChUa {
		t.Fatalf("ChromeSecChUa() = %q; embedded.ChromiumSecChUa = %q", got, embedded.ChromiumSecChUa)
	}

	// Golden GREASE vectors verified against Chromium components/embedder_support/user_agent_utils.cc.
	golden := []struct {
		major int
		want  string
	}{
		{131, `"Google Chrome";v="131", "Chromium";v="131", "Not_A Brand";v="24"`},
		{132, `"Not A(Brand";v="8", "Chromium";v="132", "Google Chrome";v="132"`},
		{146, `"Chromium";v="146", "Not-A.Brand";v="24", "Google Chrome";v="146"`},
		{157, `"Not-A.Brand";v="99", "Google Chrome";v="157", "Chromium";v="157"`},
		{-1, `"Not A(Brand";v="8", "Chromium";v="0", "Google Chrome";v="0"`},
	}
	for _, tc := range golden {
		if got := chromeSecChUaForMajor(tc.major); got != tc.want {
			t.Errorf("chromeSecChUaForMajor(%d) = %q; want %q", tc.major, got, tc.want)
		}
	}

	for _, bad := range []string{"", "0.0.0.0", "-5.0.0.0", "abc", ".1.2.3"} {
		if _, err := parseChromeMajor(bad); err == nil {
			t.Errorf("parseChromeMajor(%q) succeeded; want error", bad)
		}
	}
}

func TestDefaultConstantsAndApplyChromeHeaders(t *testing.T) {
	wantOS := "X11; Linux x86_64"
	wantPlatform := `"Linux"`
	switch runtime.GOOS {
	case "windows":
		wantOS = "Windows NT 10.0; Win64; x64"
		wantPlatform = `"Windows"`
	case "darwin":
		wantOS = "Macintosh; Intel Mac OS X 10_15_7"
		wantPlatform = `"macOS"`
	}
	wantUA := fmt.Sprintf("Mozilla/5.0 (%s) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%d.0.0.0 Safari/537.36", wantOS, ChromeMajor())
	if DefaultUserAgent != wantUA {
		t.Errorf("DefaultUserAgent = %q; want %q", DefaultUserAgent, wantUA)
	}
	if DefaultSecChUa != ChromeSecChUa() {
		t.Errorf("DefaultSecChUa = %q; want %q", DefaultSecChUa, ChromeSecChUa())
	}
	if DefaultSecChUaPlatform != wantPlatform {
		t.Errorf("DefaultSecChUaPlatform = %q; want %q", DefaultSecChUaPlatform, wantPlatform)
	}

	h := make(http.Header)
	h.Set("Accept", "application/json")
	ApplyChromeHeaders(h, "")
	if got := h.Get("User-Agent"); got != DefaultUserAgent {
		t.Errorf("ApplyChromeHeaders User-Agent = %q; want %q", got, DefaultUserAgent)
	}
	if got := h.Get("Sec-Ch-Ua"); got != DefaultSecChUa {
		t.Errorf("ApplyChromeHeaders Sec-Ch-Ua = %q; want %q", got, DefaultSecChUa)
	}
	if got := h.Get("Sec-Ch-Ua-Platform"); got != DefaultSecChUaPlatform {
		t.Errorf("ApplyChromeHeaders Sec-Ch-Ua-Platform = %q; want %q", got, DefaultSecChUaPlatform)
	}
	if got := h.Get("Accept"); got != "application/json" {
		t.Errorf("ApplyChromeHeaders overwrote Accept: got %q", got)
	}
}

func TestSignatureConstants(t *testing.T) {
	if GroupX25519MLKEM768 != 0x11ec {
		t.Errorf("GroupX25519MLKEM768 = 0x%04x; want 0x11ec", GroupX25519MLKEM768)
	}
	if GroupX25519KyberDraft != 0x6399 {
		t.Errorf("GroupX25519KyberDraft = 0x%04x; want 0x6399", GroupX25519KyberDraft)
	}
	if len(GoldenSupportedGroups) == 0 || GoldenSupportedGroups[0] != 0x11ec {
		t.Errorf("GoldenSupportedGroups = %v; want first element 0x11ec", GoldenSupportedGroups)
	}
	if !strings.Contains(GoldenChromeJA3String, "17613") ||
		!strings.Contains(GoldenChromeJA3String, "65037") ||
		!strings.Contains(GoldenChromeJA3String, ",4588-") {
		t.Errorf("GoldenChromeJA3String missing expected ALPS 17613 / ECH 65037 / MLKEM768 4588: %q", GoldenChromeJA3String)
	}
	if strings.Contains(GoldenChromeJA3String, "17513") || strings.Contains(GoldenChromeJA3String, "25497") {
		t.Errorf("GoldenChromeJA3String still contains stale 17513 or 25497: %q", GoldenChromeJA3String)
	}
	wantH3 := []string{":method", ":authority", ":scheme", ":path"}
	if len(GoldenH3PseudoHeaderOrder) != len(wantH3) {
		t.Fatalf("GoldenH3PseudoHeaderOrder = %v; want %v", GoldenH3PseudoHeaderOrder, wantH3)
	}
	for i := range wantH3 {
		if GoldenH3PseudoHeaderOrder[i] != wantH3[i] {
			t.Errorf("GoldenH3PseudoHeaderOrder[%d] = %q; want %q", i, GoldenH3PseudoHeaderOrder[i], wantH3[i])
		}
	}
}

func TestPinEmbeddedScriptParity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX sh script test")
	}
	shBin, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not found in PATH")
	}
	scriptBytes, err := os.ReadFile(filepath.Join("..", "scripts", "engine", "pin-embedded.sh"))
	if err != nil {
		t.Fatalf("read pin-embedded.sh: %v", err)
	}

	tmp := t.TempDir()
	scriptPath := filepath.Join(tmp, "scripts", "engine", "pin-embedded.sh")
	distDir := filepath.Join(tmp, "dist")
	for _, dir := range []string{
		filepath.Dir(scriptPath),
		filepath.Join(tmp, "internal", "embedded", "bin"),
		filepath.Join(tmp, "third_party", "chromium", "notices"),
		distDir,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(scriptPath, scriptBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, plat := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64", "windows_amd64", "windows_arm64"} {
		ext := ""
		if strings.HasPrefix(plat, "windows_") {
			ext = ".exe"
		}
		if err := os.WriteFile(filepath.Join(distDir, "chrome_net_server_"+plat+ext), []byte(plat), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(distDir, "NOTICE_"+plat+".txt"), []byte("notice"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Cover all 6 mod-6 permutations, all 3 mod-3 GREASE versions, and space/punctuation GREASE chars.
	versions := []string{"131.0.6778.85", "132.0.6834.83", "146.0.7680.10", "157.0.8103.78", "158.0.8120.1", "160.0.8200.0"}
	for _, ver := range versions {
		cmd := exec.Command(shBin, scriptPath, distDir, "v0.2.0", ver)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("pin-embedded.sh %s failed: %v\n%s", ver, err, out)
		}
		hashesPath := filepath.Join(tmp, "internal", "embedded", "hashes.go")
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, hashesPath, nil, 0)
		if err != nil {
			t.Fatalf("parse generated hashes.go for %s: %v", ver, err)
		}
		consts := make(map[string]string)
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					lit, ok := vs.Values[i].(*ast.BasicLit)
					if !ok {
						continue
					}
					unq, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("unquote %s: %v", name.Name, err)
					}
					consts[name.Name] = unq
				}
			}
		}
		wantMajor, err := parseChromeMajor(ver)
		if err != nil {
			t.Fatal(err)
		}
		if got := consts["ChromiumMajor"]; got != strconv.Itoa(wantMajor) {
			t.Errorf("%s: ChromiumMajor = %q; want %d", ver, got, wantMajor)
		}
		if got, want := consts["ChromiumSecChUa"], chromeSecChUaForMajor(wantMajor); got != want {
			t.Errorf("%s: ChromiumSecChUa = %q; want %q", ver, got, want)
		}
	}
}

func TestRequestHeadNormalization(t *testing.T) {
	u, _ := url.Parse("https://example.com/api")
	baseHeaders := http.Header{
		"Sec-Ch-Ua":          {`"Not-A.Brand";v="99", "Google Chrome";v="157", "Chromium";v="157"`},
		"Sec-Ch-Ua-Mobile":   {"?0"},
		"Sec-Ch-Ua-Platform": {`"Linux"`},
		"Origin":             {"https://example.com"},
		"Content-Type":       {"application/json"},
		"Accept":             {"*/*"},
		"Sec-Fetch-Site":     {"same-origin"},
		"Sec-Fetch-Mode":     {"cors"},
		"Sec-Fetch-Dest":     {"empty"},
		"Referer":            {"https://example.com/page"},
		"Cookie":             {"a=1", "b=2"},
		"Priority":           {"u=1, i"},
		"X-Zebra":            {"z"},
		"X-Alpha":            {"a"},
		"Connection":         {"keep-alive"},
		"Content-Length":     {"123"},
		"X-Empty-Slice":      {},
	}
	snapshot := baseHeaders.Clone()

	req := &http.Request{Method: http.MethodPost, URL: u, Header: baseHeaders}
	first, flag, err := requestHead(req, nil)
	if err != nil {
		t.Fatalf("requestHead: %v", err)
	}
	if flag != 0 {
		t.Fatalf("orderFlag = %d; want 0", flag)
	}
	for i := 0; i < 100; i++ {
		got, gotFlag, err := requestHead(req, nil)
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		if gotFlag != 0 || !bytes.Equal(got, first) {
			t.Fatalf("iteration %d differed:\ngot:\n%s\nwant:\n%s", i, got, first)
		}
	}
	// Verify caller header map was not mutated.
	if len(baseHeaders) != len(snapshot) {
		t.Fatalf("req.Header length mutated: %d vs %d", len(baseHeaders), len(snapshot))
	}
	if strings.Contains(string(first), "Connection:") || strings.Contains(string(first), "Content-Length:") || strings.Contains(string(first), "X-Empty-Slice:") {
		t.Errorf("hop-by-hop or empty-slice header leaked into head:\n%s", first)
	}

	// Case-insensitive duplicate key merging: canonical key first, then lex asc.
	dupReq := &http.Request{
		Method: http.MethodGet,
		URL:    u,
		Header: http.Header{
			"cookie":  {"c=3"},
			"Cookie":  {"a=1", "b=2"},
			"x-foo":   {"two"},
			"X-Foo":   {"one"},
			"Referer": {"", "https://first.example/a"},
			"referer": {"https://second.example/b"},
			"origin":  {"https://origin-lower.example"},
			"Origin":  {"https://origin-canon.example"},
		},
	}
	got, _, err := requestHead(dupReq, nil)
	if err != nil {
		t.Fatalf("dup requestHead: %v", err)
	}
	s := string(got)
	if !strings.Contains(s, "Cookie: a=1; b=2; c=3\n") {
		t.Errorf("Cookie merge mismatch:\n%s", s)
	}
	if !strings.Contains(s, "X-Foo: one, two\n") {
		t.Errorf("X-Foo merge mismatch:\n%s", s)
	}
	if !strings.Contains(s, "Referer: https://first.example/a\n") || strings.Contains(s, "second.example") {
		t.Errorf("Referer must pick first non-empty value without comma joining:\n%s", s)
	}
	if !strings.Contains(s, "Origin: https://origin-canon.example\n") || strings.Contains(s, "origin-lower") {
		t.Errorf("Origin must pick canonical first non-empty value without comma joining:\n%s", s)
	}

	// All-empty Referer and Origin must be omitted.
	emptySingleReq := &http.Request{
		Method: http.MethodGet,
		URL:    u,
		Header: http.Header{
			"Referer": {"", ""},
			"Origin":  {""},
		},
	}
	got, _, err = requestHead(emptySingleReq, nil)
	if err != nil {
		t.Fatalf("emptySingleReq: %v", err)
	}
	if strings.Contains(string(got), "Referer:") || strings.Contains(string(got), "Origin:") {
		t.Errorf("all-empty Referer/Origin should be omitted:\n%s", got)
	}

	// Fail-closed security checks: Unicode case-folding smuggling, unselected 2nd element CTLs, invalid names/values.
	badHeaders := []struct {
		name string
		hdr  http.Header
	}{
		{"unicode kelvin cookie", http.Header{"Cookie": {"a=1"}, "Coo\u212Aie": {"b=2"}}},
		{"unicode kelvin hop", http.Header{"Connec\u212Ation": {"close"}}},
		{"unselected referer crlf", http.Header{"Referer": {"https://ok.example/", "bad\r\nX-Injected: 1"}}},
		{"unselected origin nul", http.Header{"Origin": {"https://ok.example", "bad\x00"}}},
		{"value del", http.Header{"X-Test": {"abc\x7fdef"}}},
		{"value ctl", http.Header{"X-Test": {"abc\x01def"}}},
		{"name colon", http.Header{"X:Bad": {"v"}}},
		{"name space", http.Header{"X Bad": {"v"}}},
		{"empty name", http.Header{"": {"v"}}},
	}
	for _, tc := range badHeaders {
		r := &http.Request{Method: http.MethodGet, URL: u, Header: tc.hdr}
		if _, _, err := requestHead(r, nil); err == nil {
			t.Errorf("%s: requestHead succeeded; want error", tc.name)
		}
	}

	// HTAB in header value is allowed by RFC 9110.
	tabReq := &http.Request{Method: http.MethodGet, URL: u, Header: http.Header{"X-Tab": {"a\tb"}}}
	if _, _, err := requestHead(tabReq, nil); err != nil {
		t.Errorf("HTAB value rejected: %v", err)
	}

	// Pre-RPC CHROME_NET_MAX_HEAD cap.
	hugeReq := &http.Request{
		Method: http.MethodGet,
		URL:    u,
		Header: http.Header{"X-Huge": {strings.Repeat("a", int(CHROME_NET_MAX_HEAD))}},
	}
	if _, _, err := requestHead(hugeReq, nil); err == nil {
		t.Error("oversized requestHead succeeded; want error")
	}
}

func TestConnectHeadNormalization(t *testing.T) {
	hdr := http.Header{
		"Cookie":                 {"a=1", "b=2"},
		"cookie":                 {"c=3"},
		"Origin":                 {"https://allowed.example", "https://evil.example"},
		"origin":                 {"https://evil2.example"},
		"Referer":                {"https://ref1.example/a", "https://ref2.example/b"},
		"Sec-WebSocket-Protocol": {"chat", "superchat"},
		"X-Empty":                {},
		"X-Z":                    {"1"},
		"X-A":                    {"2"},
	}
	first, err := connectHead("wss://example.com/ws", hdr)
	if err != nil {
		t.Fatalf("connectHead: %v", err)
	}
	for i := 0; i < 50; i++ {
		got, err := connectHead("wss://example.com/ws", hdr)
		if err != nil {
			t.Fatalf("iter %d: %v", i, err)
		}
		if !bytes.Equal(got, first) {
			t.Fatalf("iter %d non-deterministic:\ngot:\n%s\nwant:\n%s", i, got, first)
		}
	}
	s := string(first)
	if !strings.Contains(s, "Cookie: a=1; b=2; c=3\n") {
		t.Errorf("connectHead Cookie mismatch:\n%s", s)
	}
	if !strings.Contains(s, "Origin: https://allowed.example\n") || strings.Contains(s, "evil") {
		t.Errorf("connectHead Origin must pick single value without comma joining:\n%s", s)
	}
	if !strings.Contains(s, "Referer: https://ref1.example/a\n") || strings.Contains(s, "ref2") {
		t.Errorf("connectHead Referer must pick single value:\n%s", s)
	}
	if !strings.Contains(s, "Sec-WebSocket-Protocol: chat, superchat\n") {
		t.Errorf("connectHead Sec-WebSocket-Protocol mismatch:\n%s", s)
	}
	if strings.Contains(s, "X-Empty:") {
		t.Errorf("connectHead leaked empty-slice header:\n%s", s)
	}

	// Reject Unicode smuggling and unselected CTL values in connectHead too.
	for _, h := range []http.Header{
		{"Coo\u212Aie": {"a=1"}},
		{"Origin": {"https://ok.example", "bad\r\nX-Evil: 1"}},
		{"X-Null": {"a\x00b"}},
	} {
		if _, err := connectHead("wss://example.com/ws", h); err == nil {
			t.Errorf("connectHead accepted invalid header %v", h)
		}
	}
	if _, err := connectHead("wss://example.com/ws", http.Header{"X-Huge": {strings.Repeat("a", int(CHROME_NET_MAX_HEAD))}}); err == nil {
		t.Error("oversized connectHead succeeded; want error")
	}
}

func TestWithHeaderOrderValidation(t *testing.T) {
	// Defensive copy.
	input := []string{"Accept", "User-Agent", "accept"}
	ctx := WithHeaderOrder(context.Background(), input...)
	input[0] = "MUTATED"
	raw, ok := headerOrderFromContext(ctx)
	if !ok {
		t.Fatal("headerOrderFromContext missing")
	}
	parsed, err := parseCustomHeaderOrder(raw)
	if err != nil {
		t.Fatalf("parseCustomHeaderOrder: %v", err)
	}
	if len(parsed) != 2 || parsed[0] != "accept" || parsed[1] != "user-agent" {
		t.Fatalf("parsed = %v; want [accept user-agent]", parsed)
	}

	// Emits line 2 CSV and CHROME_REQ_HEADER_ORDER flag.
	u, _ := url.Parse("https://example.com/")
	req := &http.Request{Method: http.MethodGet, URL: u, Header: http.Header{"Accept": {"*/*"}}}
	head, flag, err := requestHead(req, parsed)
	if err != nil {
		t.Fatalf("requestHead with order: %v", err)
	}
	if flag != CHROME_REQ_HEADER_ORDER {
		t.Fatalf("flag = %d; want %d", flag, CHROME_REQ_HEADER_ORDER)
	}
	wantHead := "GET https://example.com/\naccept,user-agent\nAccept: */*\n"
	if string(head) != wantHead {
		t.Fatalf("head = %q; want %q", head, wantHead)
	}

	// 0-arg reset clears inherited order.
	resetCtx := WithHeaderOrder(ctx)
	resetRaw, ok := headerOrderFromContext(resetCtx)
	if !ok {
		t.Fatal("reset context missing key")
	}
	resetParsed, err := parseCustomHeaderOrder(resetRaw)
	if err != nil || len(resetParsed) != 0 {
		t.Fatalf("reset parsed = %v, err = %v; want nil, nil", resetParsed, err)
	}

	// Reject raw whitespace, CTLs, separators, Unicode, empty entries.
	for _, bad := range []string{"", " accept", "accept ", "accept\r\n", "a\x00b", "a,b", "a:b", "Coo\u212Aie"} {
		if _, err := parseCustomHeaderOrder([]string{bad}); err == nil {
			t.Errorf("parseCustomHeaderOrder(%q) succeeded; want error", bad)
		}
	}

	// Max 256 unique entries allowed; 257 rejected.
	ok256 := make([]string, maxCustomHeaderOrder)
	for i := range ok256 {
		ok256[i] = fmt.Sprintf("x-h-%d", i)
	}
	if _, err := parseCustomHeaderOrder(ok256); err != nil {
		t.Errorf("256 entries rejected: %v", err)
	}
	tooMany := append(ok256, "x-h-256")
	if _, err := parseCustomHeaderOrder(tooMany); err == nil {
		t.Error("257 entries accepted; want error")
	}
}

func TestOptionsValidationAndEngineOptions(t *testing.T) {
	for _, p := range []string{"", PlatformWindows, PlatformMacOS, PlatformLinux} {
		if err := (Options{Platform: p}).validate(); err != nil {
			t.Errorf("Platform %q rejected: %v", p, err)
		}
	}
	for _, bad := range []string{"darwin", "WINDOWS", "win32", "linux\nquic=0"} {
		if err := (Options{Platform: bad}).validate(); err == nil {
			t.Errorf("invalid Platform %q accepted", bad)
		}
	}
	for _, bad := range []Options{
		{UserAgent: "bad\r\nua"},
		{UserAgent: "bad\x00ua"},
		{UserAgent: "bad\x7fua"},
		{AcceptLanguage: "en\x01US"},
		{Proxy: "http://127.0.0.1:8080\n"},
		{Proxy: "http://127.0.0.1:8080\t"},
		{Proxy: "http://127.0.0.1:8080\x00"},
	} {
		if err := bad.validate(); err == nil {
			t.Errorf("invalid Options %+v accepted", bad)
		}
	}
	if err := (Options{UserAgent: "ua\t1", AcceptLanguage: "en\tUS"}).validate(); err != nil {
		t.Errorf("HTAB in UserAgent/AcceptLanguage rejected: %v", err)
	}

	// engineOptions omits platform= when UserAgent is explicitly set.
	if s := string((Options{Platform: PlatformWindows}).engineOptions()); !strings.Contains(s, "platform=windows\n") {
		t.Errorf("missing platform=windows in %q", s)
	}
	if s := string((Options{UserAgent: "Custom/1.0", Platform: PlatformWindows}).engineOptions()); strings.Contains(s, "platform=") {
		t.Errorf("platform= should be omitted when UserAgent is set: %q", s)
	}
}

func TestWithRequestPriorityValidation(t *testing.T) {
	highCtx := WithRequestPriority(context.Background(), PriorityHighest)
	if p, ok := requestPriorityFromContext(highCtx); !ok || p != PriorityHighest {
		t.Fatalf("got (%v, %v); want (PriorityHighest, true)", p, ok)
	}
	resetCtx := WithRequestPriority(highCtx, PriorityDefault)
	if p, ok := requestPriorityFromContext(resetCtx); !ok || p != PriorityDefault {
		t.Fatalf("reset got (%v, %v); want (PriorityDefault, true)", p, ok)
	}

	// Invalid priority must fail before acquiring a worker session.
	tr := NewTransport(Options{})
	defer tr.Close()
	for _, bad := range []RequestPriority{RequestPriority(7), RequestPriority(255)} {
		req, _ := http.NewRequestWithContext(WithRequestPriority(context.Background(), bad), http.MethodGet, "https://example.com/", nil)
		if _, err := tr.RoundTrip(req); err == nil || !strings.Contains(err.Error(), "invalid request priority") {
			t.Errorf("priority %d: err = %v; want invalid request priority error", bad, err)
		}
	}
}
