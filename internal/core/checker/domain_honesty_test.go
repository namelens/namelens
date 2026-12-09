package checker

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/openrdap/rdap"
	"github.com/stretchr/testify/require"

	"github.com/namelens/namelens/internal/core"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type honestyWhoisClient struct {
	resp *WhoisResponse
	err  error
}

func (s *honestyWhoisClient) Lookup(_ context.Context, _, _ string) (*WhoisResponse, error) {
	return s.resp, s.err
}

func TestDomainChecker_FailedLookupNeverAvailable(t *testing.T) {
	t.Run("NetworkOrDNSErrorReturnsError", func(t *testing.T) {
		store := &stubBootstrapStore{
			servers: map[string][]string{"io": {"https://rdap.nic.io/"}},
		}
		client := &rdap.Client{
			HTTP: &http.Client{
				Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
					return nil, errors.New("dial tcp: lookup rdap.nic.io: no such host")
				}),
			},
		}
		dc := &DomainChecker{
			Store:         store,
			Client:        client,
			RDAPOverrides: map[string][]string{},
		}

		res, err := dc.Check(context.Background(), "example.io")
		require.NoError(t, err)
		require.Equal(t, core.AvailabilityError, res.Available)
		require.NotEqual(t, core.AvailabilityAvailable, res.Available)
	})

	t.Run("RateLimit429ReturnsRateLimited", func(t *testing.T) {
		store := &stubBootstrapStore{
			servers: map[string][]string{"dev": {"https://pubapi.registry.google/rdap"}},
		}
		client := &rdap.Client{
			HTTP: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusTooManyRequests,
						Header:     http.Header{"Retry-After": []string{"30"}},
						Body:       io.NopCloser(strings.NewReader("rate limited")),
						Request:    r,
					}, nil
				}),
			},
		}
		dc := &DomainChecker{
			Store:         store,
			Client:        client,
			RDAPOverrides: map[string][]string{},
		}

		res, err := dc.Check(context.Background(), "example.dev")
		require.NoError(t, err)
		require.Equal(t, core.AvailabilityRateLimited, res.Available)
		require.NotEqual(t, core.AvailabilityAvailable, res.Available)
	})

	t.Run("Aggregator404WithoutRedirectIsUnknownNotAvailable", func(t *testing.T) {
		store := &stubBootstrapStore{
			servers: map[string][]string{"it": {"https://rdap.org"}},
		}
		client := &rdap.Client{
			HTTP: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Header:     http.Header{},
						Body:       io.NopCloser(strings.NewReader("not found")),
						Request:    r,
					}, nil
				}),
			},
		}
		dc := &DomainChecker{
			Store:         store,
			Client:        client,
			RDAPOverrides: map[string][]string{},
		}

		res, err := dc.Check(context.Background(), "example.it")
		require.NoError(t, err)
		require.Equal(t, core.AvailabilityUnknown, res.Available)
		require.NotEqual(t, core.AvailabilityAvailable, res.Available)
	})

	t.Run("RDAPFailureFallsBackToWhoisWhenEnabled", func(t *testing.T) {
		store := &stubBootstrapStore{
			servers: map[string][]string{"it": {"https://rdap.org"}},
		}
		client := &rdap.Client{
			HTTP: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Header:     http.Header{},
						Body:       io.NopCloser(strings.NewReader("not found")),
						Request:    r,
					}, nil
				}),
			},
		}
		dc := &DomainChecker{
			Store:         store,
			Client:        client,
			RDAPOverrides: map[string][]string{},
			WhoisCfg:      WhoisFallbackConfig{Enabled: true},
			Whois: &honestyWhoisClient{
				resp: &WhoisResponse{
					Server: "whois.nic.it",
					Body:   "Domain Name: example.it\nRegistrar: Example Registrar\n",
				},
			},
		}

		res, err := dc.Check(context.Background(), "example.it")
		require.NoError(t, err)
		require.Equal(t, core.AvailabilityTaken, res.Available)
		require.Equal(t, whoisSource, res.Provenance.Source)
	})

	t.Run("DefaultOverridesCoverIoDevApp", func(t *testing.T) {
		dc := &DomainChecker{}
		for _, tld := range []string{"io", "dev", "app"} {
			servers := dc.rdapOverrideServers(tld)
			require.GreaterOrEqual(t, len(servers), 2, "expected fallback RDAP servers for .%s", tld)
		}
	})

	t.Run("TrailingDotAggregatorAndRedirectToAggregator404NotAvailable", func(t *testing.T) {
		require.True(t, isRDAPAggregator("https://rdap.org./domain/example.it"))
		require.True(t, isRDAPAggregator("https://rdap.net./rdap/domain/example.it"))

		// Non-aggregator bootstrap server redirecting onto rdap.org which returns 404.
		store := &stubBootstrapStore{
			servers: map[string][]string{"it": {"https://rdap.example.test"}},
		}
		client := &rdap.Client{
			HTTP: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					redirectReq := r.Clone(r.Context())
					redirectReq.URL.Host = "rdap.org."
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Header:     http.Header{},
						Body:       io.NopCloser(strings.NewReader("not found")),
						Request:    redirectReq,
					}, nil
				}),
			},
		}
		dc := &DomainChecker{
			Store:         store,
			Client:        client,
			RDAPOverrides: map[string][]string{},
		}

		res, err := dc.Check(context.Background(), "example.it")
		require.NoError(t, err)
		require.Equal(t, core.AvailabilityUnknown, res.Available)
	})

	t.Run("AggregatorRedirectOffToAuthoritative404IsAvailable", func(t *testing.T) {
		store := &stubBootstrapStore{
			servers: map[string][]string{"io": {"https://rdap.org"}},
		}
		client := &rdap.Client{
			HTTP: &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					authReq := r.Clone(r.Context())
					authReq.URL.Host = "rdap.identitydigital.services"
					return &http.Response{
						StatusCode: http.StatusNotFound,
						Header:     http.Header{},
						Body:       io.NopCloser(strings.NewReader("not found")),
						Request:    authReq,
					}, nil
				}),
			},
		}
		dc := &DomainChecker{
			Store:         store,
			Client:        client,
			RDAPOverrides: map[string][]string{},
		}

		res, err := dc.Check(context.Background(), "unregistered-example.io")
		require.NoError(t, err)
		require.Equal(t, core.AvailabilityAvailable, res.Available)
	})

	t.Run("WhoisTakenMarkerBeatsNotFoundSubstring", func(t *testing.T) {
		body := "Domain Name: example.com\nRegistrant Organization: Not Found LLC\nStatus: active\n"
		avail, _ := interpretWhois(body, normalizeWhoisPatterns(WhoisFallbackConfig{}))
		require.Equal(t, core.AvailabilityTaken, avail)
	})
}
