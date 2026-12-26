// Package netx has the HTTP client.
package netx

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Client returns an HTTP client sending the given User-Agent.
func Client(userAgent string, timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	return &http.Client{Timeout: timeout, Transport: uaTransport{ua: userAgent, rt: tr}}
}

type uaTransport struct {
	ua string
	rt http.RoundTripper
}

func (t uaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("User-Agent") == "" {
		r = r.Clone(r.Context())
		r.Header.Set("User-Agent", t.ua)
	}
	return t.rt.RoundTrip(r)
}

// StatusError is returned for HTTP responses outside 2xx.
type StatusError struct {
	URL    string
	Status int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("HTTP %d for %s: %s", e.Status, e.URL, e.Body)
}

// Check turns a non-2xx response into a StatusError (and closes its body).
func Check(resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	resp.Body.Close()
	return &StatusError{URL: resp.Request.URL.String(), Status: resp.StatusCode, Body: string(b)}
}
