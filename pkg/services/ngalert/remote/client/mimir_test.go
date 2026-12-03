package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	amconfig "github.com/prometheus/alertmanager/config"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alerting/definition"
	alertingmodels "github.com/grafana/alerting/models"
	alertingNotify "github.com/grafana/alerting/notify"

	"github.com/grafana/grafana/pkg/infra/log"
	"github.com/grafana/grafana/pkg/infra/tracing"
	"github.com/grafana/grafana/pkg/services/ngalert/metrics"
)

func newTestMimir(t *testing.T, pathPrefix string, handler http.HandlerFunc) *Mimir {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	endpoint, err := url.Parse(srv.URL + pathPrefix)
	require.NoError(t, err)

	mc, err := New(&Config{
		URL:      endpoint,
		TenantID: "tenant-1",
		Logger:   log.NewNopLogger(),
		Timeout:  5 * time.Second,
	}, metrics.NewRemoteAlertmanagerMetrics(prometheus.NewRegistry()), tracing.InitializeTracerForTest())
	require.NoError(t, err)
	return mc
}

func TestErrorResponse_Error(t *testing.T) {
	assert.Equal(t, "primary error", (&errorResponse{Error1: "primary error", Error2: "secondary error"}).Error())
	assert.Equal(t, "secondary error", (&errorResponse{Error2: "secondary error"}).Error())
	assert.Empty(t, (&errorResponse{}).Error())
}

func TestGrafanaAlertmanagerConfig_MarshalJSON_PreservesSecrets(t *testing.T) {
	cfg := &GrafanaAlertmanagerConfig{
		AlertmanagerConfig: definition.PostableApiAlertingConfig{
			Config: definition.Config{
				Global: &amconfig.GlobalConfig{
					SMTPAuthPassword: amconfig.Secret("super-secret-password"),
				},
			},
		},
	}

	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "super-secret-password")
	assert.NotContains(t, string(raw), "<secret>")
}

func TestMimir_StateEndpoints(t *testing.T) {
	ctx := context.Background()

	t.Run("GetFullState and GetGrafanaAlertmanagerState", func(t *testing.T) {
		var seenPaths []string
		mc := newTestMimir(t, "/mimir", func(w http.ResponseWriter, r *http.Request) {
			seenPaths = append(seenPaths, r.URL.Path)
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "tenant-1", r.Header.Get(MimirTenantHeader))
			assert.Equal(t, "application/json", r.Header.Get("Accept"))

			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			_, _ = w.Write([]byte(`{"status":"success","data":{"state":"encoded-state"}}`))
		})

		fullState, err := mc.GetFullState(ctx)
		require.NoError(t, err)
		assert.Equal(t, &UserState{State: "encoded-state"}, fullState)

		amState, err := mc.GetGrafanaAlertmanagerState(ctx)
		require.NoError(t, err)
		assert.Equal(t, &UserState{State: "encoded-state"}, amState)

		assert.Equal(t, []string{"/mimir/api/v1/grafana/full_state", "/mimir/api/v1/grafana/state"}, seenPaths)
	})

	t.Run("getState returns error on non-success status", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"error","data":{"state":""}}`))
		})

		_, err := mc.GetGrafanaAlertmanagerState(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "non-success `status`")
	})

	t.Run("CreateGrafanaAlertmanagerState", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, grafanaAlertmanagerStatePath, r.URL.Path)

			var got UserState
			require.NoError(t, json.NewDecoder(r.Body).Decode(&got))
			assert.Equal(t, "state-payload", got.State)

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success"}`))
		})

		require.NoError(t, mc.CreateGrafanaAlertmanagerState(ctx, "state-payload"))
	})

	t.Run("DeleteGrafanaAlertmanagerState", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodDelete, r.Method)
			assert.Equal(t, grafanaAlertmanagerStatePath, r.URL.Path)

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success"}`))
		})

		require.NoError(t, mc.DeleteGrafanaAlertmanagerState(ctx))
	})
}

func TestMimir_ConfigAndReceiversEndpoints(t *testing.T) {
	ctx := context.Background()

	t.Run("GetGrafanaAlertmanagerConfig success and non-success", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, grafanaAlertmanagerConfigPath, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"configuration_hash":"abc123","created":1700000000,"default":true,"promoted":true,"external_url":"https://grafana.example.com"}}`))
		})

		cfg, err := mc.GetGrafanaAlertmanagerConfig(ctx)
		require.NoError(t, err)
		assert.Equal(t, "abc123", cfg.Hash)
		assert.Equal(t, int64(1700000000), cfg.CreatedAt)
		assert.True(t, cfg.Default)
		assert.True(t, cfg.Promoted)
		assert.Equal(t, "https://grafana.example.com", cfg.ExternalURL)

		mcErr := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"failed"}`))
		})
		_, err = mcErr.GetGrafanaAlertmanagerConfig(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "non-success `status`")
	})

	t.Run("CreateGrafanaAlertmanagerConfig sends unmasked secrets", func(t *testing.T) {
		var bodyBytes []byte
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, grafanaAlertmanagerConfigPath, r.URL.Path)
			var err error
			bodyBytes, err = io.ReadAll(r.Body)
			require.NoError(t, err)

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success"}`))
		})

		err := mc.CreateGrafanaAlertmanagerConfig(ctx, &UserGrafanaConfig{
			Hash: "h1",
			GrafanaAlertmanagerConfig: GrafanaAlertmanagerConfig{
				AlertmanagerConfig: definition.PostableApiAlertingConfig{
					Config: definition.Config{
						Global: &amconfig.GlobalConfig{
							SMTPAuthPassword: amconfig.Secret("keep-my-secret"),
						},
					},
				},
			},
		})
		require.NoError(t, err)
		assert.Contains(t, string(bodyBytes), "keep-my-secret")
	})

	t.Run("DeleteGrafanaAlertmanagerConfig", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodDelete, r.Method)
			assert.Equal(t, grafanaAlertmanagerConfigPath, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success"}`))
		})

		require.NoError(t, mc.DeleteGrafanaAlertmanagerConfig(ctx))
	})

	t.Run("GetReceivers", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, grafanaAlertmanagerReceiversPath, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"name":"email-default","active":true}]`))
		})

		receivers, err := mc.GetReceivers(ctx)
		require.NoError(t, err)
		require.Len(t, receivers, 1)
		assert.Equal(t, alertingmodels.ReceiverStatus{Name: "email-default", Active: true}, receivers[0])
	})
}

func TestMimir_GetLimits(t *testing.T) {
	ctx := context.Background()

	t.Run("success", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, alertmanagerLimitsPath, r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","data":{"silences":{"max_silences_count":500,"max_silence_size_bytes":4096},"templates":{"max_templates_count":100,"max_template_size_bytes":65536}}}`))
		})

		limits, err := mc.GetLimits(ctx)
		require.NoError(t, err)
		assert.Equal(t, &TenantLimits{
			Silences:  &SilenceLimits{MaxSilencesCount: 500, MaxSilenceSizeBytes: 4096},
			Templates: &TemplateLimits{MaxTemplatesCount: 100, MaxTemplateSizeBytes: 65536},
		}, limits)
	})

	t.Run("non-success status", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"error"}`))
		})

		_, err := mc.GetLimits(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "non-success `status`")
	})
}

func TestMimir_TestReceiversAndTestTemplate(t *testing.T) {
	ctx := context.Background()

	t.Run("TestReceivers success and error", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/api/v1/grafana/receivers/test", r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"receivers":[{"name":"r1","grafana_managed_receiver_configs":[{"name":"c1","uid":"u1","status":"ok"}]}]}`))
		})

		res, status, err := mc.TestReceivers(ctx, alertingNotify.TestReceiversConfigBodyParams{})
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, status)
		require.NotNil(t, res)
		require.Len(t, res.Receivers, 1)
		assert.Equal(t, "r1", res.Receivers[0].Name)

		mcErr := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"status":"error","error":"invalid receiver"}`))
		})
		res, status, err = mcErr.TestReceivers(ctx, alertingNotify.TestReceiversConfigBodyParams{})
		require.Error(t, err)
		assert.Nil(t, res)
		assert.Zero(t, status)
	})

	t.Run("TestTemplate success and error", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/api/v1/grafana/templates/test", r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"name":"tmpl","text":"hello"}]}`))
		})

		res, err := mc.TestTemplate(ctx, alertingNotify.TestTemplatesConfigBodyParams{
			Name:     "tmpl",
			Template: "hello",
		})
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Len(t, res.Results, 1)
		assert.Equal(t, "hello", res.Results[0].Text)

		mcErr := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"status":"error","Error":"bad template syntax"}`))
		})
		res, err = mcErr.TestTemplate(ctx, alertingNotify.TestTemplatesConfigBodyParams{})
		require.Error(t, err)
		assert.Nil(t, res)
		assert.Contains(t, err.Error(), "bad template syntax")
	})
}

func TestMimir_DoAndDoOKErrorPaths(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects non-JSON content-type", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream error"))
		})

		_, err := mc.GetLimits(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Response content-type is not application/json")
	})

	t.Run("nil out returns response directly", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		})

		resp, err := mc.do(ctx, "/api/v1/ping", http.MethodGet, nil, nil)
		require.NoError(t, err)
		require.NotNil(t, resp)
		require.NoError(t, resp.Body.Close())
		assert.Equal(t, http.StatusOK, resp.StatusCode)
	})

	t.Run("non-2xx with malformed JSON returns decode error", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("{invalid"))
		})

		_, err := mc.GetLimits(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Failed to decode non-2xx JSON response")
	})

	t.Run("2xx with malformed JSON returns decode error", func(t *testing.T) {
		mc := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{invalid"))
		})

		_, err := mc.GetLimits(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Failed to decode 2xx JSON response")
	})

	t.Run("doOK handles status error and unknown status", func(t *testing.T) {
		mcErrStatus := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"error"}`))
		})
		err := mcErrStatus.DeleteGrafanaAlertmanagerState(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "request body reflected an error")

		mcUnknownStatus := newTestMimir(t, "", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"pending"}`))
		})
		err = mcUnknownStatus.DeleteGrafanaAlertmanagerState(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown status")
	})

	t.Run("invalid path and transport error", func(t *testing.T) {
		endpoint, err := url.Parse("https://mimir.example.com")
		require.NoError(t, err)
		mc := &Mimir{
			endpoint: endpoint,
			logger:   log.NewNopLogger(),
			client: &http.Client{
				Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
					return nil, errors.New("connection reset")
				}),
			},
		}

		resp, err := mc.do(ctx, "://bad-path", http.MethodGet, nil, nil)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		require.Error(t, err)

		_, err = mc.GetLimits(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "Unable to fulfill request to the Mimir API")
		assert.Contains(t, err.Error(), "connection reset")
	})
}
