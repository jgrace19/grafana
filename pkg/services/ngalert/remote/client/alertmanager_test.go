package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/grafana/pkg/infra/log"
	"github.com/grafana/grafana/pkg/infra/tracing"
	"github.com/grafana/grafana/pkg/services/ngalert/metrics"
)

func newTestAlertmanager(t *testing.T, handler http.HandlerFunc) *Alertmanager {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	endpoint, err := url.Parse(srv.URL)
	require.NoError(t, err)

	am, err := NewAlertmanager(&AlertmanagerConfig{
		TenantID: "tenant-am",
		URL:      endpoint,
		Logger:   log.NewNopLogger(),
		Timeout:  2 * time.Second,
	}, metrics.NewRemoteAlertmanagerMetrics(prometheus.NewRegistry()), tracing.InitializeTracerForTest())
	require.NoError(t, err)
	return am
}

func TestAlertmanager_NewAndGetAuthedClient(t *testing.T) {
	am := newTestAlertmanager(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	assert.NotNil(t, am.AlertmanagerAPI)
	assert.NotNil(t, am.GetAuthedClient())
}

func TestAlertmanager_IsReadyWithBackoff(t *testing.T) {
	t.Run("succeeds on 200 OK", func(t *testing.T) {
		var seenPath, seenTenant string
		am := newTestAlertmanager(t, func(w http.ResponseWriter, r *http.Request) {
			seenPath = r.URL.Path
			seenTenant = r.Header.Get(MimirTenantHeader)
			w.WriteHeader(http.StatusOK)
		})

		require.NoError(t, am.IsReadyWithBackoff(context.Background()))
		assert.Equal(t, "/alertmanager/-/ready", seenPath)
		assert.Equal(t, "tenant-am", seenTenant)
	})

	t.Run("treats 406 Not Acceptable as ready", func(t *testing.T) {
		am := newTestAlertmanager(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotAcceptable)
		})

		require.NoError(t, am.IsReadyWithBackoff(context.Background()))
	})

	t.Run("fails immediately on non-retriable 4xx status", func(t *testing.T) {
		var attempts atomic.Int32
		am := newTestAlertmanager(t, func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.WriteHeader(http.StatusForbidden)
		})

		err := am.IsReadyWithBackoff(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "non-retriable status code 403")
		assert.Equal(t, int32(1), attempts.Load())
	})

	t.Run("retries on 5xx and succeeds once ready", func(t *testing.T) {
		var attempts atomic.Int32
		am := newTestAlertmanager(t, func(w http.ResponseWriter, r *http.Request) {
			if attempts.Add(1) < 2 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
		})

		require.NoError(t, am.IsReadyWithBackoff(context.Background()))
		assert.Equal(t, int32(2), attempts.Load())
	})

	t.Run("times out when readiness never succeeds", func(t *testing.T) {
		origTimeout := ReadinessTimeout
		ReadinessTimeout = 150 * time.Millisecond
		t.Cleanup(func() { ReadinessTimeout = origTimeout })

		am := newTestAlertmanager(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		})

		err := am.IsReadyWithBackoff(context.Background())
		require.EqualError(t, err, "readiness check timed out")
	})

	t.Run("times out on transport error", func(t *testing.T) {
		origTimeout := ReadinessTimeout
		ReadinessTimeout = 150 * time.Millisecond
		t.Cleanup(func() { ReadinessTimeout = origTimeout })

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		endpoint, err := url.Parse(srv.URL)
		require.NoError(t, err)
		srv.Close() // Force immediate connection refused.

		am, err := NewAlertmanager(&AlertmanagerConfig{
			TenantID: "tenant-am",
			URL:      endpoint,
			Logger:   log.NewNopLogger(),
			Timeout:  50 * time.Millisecond,
		}, metrics.NewRemoteAlertmanagerMetrics(prometheus.NewRegistry()), tracing.InitializeTracerForTest())
		require.NoError(t, err)

		err = am.IsReadyWithBackoff(context.Background())
		require.EqualError(t, err, "readiness check timed out")
	})
}
