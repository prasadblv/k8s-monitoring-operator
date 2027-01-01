package monitoring

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
)

// systemPoolWith returns a cert pool with system roots plus caPEM appended.
func systemPoolWith(caPEM []byte) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if len(caPEM) > 0 {
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("ca certificate PEM is not valid")
		}
	}
	return pool, nil
}

// TLSConfigWithCA is the exported form used by cmd/manager to build the proxy
// upstream and tenancy scope TLS clients.
func TLSConfigWithCA(caPEM []byte) (*tls.Config, error) { return tlsConfigWithCA(caPEM) }

// tlsConfigWithCA builds a TLS 1.2+ client config trusting system roots plus
// caPEM (or system roots only when caPEM is empty).
func tlsConfigWithCA(caPEM []byte) (*tls.Config, error) {
	pool, err := systemPoolWith(caPEM)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}, nil
}
