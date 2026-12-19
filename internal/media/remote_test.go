package media

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHostAllowed(t *testing.T) {
	patterns := []string{"assets.example.com", "*.cdn.example.net"}

	for _, host := range []string{"assets.example.com", "ASSETS.EXAMPLE.COM.", "img.cdn.example.net", "a.b.cdn.example.net"} {
		if !HostAllowed(host, patterns) {
			t.Fatalf("expected HostAllowed(%q) == true", host)
		}
	}
	for _, host := range []string{"cdn.example.net", "evilassets.example.com", "example.com", ""} {
		if HostAllowed(host, patterns) {
			t.Fatalf("expected HostAllowed(%q) == false", host)
		}
	}
	if HostAllowed("anything.com", []string{"*", "*.", ""}) {
		t.Fatal("wildcard patterns '*' and '*.' must never allow hosts")
	}
}

func TestIsBlockedRemoteIP(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"::1",
		"10.0.0.5",
		"172.16.4.2",
		"192.168.1.10",
		"169.254.169.254",
		"fe80::1",
		"100.64.0.1",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"0.0.0.0",
		"0.1.2.3",
		"::",
		"224.0.0.1",
		"240.0.0.1",
	}
	for _, s := range blocked {
		ip := net.ParseIP(s)
		if ip == nil || !isBlockedRemoteIP(ip) {
			t.Fatalf("expected %q to be blocked", s)
		}
	}
	for _, s := range []string{"93.184.216.34", "2606:4700:4700::1111"} {
		ip := net.ParseIP(s)
		if ip == nil || isBlockedRemoteIP(ip) {
			t.Fatalf("expected public IP %q to be allowed", s)
		}
	}
}

func TestRemoteFetcherSecurityAndFetch(t *testing.T) {
	var redirectSawAuth, redirectSawCookie atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("/ok.png", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			redirectSawAuth.Store(true)
		}
		if r.Header.Get("Cookie") != "" {
			redirectSawCookie.Store(true)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(minimalPNG())
	})
	mux.HandleFunc("/redirect-allowed", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://sub.cdn.example.com/ok.png?token=sig-123", http.StatusFound)
	})
	mux.HandleFunc("/redirect-evil", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.net/ok.png", http.StatusFound)
	})
	mux.HandleFunc("/redirect-http", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://assets.example.com/ok.png", http.StatusFound)
	})
	mux.HandleFunc("/big.png", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(append(minimalPNG(), make([]byte, 4096)...))
	})
	mux.HandleFunc("/bad-mime", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("not an image or audio payload"))
	})
	mux.HandleFunc("/note.mp3", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3-body"))
	})

	srv := httptest.NewTLSServer(mux)
	defer srv.Close()

	srvAddr := srv.Listener.Addr().String()
	baseFetcher := func(resolvedIP net.IP) *RemoteFetcher {
		return &RemoteFetcher{
			AllowHosts: []string{"assets.example.com", "*.cdn.example.com"},
			Timeout:    5 * time.Second,
			tlsConfig:  &tls.Config{InsecureSkipVerify: true},
			lookupIP: func(_ context.Context, _ string) ([]net.IPAddr, error) {
				return []net.IPAddr{{IP: resolvedIP}}, nil
			},
			dialRaw: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, srvAddr)
			},
		}
	}

	ctx := context.Background()
	publicFetcher := baseFetcher(net.ParseIP("93.184.216.34"))

	// 1. Valid HTTPS fetch with presigned query token redacts query string in SourcePath.
	part, err := publicFetcher.Fetch(ctx, "https://assets.example.com/ok.png?X-Amz-Signature=topsecret", "", 1024, nil)
	if err != nil {
		t.Fatalf("Fetch valid PNG failed: %v", err)
	}
	if part.Kind != "image" || part.MIME != "image/png" {
		t.Fatalf("unexpected sniffed part: %+v", part)
	}
	if part.SourcePath != "https://assets.example.com/ok.png" || strings.Contains(part.SourcePath, "topsecret") {
		t.Fatalf("expected redacted SourcePath, got %q", part.SourcePath)
	}

	// 2. Allowed redirect succeeds without propagating credentials.
	if _, err := publicFetcher.Fetch(ctx, "https://assets.example.com/redirect-allowed", "", 1024, nil); err != nil {
		t.Fatalf("redirect to allowlisted subdomain failed: %v", err)
	}
	if redirectSawAuth.Load() || redirectSawCookie.Load() {
		t.Fatal("expected Authorization/Cookie headers to be absent/stripped on redirect")
	}

	// 3. Disallowed redirect host or http downgrade fails cleanly.
	if _, err := publicFetcher.Fetch(ctx, "https://assets.example.com/redirect-evil", "", 1024, nil); err == nil {
		t.Fatal("expected redirect to non-allowlisted host to fail")
	}
	if _, err := publicFetcher.Fetch(ctx, "https://assets.example.com/redirect-http", "", 1024, nil); err == nil {
		t.Fatal("expected http downgrade redirect to fail")
	}

	// 4. Direct http://, userinfo, non-allowlisted host, and error-token leakage checks.
	if _, err := publicFetcher.Fetch(ctx, "http://assets.example.com/ok.png", "", 1024, nil); err == nil {
		t.Fatal("expected http:// to be rejected")
	}
	if _, err := publicFetcher.Fetch(ctx, "https://user:pass@assets.example.com/ok.png", "", 1024, nil); err == nil {
		t.Fatal("expected userinfo URL to be rejected")
	}
	if _, err := publicFetcher.Fetch(ctx, "https://evil.example.com/ok.png?X-Amz-Signature=leak", "", 1024, nil); err == nil || strings.Contains(err.Error(), "leak") {
		t.Fatalf("expected unallowlisted error without token leak, got: %v", err)
	}

	// 5. SSRF dial check blocks metadata/private/loopback IPs without dialing.
	var dialed atomic.Bool
	ssrfFetcher := baseFetcher(net.ParseIP("169.254.169.254"))
	ssrfFetcher.dialRaw = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed.Store(true)
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	if _, err := ssrfFetcher.Fetch(ctx, "https://assets.example.com/ok.png", "", 1024, nil); err == nil {
		t.Fatal("expected metadata IP resolution to be blocked")
	}
	if dialed.Load() {
		t.Fatal("dialRaw must not be invoked when DNS resolves to a blocked IP")
	}

	// 6. Oversized payload and bad magic bytes fail cleanly.
	if _, err := publicFetcher.Fetch(ctx, "https://assets.example.com/big.png?sig=secret99", "", 1024, nil); err == nil || strings.Contains(err.Error(), "secret99") {
		t.Fatalf("expected size rejection without token leak, got: %v", err)
	}
	if _, err := publicFetcher.Fetch(ctx, "https://assets.example.com/bad-mime", "", 1024, nil); err == nil {
		t.Fatal("expected magic-byte rejection")
	}

	// 7. Remote compressed audio triggers transcoder and cleans up stage file.
	ft := &fakeTranscoder{wav: minimalWAV()}
	wavPart, err := publicFetcher.Fetch(ctx, "https://assets.example.com/note.mp3?sig=1", "", 1024, ft)
	if err != nil {
		t.Fatalf("Fetch audio transcode failed: %v", err)
	}
	if !ft.called || !wavPart.Transcoded || wavPart.MIME != "audio/wav" {
		t.Fatalf("expected transcoded audio/wav, got %+v", wavPart)
	}

	// 8. Disallowed remote modality fails before transcoding.
	ftDisallowed := &fakeTranscoder{wav: minimalWAV()}
	restrictedFetcher := baseFetcher(net.ParseIP("93.184.216.34"))
	restrictedFetcher.AllowedModalities = []string{"image"}
	if _, err := restrictedFetcher.Fetch(ctx, "https://assets.example.com/note.mp3", "", 1024, ftDisallowed); err == nil || !strings.Contains(err.Error(), "not enabled") {
		t.Fatalf("expected disallowed remote audio error, got %v", err)
	}
	if ftDisallowed.called {
		t.Fatal("transcoder must not run when fetched remote modality is disabled")
	}
}

type capturingTranscoder struct {
	called bool
	gotCtx context.Context
	wav    []byte
}

func (c *capturingTranscoder) ToWAV(ctx context.Context, _ string, _ int64) ([]byte, error) {
	c.called = true
	c.gotCtx = ctx
	return c.wav, nil
}

func TestBlockedRemoteSpecialCIDRs(t *testing.T) {
	tests := []struct {
		name    string
		ip      string
		blocked bool
	}{
		{name: "ietf protocol assignments", ip: "192.0.0.1", blocked: true},
		{name: "test-net-1", ip: "192.0.2.1", blocked: true},
		{name: "benchmarking", ip: "198.18.0.1", blocked: true},
		{name: "test-net-2", ip: "198.51.100.1", blocked: true},
		{name: "test-net-3", ip: "203.0.113.1", blocked: true},
		{name: "nat64 well-known", ip: "64:ff9b::1", blocked: true},
		{name: "nat64 local-use", ip: "64:ff9b:1::1", blocked: true},
		{name: "discard-only", ip: "100::1", blocked: true},
		{name: "teredo", ip: "2001::1", blocked: true},
		{name: "documentation v6", ip: "2001:db8::1", blocked: true},
		{name: "6to4", ip: "2002::1", blocked: true},
		{name: "public ipv4", ip: "93.184.216.34", blocked: false},
		{name: "public ipv6", ip: "2606:2800:220:1:248:1893:25c8:1946", blocked: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ip := net.ParseIP(tc.ip)
			if ip == nil {
				t.Fatalf("failed to parse IP %q", tc.ip)
			}
			got := isBlockedRemoteIP(ip)
			if got != tc.blocked {
				t.Fatalf("isBlockedRemoteIP(%q) = %v, want %v", tc.ip, got, tc.blocked)
			}
		})
	}
}

func TestRemoteDefaultTimeout(t *testing.T) {
	if got := (&RemoteFetcher{}).httpClient().Timeout; got != 15*time.Second {
		t.Fatalf("default httpClient timeout = %v, want 15s", got)
	}
	if got := (&RemoteFetcher{Timeout: -1 * time.Second}).httpClient().Timeout; got != 15*time.Second {
		t.Fatalf("negative httpClient timeout = %v, want 15s", got)
	}
	if got := (&RemoteFetcher{Timeout: 7 * time.Second}).httpClient().Timeout; got != 7*time.Second {
		t.Fatalf("explicit httpClient timeout = %v, want 7s", got)
	}
}

func TestRemoteTranscodeContext(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/note.mp3", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ID3\x03\x00\x00\x00\x00\x00\x00fake-mp3-body"))
	})

	srv := httptest.NewTLSServer(mux)
	defer srv.Close()

	srvAddr := srv.Listener.Addr().String()
	fetcher := &RemoteFetcher{
		AllowHosts: []string{"assets.example.com"},
		Timeout:    2 * time.Second,
		tlsConfig:  &tls.Config{InsecureSkipVerify: true},
		lookupIP: func(_ context.Context, _ string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		dialRaw: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srvAddr)
		},
	}

	ct := &capturingTranscoder{wav: minimalWAV()}
	if _, err := fetcher.Fetch(context.Background(), "https://assets.example.com/note.mp3", "", 1024, ct); err != nil {
		t.Fatalf("Fetch audio transcode failed: %v", err)
	}
	if !ct.called {
		t.Fatal("expected transcoder to be called")
	}
	if _, hasDeadline := ct.gotCtx.Deadline(); hasDeadline {
		t.Fatal("expected transcoder ctx to not inherit RemoteFetcher download timeout deadline")
	}
}
