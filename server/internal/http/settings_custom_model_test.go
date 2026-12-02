package http

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

func TestCustomModelSameWireIDUsesIndependentConnections(t *testing.T) {
	e := newSCEnv(t)
	views := make([]settingsModelView, 0, 2)
	for _, id := range []string{"first", "second"} {
		base, key := "https://"+id+".example", "test-secret-"+id
		c := models.APIConnection{ID: id, Name: id, Endpoints: []models.ConnectionEndpoint{{
			BaseURL: base, CatalogPath: "/custom/models", APIKeys: []string{key},
		}}}
		if err := e.models.CreateAPIConnection(c); err != nil {
			t.Fatal(err)
		}
		code, body := e.do("POST", "/models", map[string]any{"type": "image", "name": id, "upstreamModelId": "vendor/image", "connectionId": id})
		if code != 201 || strings.Contains(body, key) {
			t.Fatalf("%d %s", code, body)
		}
		v := decodeTo[settingsModelView](t, body)
		m, err := e.models.GetByID(v.ID)
		if err != nil {
			t.Fatal(err)
		}
		gotBase, gotKey, err := models.ResolveUpstream(m, nil)
		if err != nil || gotBase != base || gotKey != key || m.WireModelID() != "vendor/image" || v.ConnectionID != id || !strings.Contains(string(v.RequestTemplate), `"model":"vendor/image"`) {
			t.Fatalf("模型 %s 未按其连接路由，err=%v", id, err)
		}
		views = append(views, v)
	}
	if views[0].ModelID == views[1].ModelID {
		t.Fatal("同名上游必须拥有不同本地标识")
	}
	path := fmt.Sprintf("/models/%d", views[0].ID)
	code, body := e.do("PATCH", path, map[string]any{"connectionId": nil, "upstreamModelId": "vendor/new-image"})
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	v := decodeTo[settingsModelView](t, body)
	if v.ConnectionID != "" || v.ModelID != views[0].ModelID || !strings.Contains(string(v.RequestTemplate), `"model":"vendor/new-image"`) {
		t.Fatalf("修改后路由不正确：%+v", v)
	}
	if err := e.models.DeleteAPIConnection("first"); err != nil {
		t.Fatal(err)
	}
	if err := e.models.DeleteAPIConnection("second"); !errors.Is(err, models.ErrConnectionInUse) {
		t.Fatalf("仍在使用的连接应保留：%v", err)
	}
}

func TestCustomVideoRequiresExplicitProtocolWithoutTemplate(t *testing.T) {
	e := newSCEnv(t)
	req := map[string]any{"type": "video", "name": "custom", "upstreamModelId": "video-demo", "basePath": "/v2/videos"}
	if code, body := e.do("POST", "/models", req); code != 400 {
		t.Fatalf("%d %s", code, body)
	}
	req["requestTemplate"] = map[string]any{"model": "video-demo", "prompt": "{{prompt}}"}
	req["pollingTemplate"] = map[string]any{"path": "/unused"}
	code, body := e.do("POST", "/models", req)
	if code != 201 {
		t.Fatalf("%d %s", code, body)
	}
	v := decodeTo[settingsModelView](t, body)
	code, body = e.do("PATCH", fmt.Sprintf("/models/%d", v.ID), map[string]any{"basePath": "/v3/videos", "pollingTemplate": nil})
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	v = decodeTo[settingsModelView](t, body)
	if v.BasePath != "/v3/videos" || string(v.PollingTemplate) != "null" {
		t.Fatalf("自定义协议未更新：%+v", v)
	}
}
