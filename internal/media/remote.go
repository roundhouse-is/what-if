package media

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

const maxRemoteRedirects = 3

var (
	blockedV4Prefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),       // this network
		netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT
		netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
		netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
		netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
		netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
		netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
		netip.MustParsePrefix("240.0.0.0/4"),     // reserved
	}
	blockedV6Prefixes = []netip.Prefix{
		netip.MustParsePrefix("64:ff9b::/96"),   // NAT64 well-known
		netip.MustParsePrefix("64:ff9b:1::/48"), // NAT64 local-use
		netip.MustParsePrefix("100::/64"),       // discard-only
		netip.MustParsePrefix("2001::/32"),      // Teredo
		netip.MustParsePrefix("2001:db8::/32"),  // documentation
		netip.MustParsePrefix("2002::/16"),      // 6to4
	}
)

// RemoteFetcher fetches allowlisted HTTPS media URLs with SSRF and size protections.
type RemoteFetcher struct {
	AllowHosts        []string
	Timeout           time.Duration
	AllowedModalities []string

	lookupIP  func(ctx context.Context, host string) ([]net.IPAddr, error)
	dialRaw   func(ctx context.Context, network, addr string) (net.Conn, error)
	tlsConfig *tls.Config
}

// HostAllowed reports whether host matches at least one exact or '*.suffix' allowlist entry.
func HostAllowed(host string, patterns []string) bool {
	h := normalizeHost(host)
	if h == "" {
		return false
	}
	for _, pat := range patterns {
		p := normalizeHost(pat)
		if p == "" || p == "*" || p == "*." {
			continue
		}
		if suffix, ok := strings.CutPrefix(p, "*."); ok {
			if strings.HasSuffix(h, "."+suffix) && len(h) > len(suffix)+1 {
				return true
			}
			continue
		}
		if h == p {
			return true
		}
	}
	return false
}

func normalizeHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

func isBlockedRemoteIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast() {
		return true
	}
	if addr.Is4() {
		for _, p := range blockedV4Prefixes {
			if p.Contains(addr) {
				return true
			}
		}
		return false
	}
	if addr.Is6() {
		for _, p := range blockedV6Prefixes {
			if p.Contains(addr) {
				return true
			}
		}
	}
	return false
}

func redactRemoteURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	return u.Scheme + "://" + u.Host + u.Path
}

func validateRemoteURL(raw string, allowHosts []string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("invalid remote media URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return nil, fmt.Errorf("remote media URL %s must use https", redactRemoteURL(u))
	}
	if u.User != nil {
		return nil, fmt.Errorf("remote media URL %s must not contain user credentials", redactRemoteURL(u))
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("remote media URL missing hostname")
	}
	if !HostAllowed(host, allowHosts) {
		return nil, fmt.Errorf("remote media host %q is not in remote_media_allow_hosts", normalizeHost(host))
	}
	return u, nil
}

func (f *RemoteFetcher) effectiveTimeout() time.Duration {
	if f.Timeout <= 0 {
		return 15 * time.Second
	}
	return f.Timeout
}

// Fetch downloads rawURL over verified HTTPS, sniffs magic bytes, and optionally converts audio to WAV.
func (f *RemoteFetcher) Fetch(ctx context.Context, rawURL, declaredKind string, maxBytes int64, transcoder AudioTranscoder) (Part, error) {
	u, err := validateRemoteURL(rawURL, f.AllowHosts)
	if err != nil {
		return Part{}, err
	}
	label := redactRemoteURL(u)

	reqCtx, cancel := context.WithTimeout(ctx, f.effectiveTimeout())
	defer cancel()

	client := f.httpClient()
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Part{}, fmt.Errorf("build remote media request %s: %w", label, err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return Part{}, fmt.Errorf("fetch remote media %s: %w", label, sanitizeFetchError(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return Part{}, fmt.Errorf("fetch remote media %s: upstream returned HTTP %d", label, resp.StatusCode)
	}
	if resp.ContentLength > maxBytes {
		return Part{}, fmt.Errorf("remote media %s (%d bytes) exceeds max_media_bytes (%d bytes)", label, resp.ContentLength, maxBytes)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return Part{}, fmt.Errorf("read remote media %s: %w", label, err)
	}
	if len(data) == 0 {
		return Part{}, fmt.Errorf("remote media %s is empty", label)
	}
	if int64(len(data)) > maxBytes {
		return Part{}, fmt.Errorf("remote media %s exceeds max_media_bytes (%d bytes)", label, maxBytes)
	}

	kind, mime, ok := Sniff(data)
	if !ok {
		return Part{}, fmt.Errorf("unrecognized media signature from %s", label)
	}
	kind, err = validateKindAndMIME(label, declaredKind, kind, mime)
	if err != nil {
		return Part{}, err
	}
	if err := validateAllowedModality(f.AllowedModalities, kind); err != nil {
		return Part{}, err
	}

	if needsWAVTranscode(kind, mime) {
		if transcoder == nil {
			return Part{}, fmt.Errorf("audio transcoding is unavailable for %s (%s); provide a .wav file", label, mime)
		}
		tmpFile, err := os.CreateTemp("", "what-if-remote-*")
		if err != nil {
			return Part{}, fmt.Errorf("stage remote audio for transcoding: %w", err)
		}
		tmpPath := tmpFile.Name()
		defer func() { _ = os.Remove(tmpPath) }()
		if _, err := tmpFile.Write(data); err != nil {
			_ = tmpFile.Close()
			return Part{}, fmt.Errorf("write remote audio buffer: %w", err)
		}
		if err := tmpFile.Close(); err != nil {
			return Part{}, fmt.Errorf("close remote audio buffer: %w", err)
		}
		wavBytes, err := transcoder.ToWAV(ctx, tmpPath, maxBytes)
		if err != nil {
			return Part{}, err
		}
		return Part{
			Kind:       "audio",
			MIME:       "audio/wav",
			Data:       wavBytes,
			SourcePath: label,
			Transcoded: true,
		}, nil
	}

	return Part{
		Kind:       kind,
		MIME:       mime,
		Data:       data,
		SourcePath: label,
	}, nil
}

func (f *RemoteFetcher) httpClient() *http.Client {
	lookup := f.lookupIP
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	dialFn := f.dialRaw
	if dialFn == nil {
		d := &net.Dialer{Timeout: 10 * time.Second}
		dialFn = d.DialContext
	}

	tr := &http.Transport{
		Proxy:               nil,
		DisableKeepAlives:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		TLSClientConfig:     f.tlsConfig,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
			}
			ips, err := lookup(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("resolve remote media host %q: %w", host, err)
			}
			if len(ips) == 0 {
				return nil, fmt.Errorf("resolve remote media host %q: no addresses", host)
			}
			for _, ipAddr := range ips {
				if isBlockedRemoteIP(ipAddr.IP) {
					return nil, fmt.Errorf("remote media host %q resolved to blocked address %s", host, ipAddr.IP.String())
				}
			}
			var lastErr error
			for _, ipAddr := range ips {
				conn, derr := dialFn(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
			}
			return nil, lastErr
		},
	}

	return &http.Client{
		Transport: tr,
		Timeout:   f.effectiveTimeout(),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRemoteRedirects {
				return fmt.Errorf("remote media redirect limit (%d) exceeded", maxRemoteRedirects)
			}
			if _, err := validateRemoteURL(req.URL.String(), f.AllowHosts); err != nil {
				return err
			}
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			return nil
		},
	}
}

// sanitizeFetchError strips raw query strings embedded inside *url.Error so presigned tokens do not leak.
func sanitizeFetchError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if parsed, perr := url.Parse(ue.URL); perr == nil {
			ue = &url.Error{Op: ue.Op, URL: redactRemoteURL(parsed), Err: ue.Err}
			return ue
		}
	}
	return err
}
