package utils

import (
	"context"
	"net"
	"net/http"
	"net/http/httputil"
)

// ProxyThrough forwards a request to path on host over a connection that dial opens for it alone.
func ProxyThrough(host, path string, dial func(context.Context) (net.Conn, error)) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.Out.URL.Scheme, r.Out.URL.Host, r.Out.URL.Path, r.Out.URL.RawPath = "http", host, path, ""
		},
		Transport: &http.Transport{
			DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
			DisableKeepAlives: true,
		},
	}
}
