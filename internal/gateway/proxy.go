package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"github.com/NR3101/payments/internal/platform/httpx"
)

// newProxy returns a new reverse proxy that forwards requests to the target URL. It sets the X-Forwarded-For header and request ID header, and handles errors from the upstream service.
func newProxy(target *url.URL) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		// Rewrite drops the X-Forwarded-For headers a client made up. It also sets the request ID header to the value from the incoming request context.
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.SetXForwarded()
			pr.Out.Header.Set(httpx.RequestIDHeader, httpx.RequestIDFrom(pr.In.Context()))
		},
		Transport: &http.Transport{
			DialContext: (&net.Dialer{Timeout: 2 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			// Default config has only 2 idle connections per host, which is too low for a reverse proxy. We increase it to 100 to allow more concurrent requests to the upstream service.
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   100,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
		},
		// ModifyResponse removes the request ID header since our RequestID middleware already sets it so we avoid sending it twice to the client.
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del(httpx.RequestIDHeader)
			return nil
		},
		ErrorHandler: proxyError,
	}
}

// proxyError handles errors from the upstream service. It returns a 504 Gateway Timeout if the upstream service times out, and a 502 Bad Gateway for other errors. If the client has already disconnected, it does not write a response.
func proxyError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		httpx.Error(w, r, errUpstreamTimeout)
	case errors.Is(err, context.Canceled):
		// Client hung up, no need to write a response
	default:
		httpx.Error(w, r, fmt.Errorf("%w: %v", errUpstreamDown, err))
	}
}
