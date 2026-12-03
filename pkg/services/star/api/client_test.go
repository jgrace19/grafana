package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"

	"github.com/grafana/authlib/types"
	"github.com/grafana/grafana/pkg/apimachinery/identity"
	"github.com/grafana/grafana/pkg/apimachinery/utils"
	contextmodel "github.com/grafana/grafana/pkg/services/contexthandler/model"
	"github.com/grafana/grafana/pkg/services/user"
	"github.com/grafana/grafana/pkg/web"
)

type stubRestConfigProvider struct {
	cfg *rest.Config
}

func (s *stubRestConfigProvider) GetDirectRestConfig(_ *contextmodel.ReqContext) *rest.Config {
	return s.cfg
}

func (s *stubRestConfigProvider) DirectlyServeHTTP(_ http.ResponseWriter, _ *http.Request) {}

func (s *stubRestConfigProvider) IsReady() bool { return true }

func newK8sReqContext(withUser bool) *contextmodel.ReqContext {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if withUser {
		usr := &identity.StaticRequester{
			Type:    types.TypeUser,
			UserID:  7,
			UserUID: "user-uid-7",
			OrgID:   1,
		}
		req = req.WithContext(identity.WithRequester(req.Context(), usr))
	}
	return &contextmodel.ReqContext{
		Context: &web.Context{Req: req},
		SignedInUser: &user.SignedInUser{
			OrgID: 1,
		},
	}
}

func newTestK8sClients(t *testing.T, handler http.HandlerFunc) *k8sClients {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return &k8sClients{
		namespacer: func(orgID int64) string { return "default" },
		configProvider: &stubRestConfigProvider{
			cfg: &rest.Config{Host: srv.URL},
		},
	}
}

func invalidRestConfigClients() *k8sClients {
	return &k8sClients{
		namespacer: func(orgID int64) string { return "default" },
		configProvider: &stubRestConfigProvider{
			cfg: &rest.Config{
				Host: "https://example.invalid",
				TLSClientConfig: rest.TLSClientConfig{
					CAData: []byte("not-a-valid-pem-cert"),
				},
			},
		},
	}
}

func TestK8sClients_GetDashboardID(t *testing.T) {
	t.Run("returns deprecated internal ID from dashboard labels", func(t *testing.T) {
		var seenPath string
		clients := newTestK8sClients(t, func(w http.ResponseWriter, r *http.Request) {
			seenPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "dashboard.grafana.app/v1",
				"kind":       "Dashboard",
				"metadata": map[string]any{
					"name":      "dash-uid-1",
					"namespace": "default",
					"labels": map[string]any{
						utils.LabelKeyDeprecatedInternalID: "42",
					},
				},
			})
		})

		id, resp := clients.GetDashboardID(newK8sReqContext(true), "dash-uid-1")
		require.Nil(t, resp)
		assert.Equal(t, int64(42), id)
		assert.Equal(t, "/apis/dashboard.grafana.app/v1/namespaces/default/dashboards/dash-uid-1", seenPath)
	})

	t.Run("returns 404 response when dashboard is not found", func(t *testing.T) {
		clients := newTestK8sClients(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
		})

		id, resp := clients.GetDashboardID(newK8sReqContext(true), "missing")
		assert.Zero(t, id)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusNotFound, resp.Status())
	})

	t.Run("returns 500 response on invalid rest config", func(t *testing.T) {
		id, resp := invalidRestConfigClients().GetDashboardID(newK8sReqContext(true), "dash-1")
		assert.Zero(t, id)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusInternalServerError, resp.Status())
	})
}

func TestK8sClients_GetStars(t *testing.T) {
	t.Run("returns dashboard star names matching group and kind", func(t *testing.T) {
		var seenPath string
		clients := newTestK8sClients(t, func(w http.ResponseWriter, r *http.Request) {
			seenPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "collections.grafana.app/v1alpha1",
				"kind":       "Stars",
				"metadata": map[string]any{
					"name":      "user-user-uid-7",
					"namespace": "default",
				},
				"spec": map[string]any{
					"resource": []any{
						map[string]any{
							"group": "other.grafana.app",
							"kind":  "Folder",
							"names": []any{"folder-1"},
						},
						map[string]any{
							"group": "dashboard.grafana.app",
							"kind":  "Dashboard",
							"names": []any{"dash-a", "dash-b"},
						},
					},
				},
			})
		})

		stars, err := clients.GetStars(newK8sReqContext(true))
		require.NoError(t, err)
		assert.Equal(t, []string{"dash-a", "dash-b"}, stars)
		assert.Equal(t, "/apis/collections.grafana.app/v1alpha1/namespaces/default/stars/user-user-uid-7", seenPath)
	})

	t.Run("returns empty slice when stars resource does not exist", func(t *testing.T) {
		clients := newTestK8sClients(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
		})

		stars, err := clients.GetStars(newK8sReqContext(true))
		require.NoError(t, err)
		assert.Empty(t, stars)
	})

	t.Run("returns error when requester is missing from context", func(t *testing.T) {
		clients := newTestK8sClients(t, func(w http.ResponseWriter, r *http.Request) {})
		_, err := clients.GetStars(newK8sReqContext(false))
		require.Error(t, err)
	})

	t.Run("returns error on invalid rest config", func(t *testing.T) {
		_, err := invalidRestConfigClients().GetStars(newK8sReqContext(true))
		require.Error(t, err)
	})
}

func TestK8sClients_AddAndRemoveStar(t *testing.T) {
	t.Run("AddStar sends PUT to expected update endpoint", func(t *testing.T) {
		var method, seenPath string
		clients := newTestK8sClients(t, func(w http.ResponseWriter, r *http.Request) {
			method = r.Method
			seenPath = r.URL.Path
			w.WriteHeader(http.StatusOK)
		})

		err := clients.AddStar(newK8sReqContext(true), "dash-9")
		require.NoError(t, err)
		assert.Equal(t, http.MethodPut, method)
		assert.Equal(t, "/apis/collections.grafana.app/v1alpha1/namespaces/default/stars/user-user-uid-7/update/dashboard.grafana.app/Dashboard/dash-9", seenPath)
	})

	t.Run("RemoveStar sends DELETE to expected update endpoint", func(t *testing.T) {
		var method, seenPath string
		clients := newTestK8sClients(t, func(w http.ResponseWriter, r *http.Request) {
			method = r.Method
			seenPath = r.URL.Path
			w.WriteHeader(http.StatusOK)
		})

		err := clients.RemoveStar(newK8sReqContext(true), "dash-9")
		require.NoError(t, err)
		assert.Equal(t, http.MethodDelete, method)
		assert.Equal(t, "/apis/collections.grafana.app/v1alpha1/namespaces/default/stars/user-user-uid-7/update/dashboard.grafana.app/Dashboard/dash-9", seenPath)
	})

	t.Run("AddStar and RemoveStar propagate HTTP errors, missing user, and invalid config", func(t *testing.T) {
		errClients := newTestK8sClients(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","message":"server error","code":500}`))
		})

		require.Error(t, errClients.AddStar(newK8sReqContext(true), "dash-1"))
		require.Error(t, errClients.RemoveStar(newK8sReqContext(true), "dash-1"))

		require.Error(t, errClients.AddStar(newK8sReqContext(false), "dash-1"))
		require.Error(t, errClients.RemoveStar(newK8sReqContext(false), "dash-1"))

		require.Error(t, invalidRestConfigClients().AddStar(newK8sReqContext(true), "dash-1"))
		require.Error(t, invalidRestConfigClients().RemoveStar(newK8sReqContext(true), "dash-1"))
	})
}
