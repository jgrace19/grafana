package authapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func newTestClient(t *testing.T, handler http.HandlerFunc) Service {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return New(Config{ApiURL: srv.URL, Token: "secret-token"}, srv.Client())
}

func TestAuthApiClient_CreateAccessPolicy(t *testing.T) {
	ctx := context.Background()
	payload := CreateAccessPolicyPayload{
		Name:        "policy-1",
		DisplayName: "Policy One",
		Realms: []Realm{
			{
				Identifier:    "stack-1",
				Type:          "stack",
				LabelPolicies: []LabelPolicy{{Selector: `{env="prod"}`}},
			},
		},
		Scopes: []string{"metrics:read", "logs:read"},
	}

	t.Run("success", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/v1/accesspolicies", r.URL.Path)
			assert.Equal(t, "req-123", r.Header.Get("x-request-id"))
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "Bearer secret-token", r.Header.Get("Authorization"))

			var got CreateAccessPolicyPayload
			require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
			assert.Equal(t, payload, got)

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"id":"ap-1","name":"policy-1"}}`))
		})

		policy, err := client.CreateAccessPolicy(ctx, CreateAccessPolicyParams{RequestID: "req-123"}, payload)
		require.NoError(t, err)
		assert.Equal(t, AccessPolicy{ID: "ap-1", Name: "policy-1"}, policy)
	})

	t.Run("unexpected status code", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("forbidden"))
		})

		_, err := client.CreateAccessPolicy(ctx, CreateAccessPolicyParams{}, payload)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "code=403")
		assert.Contains(t, err.Error(), "forbidden")
	})

	t.Run("malformed response json", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{not-json"))
		})

		_, err := client.CreateAccessPolicy(ctx, CreateAccessPolicyParams{}, payload)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unmarshaling response body")
	})

	t.Run("invalid base url and transport error", func(t *testing.T) {
		badURLClient := New(Config{ApiURL: "://invalid"}, http.DefaultClient)
		_, err := badURLClient.CreateAccessPolicy(ctx, CreateAccessPolicyParams{}, payload)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "building authapi access policy url")

		errClient := New(Config{ApiURL: "https://auth.example.com"}, &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("network down")
			}),
		})
		_, err = errClient.CreateAccessPolicy(ctx, CreateAccessPolicyParams{}, payload)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "network down")
	})
}

func TestAuthApiClient_DeleteAccessPolicy(t *testing.T) {
	ctx := context.Background()

	for _, status := range []int{http.StatusOK, http.StatusNoContent} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodDelete, r.Method)
				assert.Equal(t, "/v1/accesspolicies/ap-42", r.URL.Path)
				assert.Equal(t, "req-del", r.Header.Get("x-request-id"))
				assert.Equal(t, "Bearer secret-token", r.Header.Get("Authorization"))
				w.WriteHeader(status)
			})

			deleted, err := client.DeleteAccessPolicy(ctx, DeleteAccessPolicyParams{
				RequestID:      "req-del",
				AccessPolicyID: "ap-42",
			})
			require.NoError(t, err)
			assert.True(t, deleted)
		})
	}

	t.Run("not found returns false without error", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		})

		deleted, err := client.DeleteAccessPolicy(ctx, DeleteAccessPolicyParams{AccessPolicyID: "missing"})
		require.NoError(t, err)
		assert.False(t, deleted)
	})

	t.Run("unexpected status code", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		})

		deleted, err := client.DeleteAccessPolicy(ctx, DeleteAccessPolicyParams{AccessPolicyID: "ap-1"})
		require.Error(t, err)
		assert.False(t, deleted)
		assert.Contains(t, err.Error(), "code=500")
		assert.Contains(t, err.Error(), "boom")
	})

	t.Run("invalid base url and transport error", func(t *testing.T) {
		badURLClient := New(Config{ApiURL: "://invalid"}, http.DefaultClient)
		_, err := badURLClient.DeleteAccessPolicy(ctx, DeleteAccessPolicyParams{AccessPolicyID: "ap-1"})
		require.Error(t, err)

		errClient := New(Config{ApiURL: "https://auth.example.com"}, &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("dial failed")
			}),
		})
		_, err = errClient.DeleteAccessPolicy(ctx, DeleteAccessPolicyParams{AccessPolicyID: "ap-1"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dial failed")
	})
}

func TestAuthApiClient_ListAccessPolicies(t *testing.T) {
	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/v1/accesspolicies", r.URL.Path)
			assert.Equal(t, "my-policy", r.URL.Query().Get("name"))
			assert.Equal(t, "req-list", r.Header.Get("x-request-id"))
			assert.Equal(t, "application/json", r.Header.Get("Accept"))
			assert.Equal(t, "Bearer secret-token", r.Header.Get("Authorization"))

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":[{"id":"ap-1","name":"my-policy"},{"id":"ap-2","name":"my-policy-2"}]}`))
		})

		policies, err := client.ListAccessPolicies(ctx, ListAccessPoliciesParams{
			RequestID: "req-list",
			Name:      "my-policy",
		})
		require.NoError(t, err)
		assert.Equal(t, []AccessPolicy{
			{ID: "ap-1", Name: "my-policy"},
			{ID: "ap-2", Name: "my-policy-2"},
		}, policies)
	})

	t.Run("unexpected status code", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway"))
		})

		_, err := client.ListAccessPolicies(ctx, ListAccessPoliciesParams{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "code=502")
		assert.Contains(t, err.Error(), "bad gateway")
	})

	t.Run("malformed response json", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("invalid"))
		})

		_, err := client.ListAccessPolicies(ctx, ListAccessPoliciesParams{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unmarshaling response body")
	})

	t.Run("invalid base url and transport error", func(t *testing.T) {
		badURLClient := New(Config{ApiURL: "://invalid"}, http.DefaultClient)
		_, err := badURLClient.ListAccessPolicies(ctx, ListAccessPoliciesParams{})
		require.Error(t, err)

		errClient := New(Config{ApiURL: "https://auth.example.com"}, &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("timeout")
			}),
		})
		_, err = errClient.ListAccessPolicies(ctx, ListAccessPoliciesParams{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "timeout")
	})
}

func TestAuthApiClient_ListTokens(t *testing.T) {
	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/v1/tokens", r.URL.Path)
			assert.Equal(t, "policy-a", r.URL.Query().Get("accessPolicyName"))
			assert.Equal(t, "tok-a", r.URL.Query().Get("name"))
			assert.Equal(t, "req-toks", r.Header.Get("x-request-id"))
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "Bearer secret-token", r.Header.Get("Authorization"))

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":[{"id":"t-1","accessPolicyId":"ap-1","name":"tok-a","displayName":"Token A","expiresAt":"2030-01-01T00:00:00Z"}]}`))
		})

		tokens, err := client.ListTokens(ctx, ListTokenParams{
			RequestID:        "req-toks",
			AccessPolicyName: "policy-a",
			TokenName:        "tok-a",
		})
		require.NoError(t, err)
		assert.Equal(t, []TokenView{
			{
				ID:             "t-1",
				AccessPolicyID: "ap-1",
				Name:           "tok-a",
				DisplayName:    "Token A",
				ExpiresAt:      "2030-01-01T00:00:00Z",
			},
		}, tokens)
	})

	t.Run("unexpected status code", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("unauthorized"))
		})

		_, err := client.ListTokens(ctx, ListTokenParams{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "code=401")
		assert.Contains(t, err.Error(), "unauthorized")
	})

	t.Run("malformed response json", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{bad"))
		})

		_, err := client.ListTokens(ctx, ListTokenParams{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unmarshaling response body")
	})

	t.Run("invalid base url and transport error", func(t *testing.T) {
		badURLClient := New(Config{ApiURL: "://invalid"}, http.DefaultClient)
		_, err := badURLClient.ListTokens(ctx, ListTokenParams{})
		require.Error(t, err)

		errClient := New(Config{ApiURL: "https://auth.example.com"}, &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("eof")
			}),
		})
		_, err = errClient.ListTokens(ctx, ListTokenParams{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "eof")
	})
}

func TestAuthApiClient_CreateToken(t *testing.T) {
	ctx := context.Background()
	expiresAt := time.Date(2030, 6, 15, 12, 0, 0, 0, time.UTC)
	payload := CreateTokenPayload{
		AccessPolicyID: "ap-1",
		DisplayName:    "CI Token",
		Name:           "ci-token",
		ExpiresAt:      expiresAt,
	}

	t.Run("success", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/v1/tokens", r.URL.Path)
			assert.Equal(t, "req-ct", r.Header.Get("x-request-id"))
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			assert.Equal(t, "Bearer secret-token", r.Header.Get("Authorization"))

			var got CreateTokenPayload
			require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
			assert.Equal(t, payload.AccessPolicyID, got.AccessPolicyID)
			assert.Equal(t, payload.DisplayName, got.DisplayName)
			assert.Equal(t, payload.Name, got.Name)
			assert.True(t, payload.ExpiresAt.Equal(got.ExpiresAt))

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"data":{"id":"tok-1","accessPolicyId":"ap-1","name":"ci-token","token":"glc_secret"}}`))
		})

		tok, err := client.CreateToken(ctx, CreateTokenParams{RequestID: "req-ct"}, payload)
		require.NoError(t, err)
		assert.Equal(t, Token{
			ID:             "tok-1",
			AccessPolicyID: "ap-1",
			Name:           "ci-token",
			Token:          "glc_secret",
		}, tok)
	})

	t.Run("unexpected status code", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte("invalid payload"))
		})

		_, err := client.CreateToken(ctx, CreateTokenParams{}, payload)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "code=400")
		assert.Contains(t, err.Error(), "invalid payload")
	})

	t.Run("malformed response json", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("not-json"))
		})

		_, err := client.CreateToken(ctx, CreateTokenParams{}, payload)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unmarshaling response body")
	})

	t.Run("invalid base url and transport error", func(t *testing.T) {
		badURLClient := New(Config{ApiURL: "://invalid"}, http.DefaultClient)
		_, err := badURLClient.CreateToken(ctx, CreateTokenParams{}, payload)
		require.Error(t, err)

		errClient := New(Config{ApiURL: "https://auth.example.com"}, &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("connection refused")
			}),
		})
		_, err = errClient.CreateToken(ctx, CreateTokenParams{}, payload)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "connection refused")
	})
}

func TestAuthApiClient_DeleteToken(t *testing.T) {
	ctx := context.Background()

	for _, status := range []int{http.StatusOK, http.StatusNoContent} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodDelete, r.Method)
				assert.Equal(t, "/v1/tokens/tok-99", r.URL.Path)
				assert.Equal(t, "req-dt", r.Header.Get("x-request-id"))
				assert.Equal(t, "Bearer secret-token", r.Header.Get("Authorization"))
				w.WriteHeader(status)
			})

			err := client.DeleteToken(ctx, DeleteTokenParams{
				RequestID: "req-dt",
				TokenID:   "tok-99",
			})
			require.NoError(t, err)
		})
	}

	t.Run("not found returns wrapped ErrTokenNotFound", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		})

		err := client.DeleteToken(ctx, DeleteTokenParams{TokenID: "tok-missing"})
		require.Error(t, err)
		assert.ErrorIs(t, err, ErrTokenNotFound)
		assert.Contains(t, err.Error(), "tok-missing")
	})

	t.Run("unexpected status code", func(t *testing.T) {
		client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("internal error"))
		})

		err := client.DeleteToken(ctx, DeleteTokenParams{TokenID: "tok-1"})
		require.Error(t, err)
		assert.NotErrorIs(t, err, ErrTokenNotFound)
		assert.Contains(t, err.Error(), "code=500")
		assert.Contains(t, err.Error(), "internal error")
	})

	t.Run("invalid base url and transport error", func(t *testing.T) {
		badURLClient := New(Config{ApiURL: "://invalid"}, http.DefaultClient)
		err := badURLClient.DeleteToken(ctx, DeleteTokenParams{TokenID: "tok-1"})
		require.Error(t, err)

		errClient := New(Config{ApiURL: "https://auth.example.com"}, &http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("reset by peer")
			}),
		})
		err = errClient.DeleteToken(ctx, DeleteTokenParams{TokenID: "tok-1"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "reset by peer")
	})
}
