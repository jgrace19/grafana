package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contextmodel "github.com/grafana/grafana/pkg/services/contexthandler/model"
	"github.com/grafana/grafana/pkg/setting"
	"github.com/grafana/grafana/pkg/web"
)

func newReqContext(method, target string, params map[string]string) *contextmodel.ReqContext {
	req := httptest.NewRequest(method, target, nil)
	if len(params) > 0 {
		req = web.SetURLParams(req, params)
	}
	return &contextmodel.ReqContext{
		Context: &web.Context{
			Req: req,
		},
	}
}

func TestProvideApi(t *testing.T) {
	cfg := setting.NewCfg()
	a := ProvideApi(cfg, nil, nil, &stubRestConfigProvider{})
	require.NotNil(t, a)
	require.NotNil(t, a.client)
}

func TestAPI_GetStars(t *testing.T) {
	t.Run("returns starred dashboard UIDs", func(t *testing.T) {
		mockClient := NewMockK8sClients(t)
		reqCtx := newReqContext(http.MethodGet, "/api/user/stars", nil)
		mockClient.EXPECT().GetStars(reqCtx).Return([]string{"dash-1", "dash-2"}, nil).Once()

		a := &API{client: mockClient}
		resp := a.GetStars(reqCtx)
		require.Equal(t, http.StatusOK, resp.Status())

		var got []string
		require.NoError(t, json.Unmarshal(resp.Body(), &got))
		assert.Equal(t, []string{"dash-1", "dash-2"}, got)
	})

	t.Run("returns 200 OK even when client returns an error", func(t *testing.T) {
		mockClient := NewMockK8sClients(t)
		reqCtx := newReqContext(http.MethodGet, "/api/user/stars", nil)
		mockClient.EXPECT().GetStars(reqCtx).Return(nil, errors.New("backend unavailable")).Once()

		a := &API{client: mockClient}
		resp := a.GetStars(reqCtx)
		require.Equal(t, http.StatusOK, resp.Status())
	})
}

func TestAPI_StarDashboardByUID(t *testing.T) {
	t.Run("returns 400 when UID is empty", func(t *testing.T) {
		mockClient := NewMockK8sClients(t)
		reqCtx := newReqContext(http.MethodPost, "/api/user/stars/dashboard/uid/", nil)

		a := &API{client: mockClient}
		resp := a.StarDashboardByUID(reqCtx)
		assert.Equal(t, http.StatusBadRequest, resp.Status())
		mockClient.AssertNotCalled(t, "AddStar")
	})

	t.Run("stars dashboard by UID", func(t *testing.T) {
		mockClient := NewMockK8sClients(t)
		reqCtx := newReqContext(http.MethodPost, "/api/user/stars/dashboard/uid/dash-1", map[string]string{":uid": "dash-1"})
		mockClient.EXPECT().AddStar(reqCtx, "dash-1").Return(nil).Once()

		a := &API{client: mockClient}
		resp := a.StarDashboardByUID(reqCtx)
		assert.Equal(t, http.StatusOK, resp.Status())
		assert.Contains(t, string(resp.Body()), "Dashboard starred!")
	})

	t.Run("returns 500 when AddStar fails", func(t *testing.T) {
		mockClient := NewMockK8sClients(t)
		reqCtx := newReqContext(http.MethodPost, "/api/user/stars/dashboard/uid/dash-1", map[string]string{":uid": "dash-1"})
		mockClient.EXPECT().AddStar(reqCtx, "dash-1").Return(errors.New("boom")).Once()

		a := &API{client: mockClient}
		resp := a.StarDashboardByUID(reqCtx)
		assert.Equal(t, http.StatusInternalServerError, resp.Status())
	})
}

func TestAPI_UnstarDashboardByUID(t *testing.T) {
	t.Run("returns 400 when UID is empty", func(t *testing.T) {
		mockClient := NewMockK8sClients(t)
		reqCtx := newReqContext(http.MethodDelete, "/api/user/stars/dashboard/uid/", nil)

		a := &API{client: mockClient}
		resp := a.UnstarDashboardByUID(reqCtx)
		assert.Equal(t, http.StatusBadRequest, resp.Status())
		mockClient.AssertNotCalled(t, "RemoveStar")
	})

	t.Run("unstars dashboard by UID", func(t *testing.T) {
		mockClient := NewMockK8sClients(t)
		reqCtx := newReqContext(http.MethodDelete, "/api/user/stars/dashboard/uid/dash-1", map[string]string{":uid": "dash-1"})
		mockClient.EXPECT().RemoveStar(reqCtx, "dash-1").Return(nil).Once()

		a := &API{client: mockClient}
		resp := a.UnstarDashboardByUID(reqCtx)
		assert.Equal(t, http.StatusOK, resp.Status())
		assert.Contains(t, string(resp.Body()), "Dashboard unstarred")
	})

	t.Run("returns 500 when RemoveStar fails", func(t *testing.T) {
		mockClient := NewMockK8sClients(t)
		reqCtx := newReqContext(http.MethodDelete, "/api/user/stars/dashboard/uid/dash-1", map[string]string{":uid": "dash-1"})
		mockClient.EXPECT().RemoveStar(reqCtx, "dash-1").Return(errors.New("boom")).Once()

		a := &API{client: mockClient}
		resp := a.UnstarDashboardByUID(reqCtx)
		assert.Equal(t, http.StatusInternalServerError, resp.Status())
	})
}
