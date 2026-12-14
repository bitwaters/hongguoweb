// Package check runs the isolated Phase 0 upstream probe.
package check

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/beilunyang/openhongguo/adapters/memstore"
	"github.com/beilunyang/openhongguo/sdk"
)

type Config struct {
	APIProxy, MediaProxy, SignerURL string
}

func client(proxy string) (*http.Client, error) {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "socks5") || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return nil, errors.New("invalid proxy configuration")
		}
		t.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

// The SDK's default HTTP adapter uses global proxy settings. Keep the API,
// signer and CDN routes independent without changing process-wide variables.
type transport struct {
	api, signer *http.Client
	endpoint    string
}

func (t transport) Do(ctx context.Context, r *sdk.Request) (*sdk.Response, error) {
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, bytes.NewReader(r.Body))
	if err != nil {
		return nil, err
	}
	c := t.api
	if t.endpoint != "" && r.URL == t.endpoint+"/feature-hash" {
		c = t.signer
	}
	for k, v := range r.Headers {
		if strings.EqualFold(k, "Authorization") || (strings.EqualFold(k, "X-Signer-Token") && c != t.signer) {
			return nil, sdk.ErrAuthenticationRequired
		}
		if strings.EqualFold(k, "Cookie") {
			lower := strings.ToLower(v)
			if strings.Contains(lower, "session") || strings.Contains(lower, "odin_tt") || !strings.Contains(v, "passport_csrf_token=;") || !strings.Contains(v, "install_id=") || !strings.Contains(v, "ttreq=") {
				return nil, sdk.ErrAuthenticationRequired
			}
		}
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const max = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if len(data) > max {
		return nil, errors.New("API response too large")
	}
	out := &sdk.Response{StatusCode: resp.StatusCode, Body: data, Headers: map[string]string{}, Cookies: map[string]string{}}
	for k := range resp.Header {
		if k != "Set-Cookie" && k != "Cookie" {
			out.Headers[k] = resp.Header.Get(k)
		}
	}
	for _, cookie := range resp.Cookies() {
		out.Cookies[cookie.Name] = cookie.Value
	}
	return out, nil
}

func New(cfg Config) (*Runner, error) {
	api, err := client(cfg.APIProxy)
	if err != nil {
		return nil, err
	}
	media, err := client(cfg.MediaProxy)
	if err != nil {
		return nil, err
	}
	signer, _ := client("")
	mode := "builtin"
	if cfg.SignerURL != "" {
		u, err := url.Parse(cfg.SignerURL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("invalid signer URL")
		}
		mode = "external"
	}
	t := transport{api, signer, strings.TrimRight(cfg.SignerURL, "/")}
	r := &Runner{media: media, mode: mode, apiProxy: cfg.APIProxy != "", mediaProxy: cfg.MediaProxy != ""}
	for i := range r.clients {
		c, err := sdk.NewClient(sdk.Options{Transport: t, ProfileStore: memstore.New(), SignerURL: cfg.SignerURL, DeviceResets: sdk.Int(0)})
		if err != nil {
			return nil, errors.New("SDK configuration failed")
		}
		r.clients[i] = c
		if i == 0 {
			r.catalog = c
		}
	}
	return r, nil
}

// Clients shares the diagnostic's SDK and transport configuration with serve.
func Clients(cfg Config) (*sdk.Client, *http.Client, error) {
	r, e := New(cfg)
	if e != nil {
		return nil, nil, e
	}
	return r.catalog, r.media, nil
}
