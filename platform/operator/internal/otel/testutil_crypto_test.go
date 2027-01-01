package otel

import (
	"net/http"
	"net/http/httptest"
)

// rewiredClient builds an HTTP client whose requests to any host go to srv.
func rewiredClient(srv *httptest.Server) *http.Client {
	base := srv.Client().Transport
	tr := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.URL.Scheme = "https"
		clone.URL.Host = srv.Listener.Addr().String()
		clone.Host = srv.Listener.Addr().String()
		return base.RoundTrip(clone)
	})
	return &http.Client{Transport: tr}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
