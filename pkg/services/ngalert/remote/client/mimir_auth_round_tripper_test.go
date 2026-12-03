package client

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestMimirAuthRoundTripper_RoundTrip(t *testing.T) {
	t.Run("sets X-Scope-OrgID when only tenant ID is provided", func(t *testing.T) {
		var captured *http.Request
		rt := &MimirAuthRoundTripper{
			TenantID: "tenant-1",
			Next: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				captured = req
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		}

		req := httptest.NewRequest(http.MethodGet, "https://mimir.example.com/api/v1/limits", nil)
		resp, err := rt.RoundTrip(req)
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.NoError(t, resp.Body.Close())

		assert.Equal(t, "tenant-1", captured.Header.Get(MimirTenantHeader))
		assert.Empty(t, captured.Header.Get("Authorization"))
	})

	t.Run("sets Basic Auth when both tenant ID and password are provided", func(t *testing.T) {
		var captured *http.Request
		rt := &MimirAuthRoundTripper{
			TenantID: "tenant-1",
			Password: "secret-password",
			Next: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				captured = req
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		}

		req := httptest.NewRequest(http.MethodGet, "https://mimir.example.com/api/v1/limits", nil)
		resp, err := rt.RoundTrip(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())

		user, pass, ok := captured.BasicAuth()
		require.True(t, ok)
		assert.Equal(t, "tenant-1", user)
		assert.Equal(t, "secret-password", pass)
		assert.Empty(t, captured.Header.Get(MimirTenantHeader))
	})

	t.Run("sets no auth headers when tenant ID is empty", func(t *testing.T) {
		var captured *http.Request
		rt := &MimirAuthRoundTripper{
			Password: "unused-password",
			Next: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				captured = req
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}),
		}

		req := httptest.NewRequest(http.MethodGet, "https://mimir.example.com/api/v1/limits", nil)
		resp, err := rt.RoundTrip(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())

		assert.Empty(t, captured.Header.Get(MimirTenantHeader))
		assert.Empty(t, captured.Header.Get("Authorization"))
	})

	t.Run("propagates error from Next round tripper", func(t *testing.T) {
		rt := &MimirAuthRoundTripper{
			TenantID: "tenant-1",
			Next: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("transport failed")
			}),
		}

		req := httptest.NewRequest(http.MethodGet, "https://mimir.example.com/api/v1/limits", nil)
		resp, err := rt.RoundTrip(req)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		require.EqualError(t, err, "transport failed")
		assert.Nil(t, resp)
	})
}
