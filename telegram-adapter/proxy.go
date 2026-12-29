package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	ProxyModeDirect = "direct"
	ProxyModeHTTP   = "http"
	ProxyModeHTTPS  = "https"
	ProxyModeSOCKS5 = "socks5"
)

type ProxyConfig struct {
	Mode      string
	RawURL    string
	CAFile    string
	DialTime  time.Duration
	ParsedURL *url.URL
}

// ParseProxyConfig validates operator-configured Telegram proxy settings.
// In proxy modes (http/https/socks5), a valid proxy URL is strictly mandatory
// and direct fallback is impossible by construction.
func ParseProxyConfig(mode, rawURL, caFile string) (ProxyConfig, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	rawURL = strings.TrimSpace(rawURL)
	if m == "" {
		if rawURL == "" {
			m = ProxyModeDirect
		} else {
			u, err := url.Parse(rawURL)
			if err != nil {
				return ProxyConfig{}, errors.New("invalid TELEGRAM_PROXY_URL")
			}
			m = strings.ToLower(u.Scheme)
		}
	}
	cfg := ProxyConfig{
		Mode:     m,
		RawURL:   rawURL,
		CAFile:   strings.TrimSpace(caFile),
		DialTime: 10 * time.Second,
	}
	switch m {
	case ProxyModeDirect:
		if rawURL != "" {
			return ProxyConfig{}, errors.New("TELEGRAM_PROXY_URL must be empty when TELEGRAM_PROXY_MODE=direct")
		}
		return cfg, nil
	case ProxyModeHTTP, ProxyModeHTTPS, ProxyModeSOCKS5:
		if rawURL == "" {
			return ProxyConfig{}, fmt.Errorf("TELEGRAM_PROXY_URL is required for TELEGRAM_PROXY_MODE=%s", m)
		}
		u, err := url.Parse(rawURL)
		if err != nil || u.Hostname() == "" || u.Port() == "" {
			return ProxyConfig{}, errors.New("TELEGRAM_PROXY_URL must include scheme, host, and port")
		}
		scheme := strings.ToLower(u.Scheme)
		if m == ProxyModeSOCKS5 && scheme != "socks5" && scheme != "socks5h" {
			return ProxyConfig{}, errors.New("TELEGRAM_PROXY_URL scheme must be socks5 or socks5h")
		}
		if m == ProxyModeHTTP && scheme != "http" {
			return ProxyConfig{}, errors.New("TELEGRAM_PROXY_URL scheme must be http")
		}
		if m == ProxyModeHTTPS && scheme != "https" {
			return ProxyConfig{}, errors.New("TELEGRAM_PROXY_URL scheme must be https")
		}
		cfg.ParsedURL = u
		return cfg, nil
	default:
		return ProxyConfig{}, fmt.Errorf("unsupported TELEGRAM_PROXY_MODE %q (use direct, http, https, or socks5)", m)
	}
}

// RedactedURL returns a log-safe proxy description without any username or password.
func (c ProxyConfig) RedactedURL() string {
	if c.Mode == ProxyModeDirect || c.ParsedURL == nil {
		return "direct"
	}
	authLabel := "no-auth"
	if c.ParsedURL.User != nil {
		authLabel = "auth-configured"
	}
	return fmt.Sprintf("%s://%s (%s)", c.Mode, c.ParsedURL.Host, authLabel)
}

func loadTLSConfig(caFile string) (*tls.Config, error) {
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		// TLS certificate verification is NEVER disabled.
		InsecureSkipVerify: false,
	}
	if strings.TrimSpace(caFile) == "" {
		return cfg, nil
	}
	pemBytes, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("failed to read CA file: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, errors.New("failed to parse CA certificates")
	}
	cfg.RootCAs = pool
	return cfg, nil
}

// NewHTTPClient constructs an http.Client strictly bound to the configured proxy mode.
// When Mode != direct, it is mathematically impossible for the transport to fall back
// to a direct connection to api.telegram.org.
func (c ProxyConfig) NewHTTPClient(timeout time.Duration) (*http.Client, error) {
	tlsCfg, err := loadTLSConfig(c.CAFile)
	if err != nil {
		return nil, err
	}
	dialTimeout := c.DialTime
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	baseDialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}

	transport := &http.Transport{
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: timeout,
	}

	switch c.Mode {
	case ProxyModeDirect:
		// Never inherit ambient HTTP_PROXY/HTTPS_PROXY silently in direct mode.
		transport.Proxy = nil
		transport.DialContext = baseDialer.DialContext

	case ProxyModeHTTP, ProxyModeHTTPS:
		proxyHost := c.ParsedURL.Host
		transport.Proxy = http.ProxyURL(c.ParsedURL)
		// A private proxy CA must never replace the trust roots of the final Bot API TLS session.
		if c.Mode == ProxyModeHTTPS {
			tlsCfg.ServerName = c.ParsedURL.Hostname()
			transport.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if !strings.EqualFold(addr, proxyHost) {
					return nil, errors.New("unexpected TLS proxy address")
				}
				d := tls.Dialer{NetDialer: baseDialer, Config: tlsCfg}
				return d.DialContext(ctx, network, proxyHost)
			}
		}
		// Fail-closed: only permit dialing the configured proxy endpoint itself!
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !strings.EqualFold(addr, proxyHost) {
				return nil, fmt.Errorf("proxy fail-closed: direct dial to %s blocked", addr)
			}
			return baseDialer.DialContext(ctx, network, proxyHost)
		}

	case ProxyModeSOCKS5:
		proxyHost := c.ParsedURL.Host
		var user, pass string
		var hasAuth bool
		if c.ParsedURL.User != nil {
			user = c.ParsedURL.User.Username()
			pass, _ = c.ParsedURL.User.Password()
			hasAuth = true
		}
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" && network != "tcp4" && network != "tcp6" {
				return nil, fmt.Errorf("socks5 unsupported network %q", network)
			}
			return dialSOCKS5(ctx, baseDialer, proxyHost, addr, hasAuth, user, pass)
		}

	default:
		return nil, fmt.Errorf("unsupported proxy mode %q", c.Mode)
	}

	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

// dialSOCKS5 implements RFC 1928 + RFC 1929 (username/password auth) using only Go stdlib.
// Domain names are forwarded to the proxy (ATYP=0x03) so DNS does not leak locally.
func dialSOCKS5(ctx context.Context, dialer *net.Dialer, proxyAddr, targetAddr string, hasAuth bool, user, pass string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, fmt.Errorf("invalid target address: %w", err)
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, errors.New("invalid target port")
	}

	conn, err := dialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("socks5 proxy unreachable: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = conn.Close()
		}
	}()
	if dl, hasDL := ctx.Deadline(); hasDL {
		_ = conn.SetDeadline(dl)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	// 1. Method negotiation
	if hasAuth {
		if len(user) > 255 || len(pass) > 255 {
			return nil, errors.New("socks5 credentials exceed RFC 1929 limit")
		}
		if _, err := conn.Write([]byte{0x05, 0x01, 0x02}); err != nil {
			return nil, fmt.Errorf("socks5 greeting failed: %w", err)
		}
	} else {
		if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
			return nil, fmt.Errorf("socks5 greeting failed: %w", err)
		}
	}
	var methodResp [2]byte
	if _, err := io.ReadFull(conn, methodResp[:]); err != nil {
		return nil, fmt.Errorf("socks5 method reply failed: %w", err)
	}
	if methodResp[0] != 0x05 {
		return nil, errors.New("invalid socks5 protocol version")
	}
	switch methodResp[1] {
	case 0x00:
		if hasAuth {
			return nil, errors.New("socks5 proxy declined authentication")
		}
	case 0x02:
		if !hasAuth {
			return nil, errors.New("socks5 proxy requires authentication")
		}
		authReq := make([]byte, 0, 3+len(user)+len(pass))
		authReq = append(authReq, 0x01, byte(len(user)))
		authReq = append(authReq, user...)
		authReq = append(authReq, byte(len(pass)))
		authReq = append(authReq, pass...)
		if _, err := conn.Write(authReq); err != nil {
			return nil, errors.New("socks5 auth write failed")
		}
		var authResp [2]byte
		if _, err := io.ReadFull(conn, authResp[:]); err != nil {
			return nil, errors.New("socks5 auth reply failed")
		}
		if authResp[1] != 0x00 {
			return nil, errors.New("socks5 proxy authentication failed")
		}
	default:
		return nil, errors.New("socks5 proxy rejected authentication methods")
	}

	// 2. CONNECT command
	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return nil, errors.New("socks5 target hostname too long")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	var portBytes [2]byte
	binary.BigEndian.PutUint16(portBytes[:], uint16(portNum))
	req = append(req, portBytes[:]...)
	if _, err := conn.Write(req); err != nil {
		return nil, fmt.Errorf("socks5 connect write failed: %w", err)
	}

	// 3. Read reply header + bound address
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return nil, fmt.Errorf("socks5 connect reply failed: %w", err)
	}
	if hdr[0] != 0x05 || hdr[1] != 0x00 {
		return nil, fmt.Errorf("socks5 connect rejected (code 0x%02x)", hdr[1])
	}
	var discardLen int
	switch hdr[3] {
	case 0x01:
		discardLen = 4 + 2
	case 0x04:
		discardLen = 16 + 2
	case 0x03:
		var ln [1]byte
		if _, err := io.ReadFull(conn, ln[:]); err != nil {
			return nil, errors.New("socks5 reply domain length failed")
		}
		discardLen = int(ln[0]) + 2
	default:
		return nil, errors.New("socks5 unsupported reply address type")
	}
	if _, err := io.CopyN(io.Discard, conn, int64(discardLen)); err != nil {
		return nil, errors.New("socks5 reply tail read failed")
	}
	_ = conn.SetDeadline(time.Time{})
	ok = true
	return conn, nil
}
