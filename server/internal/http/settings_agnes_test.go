package http

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/builtin"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

func TestAgnesPresetRouteRemovedWithoutCreatingDefaults(t *testing.T) {
	e := newSCEnv(t)
	before, err := e.models.List(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, region := range []string{"cn", "international", "mars"} {
		code, body := e.do("POST", "/connections/agnes", map[string]any{
			"region": region, "apiKeys": []string{"fixture-removed-agnes-key"}, "freeTrialConfirmed": true,
		})
		if code != 404 && code != 405 {
			t.Fatalf("已移除的预设路由应返回404/405，实际 %d %s", code, body)
		}
	}
	connections, err := e.models.ListAPIConnections()
	if err != nil || len(connections) != 0 {
		t.Fatalf("旧路由不应创建连接：数量=%d err=%v", len(connections), err)
	}
	after, err := e.models.List(false)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("旧路由不应导入或修改模型：err=%v", err)
	}
}

func TestAgnesLegacyRegionsRemainSeparateAndBecomeEditable(t *testing.T) {
	e := newSCEnv(t)
	cn := agnesGuardConnection(t, e, "cn", []string{"fixture-cn-legacy-key"})
	intl := agnesGuardConnection(t, e, "international", []string{"fixture-intl-legacy-key"})
	before := make(map[string]models.APIConnection)
	for _, c := range []apiConnectionView{cn, intl} {
		stored, err := e.models.GetAPIConnection(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		before[c.ID] = stored
	}
	for i := 0; i < 2; i++ {
		if err := builtin.InitializeOpenConfiguration(e.models.DB()); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []apiConnectionView{cn, intl} {
		got, err := e.models.GetAPIConnection(c.ID)
		want := before[c.ID]
		want.Preset = ""
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("升级应仅移除预设标记，保留各地区数据：err=%v", err)
		}
	}
	code, body := e.do("PUT", "/connections/"+cn.ID, map[string]any{
		"name": "用户自定义连接", "baseURL": "https://fixture.example", "apiKey": "fixture-replacement-key", "catalogPath": "/custom/models",
	})
	if code != 200 || strings.Contains(body, "fixture-replacement-key") {
		t.Fatalf("解锁后应允许通用编辑且不泄漏Key：%d %s", code, body)
	}
	code, body = e.do("POST", "/models", map[string]any{
		"type": "text", "name": "用户自定义模型", "modelId": "user-configured-text", "upstreamModelId": "custom-text", "connectionId": cn.ID,
	})
	if code != 201 {
		t.Fatalf("解锁连接应允许用户自定义模型：%d %s", code, body)
	}
}

func TestAgnesLegacyUnconfirmedFreeTrialIsRefused(t *testing.T) {
	e := newSCEnv(t)
	c := agnesGuardConnection(t, e, "cn", []string{"fixture-cn-confirmation-key"})
	stored, err := e.models.GetAPIConnection(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.FreeTrialConfirmed = false
	if err := e.models.UpdateAPIConnection(stored); err != nil {
		t.Fatal(err)
	}
	m, err := e.models.GetByModelID(agnesTextModelID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := models.ResolveUpstream(m, nil); !errors.Is(err, models.ErrConnectionFreeTrialUnconfirmed) {
		t.Fatalf("历史未确认免费连接不应放行：%v", err)
	}
	code, body := e.do("PUT", "/connections/"+c.ID, map[string]any{
		"name": c.Name, "baseURL": c.BaseURL, "catalogPath": c.CatalogPath, "freeTrialConfirmed": true,
	})
	if code != 200 || strings.Contains(body, "fixture-cn-confirmation-key") {
		t.Fatalf("确认历史连接不应泄漏Key：%d %s", code, body)
	}
	m, err = e.models.GetByModelID(agnesTextModelID)
	if err != nil {
		t.Fatal(err)
	}
	base, key, err := models.ResolveUpstream(m, nil)
	if err != nil || base != c.BaseURL || key != "fixture-cn-confirmation-key" {
		t.Fatalf("确认后应能解析到历史连接，err=%v", err)
	}
}

func TestAgnesLegacyPresetOnlyBindsFreeModels(t *testing.T) {
	e := newSCEnv(t)
	c := agnesGuardConnection(t, e, "cn", []string{"fixture-cn-binding-key"})
	code, body := e.do("POST", "/models", map[string]any{
		"type": "image", "name": "别的模型", "upstreamModelId": "gpt-image-2", "connectionId": c.ID,
	})
	if code != 400 || !strings.Contains(body, `"field":"connectionId"`) {
		t.Fatalf("历史预设连接不应绑定其它模型，返回 %d %s", code, body)
	}
	code, body = e.do("POST", "/models", map[string]any{
		"type": "text", "name": "Agnes 备用", "upstreamModelId": "agnes-3.0-flash", "connectionId": c.ID,
	})
	if code != 201 {
		t.Fatalf("免费模型应允许绑定历史预设连接，返回 %d %s", code, body)
	}
}

func TestGeneralSettingsPublishesAgnesPricingURLs(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("GET", "/general", nil)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	view := decodeTo[generalSettingsView](t, body)
	for _, region := range []string{"cn", "international"} {
		if !strings.HasPrefix(view.AgnesPricingURL[region], "https://") {
			t.Fatalf("%s 价格页地址缺失: %+v", region, view.AgnesPricingURL)
		}
	}
}
