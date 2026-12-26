package main

import (
	"context"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReviewConnectTLS(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("proxy credentials in origin request")
		}
		w.Write([]byte("ok"))
	}))
	defer target.Close()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != target.Listener.Addr().String() || r.Header.Get("Proxy-Authorization") != "Basic YTpi" {
			http.Error(w, "bad connect", 403)
			return
		}
		c, e := net.DialTimeout("tcp", r.Host, time.Second)
		if e != nil {
			http.Error(w, "offline", 502)
			return
		}
		h, _, e := w.(http.Hijacker).Hijack()
		if e != nil {
			c.Close()
			return
		}
		io.WriteString(h, "HTTP/1.1 200 Connection Established\r\n\r\n")
		go func() { defer c.Close(); io.Copy(c, h) }()
		defer h.Close()
		io.Copy(h, c)
	})
	for _, mode := range []string{"http", "https"} {
		start := httptest.NewServer
		if mode == "https" {
			start = httptest.NewTLSServer
		}
		p := start(handler)
		defer p.Close()
		raw := strings.Replace(p.URL, "://", "://a:b@", 1)
		ca := ""
		if mode == "https" {
			cfg, _ := ParseProxyConfig(mode, raw, "")
			client, _ := cfg.NewHTTPClient(3 * time.Second)
			if _, err := client.Get(target.URL); err == nil {
				t.Fatal("untrusted TLS accepted")
			}
			ca = filepath.Join(t.TempDir(), "ca.pem")
			if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: p.Certificate().Raw}), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cfg, err := ParseProxyConfig(mode, raw, ca)
		if err != nil {
			t.Fatal(err)
		}
		client, err := cfg.NewHTTPClient(3 * time.Second)
		if err != nil {
			t.Fatal(err)
		}
		tr := client.Transport.(*http.Transport)
		if tr.TLSClientConfig.RootCAs != nil {
			t.Fatal("proxy trust leaked to origin")
		}
		tr.TLSClientConfig.RootCAs = target.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
		req, _ := http.NewRequestWithContext(context.Background(), "GET", target.URL, nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		client.CloseIdleConnections()
		if resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode)
		}
	}
	if backoffWithJitter(1, 600) < 600*time.Second {
		t.Fatal("retry_after shortened")
	}
}
