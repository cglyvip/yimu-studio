package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// 所有 Key 都是测试夹具；这些测试仅操作临时 SQLite，不发目录或生成请求。
// 显式建立升级前遗留预设，保留安全校验覆盖；不依赖已移除的创建路由。
func agnesGuardConnection(t *testing.T, e *scEnv, region string, keys []string) apiConnectionView {
	t.Helper()
	preset, base := models.PresetAgnesCN, "https://api.agnes-ai.cn"
	if region == "international" {
		preset, base = models.PresetAgnesInternational, "https://apihub.agnes-ai.com"
	}
	c := models.APIConnection{
		ID: "fixture-" + region, Name: "历史 Agnes " + region,
		Preset: preset, FreeTrialConfirmed: true,
		Endpoints: []models.ConnectionEndpoint{{BaseURL: base, CatalogPath: "/v1/models", APIKeys: keys}},
	}
	if err := e.models.CreateAPIConnection(c); err != nil {
		t.Fatal(err)
	}
	for _, item := range agnesModelSpecs() {
		localID := item.ModelID
		if region == "international" {
			localID = "agnes-international-" + item.ModelID
		}
		if _, err := e.models.Create(models.ModelConfig{
			Type: item.Spec.Type, Name: item.Spec.Name, ModelID: localID,
			BasePath: item.Spec.BasePath, Enabled: true, UserCreated: true,
			ConnectionID: c.ID, UpstreamModelID: item.ModelID,
			RequestTemplate: json.RawMessage(item.Spec.Request),
			PollingTemplate: json.RawMessage(item.Spec.Polling), UISchema: json.RawMessage(item.Spec.UISchema),
		}); err != nil {
			t.Fatal(err)
		}
	}
	stored, err := e.models.GetAPIConnection(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	return toAPIConnectionView(stored)
}

func agnesGuardKeys(n int) []string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("fixture-agnes-guard-key-%03d", i)
	}
	return keys
}

func TestAgnesGuardCreateValidatesCompleteProtocol(t *testing.T) {
	cases := []struct {
		name, kind, wireID, field string
		protocol                  map[string]any
	}{
		{"request-model", "text", agnesTextModelID, "requestTemplate", map[string]any{
			"requestTemplate": map[string]any{"model": "paid-model", "messages": []any{}},
		}},
		{"nested-model", "text", agnesTextModelID, "requestTemplate", map[string]any{
			"requestTemplate": map[string]any{"model": agnesTextModelID, "extra_body": map[string]any{"model_name": "paid-model"}},
		}},
		{"path", "text", agnesTextModelID, "basePath", map[string]any{"basePath": "/v1/responses"}},
		{"type", "image", agnesTextModelID, "basePath", map[string]any{"basePath": "/v1/chat/completions"}},
		{"text-polling", "text", agnesTextModelID, "pollingTemplate", map[string]any{
			"pollingTemplate": map[string]any{"method": "GET", "path": "/paid-result"},
		}},
		{"video-polling", "video", agnesVideoModelID, "pollingTemplate", map[string]any{
			"basePath": "/v1/videos", "requestTemplate": map[string]any{"model": agnesVideoModelID, "prompt": "{{prompt}}"},
			"pollingTemplate": map[string]any{"method": "GET", "path": "/paid-result/{{task_id}}"},
		}},
	}
	for _, region := range []string{"cn", "international"} {
		for _, tc := range cases {
			t.Run(region+"/"+tc.name, func(t *testing.T) {
				e := newSCEnv(t)
				c := agnesGuardConnection(t, e, region, agnesGuardKeys(1))
				request := map[string]any{
					"type": tc.kind, "name": "不应创建", "modelId": "guard-create", "upstreamModelId": tc.wireID, "connectionId": c.ID,
				}
				for key, value := range tc.protocol {
					request[key] = value
				}
				code, body := e.do("POST", "/models", request)
				if code != 400 || !strings.Contains(body, fmt.Sprintf(`"field":%q`, tc.field)) {
					t.Errorf("Agnes 协议绕过应返回 %s 校验错误，实际 %d %s", tc.field, code, body)
				}
				if _, err := e.models.GetByModelID("guard-create"); !errors.Is(err, models.ErrNotFound) {
					t.Errorf("拒绝请求后不应创建模型，err=%v", err)
				}
			})
		}
	}
}

func TestAgnesGuardCreateRejectsImageEditsTemplate(t *testing.T) {
	e := newSCEnv(t)
	c := agnesGuardConnection(t, e, "cn", agnesGuardKeys(1))
	template, err := e.models.Create(models.ModelConfig{
		Type: "image", Name: "编辑模板", ModelID: "guard-image-template", BasePath: "/v1/images/generations",
		RequestTemplate:  json.RawMessage(`{"model":"guard-image-template","prompt":"{{prompt}}"}`),
		ImageRequestMode: models.ImageRequestModeOpenAIImageEdits,
	})
	if err != nil {
		t.Fatal(err)
	}
	code, body := e.do("POST", "/models", map[string]any{
		"templateId": template.ID, "name": "不应创建", "modelId": "guard-image-clone",
		"upstreamModelId": agnesImageModelID, "connectionId": c.ID,
	})
	if code != 400 || !strings.Contains(body, `"field":"basePath"`) {
		t.Fatalf("继承图像编辑模式不应绕过免费协议校验，实际 %d %s", code, body)
	}
}

func TestAgnesGuardPatchValidatesBeforeAnyWrite(t *testing.T) {
	cases := []struct {
		name, wireID, field string
		patch               map[string]any
	}{
		{"request-model", agnesTextModelID, "requestTemplate", map[string]any{"requestTemplate": map[string]any{"model": "paid-model"}}},
		{"nested-model", agnesTextModelID, "requestTemplate", map[string]any{
			"requestTemplate": map[string]any{"model": agnesTextModelID, "extra_body": map[string]any{"model": "paid-model"}},
		}},
		{"path", agnesTextModelID, "basePath", map[string]any{"basePath": "/v1/responses"}},
		{"text-polling", agnesTextModelID, "pollingTemplate", map[string]any{"pollingTemplate": map[string]any{"path": "/paid-result"}}},
		{"video-polling", agnesVideoModelID, "pollingTemplate", map[string]any{"pollingTemplate": map[string]any{"method": "GET", "path": "/paid-result/{{task_id}}"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newSCEnv(t)
			agnesGuardConnection(t, e, "cn", agnesGuardKeys(1))
			before, err := e.models.GetByModelID(tc.wireID)
			if err != nil {
				t.Fatal(err)
			}
			tc.patch["name"] = "不得部分写入"
			code, body := e.do("PATCH", fmt.Sprintf("/models/%d", before.ID), tc.patch)
			if code != 400 || !strings.Contains(body, fmt.Sprintf(`"field":%q`, tc.field)) {
				t.Errorf("非法协议应先被拒绝，实际 %d %s", code, body)
			}
			after, err := e.models.GetByID(before.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Error("非法协议请求已改变模型；必须在名称等任何字段落库前校验完整 next")
			}
		})
	}
}

func TestAgnesGuardBindingAndWireIDChangeTogether(t *testing.T) {
	e := newSCEnv(t)
	c := agnesGuardConnection(t, e, "international", agnesGuardKeys(1))
	code, body := e.do("POST", "/models", map[string]any{
		"type": "text", "name": "通用文本", "upstreamModelId": "vendor-old-text",
	})
	if code != 201 {
		t.Fatalf("创建通用模型失败：%d %s", code, body)
	}
	m := decodeTo[settingsModelView](t, body)
	code, body = e.do("PATCH", fmt.Sprintf("/models/%d", m.ID), map[string]any{
		"connectionId": c.ID, "upstreamModelId": agnesTextModelID,
	})
	if code != 200 {
		t.Fatalf("应按最终 wire ID 校验同次连接切换，实际 %d %s", code, body)
	}
	got := decodeTo[settingsModelView](t, body)
	if got.ConnectionID != c.ID || got.UpstreamModelID != agnesTextModelID || !strings.Contains(string(got.RequestTemplate), agnesTextModelID) {
		t.Fatalf("最终绑定或请求模板不正确：%+v", got)
	}
	// 解除预设后仍可使用通用连接的自定义协议。
	code, body = e.do("PATCH", fmt.Sprintf("/models/%d", m.ID), map[string]any{
		"connectionId": nil, "upstreamModelId": "vendor-next-text", "basePath": "/custom/text",
	})
	if code != 200 {
		t.Fatalf("通用协议兼容性被破坏：%d %s", code, body)
	}
}

func TestAgnesGuardConnectionUpdateCountsMergedKeys(t *testing.T) {
	for _, mode := range []string{"append", "keep-other-endpoint"} {
		t.Run(mode, func(t *testing.T) {
			e := newSCEnv(t)
			endpoints := []map[string]any{{"baseURL": "http://localhost:23333", "apiKeys": agnesGuardKeys(50)}}
			patch := []map[string]any{{"baseURL": "http://localhost:23333", "appendKeys": []string{"fixture-agnes-guard-new-key"}}}
			if mode == "keep-other-endpoint" {
				endpoints = []map[string]any{
					{"baseURL": "http://localhost:23333", "apiKeys": agnesGuardKeys(25)},
					{"baseURL": "http://localhost:23334", "apiKeys": agnesGuardKeys(25)},
				}
				patch = []map[string]any{
					{"baseURL": "http://localhost:23333"},
					{"baseURL": "http://localhost:23334", "apiKeys": agnesGuardKeys(26)},
				}
			}
			code, body := e.do("POST", "/connections", map[string]any{"name": "Pool", "endpoints": endpoints})
			if code != 201 {
				t.Fatalf("创建 50 个 Key 的连接失败：%d %s", code, body)
			}
			c := decodeTo[apiConnectionView](t, body)
			before, err := e.models.GetAPIConnection(c.ID)
			if err != nil {
				t.Fatal(err)
			}
			code, body = e.do("PUT", "/connections/"+c.ID, map[string]any{"name": "不应改名", "endpoints": patch})
			if code != 400 || !strings.Contains(body, `"field":"apiKeys"`) {
				t.Errorf("合并旧 Key 后超过 50 必须拒绝，实际 %d %s", code, body)
			}
			after, err := e.models.GetAPIConnection(c.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Error("超限请求不应写入连接")
			}
		})
	}
}

func TestAgnesGuardRemovedPresetPostCannotWriteKeys(t *testing.T) {
	for _, mode := range []string{"create", "append", "replace"} {
		t.Run(mode, func(t *testing.T) {
			e := newSCEnv(t)
			request := map[string]any{"region": "cn", "apiKeys": agnesGuardKeys(51), "freeTrialConfirmed": true}
			var before models.APIConnection
			if mode != "create" {
				c := agnesGuardConnection(t, e, "cn", agnesGuardKeys(50))
				var err error
				before, err = e.models.GetAPIConnection(c.ID)
				if err != nil {
					t.Fatal(err)
				}
				if mode == "append" {
					request["apiKeys"] = []string{"fixture-agnes-guard-new-key"}
				} else {
					request["replaceKeys"] = true
				}
			}
			code, body := e.do("POST", "/connections/agnes", request)
			if code != 404 && code != 405 {
				t.Errorf("已移除的预设POST必须拒绝创建/追加/替换，实际 %d %s", code, body)
			}
			if mode == "create" {
				connections, err := e.models.ListAPIConnections()
				if err != nil || len(connections) != 0 {
					t.Errorf("超限请求不应创建连接，数量 %d，err=%v", len(connections), err)
				}
			} else {
				after, err := e.models.GetAPIConnection(before.ID)
				if err != nil || !reflect.DeepEqual(before, after) {
					t.Errorf("超限请求不应改变连接，err=%v", err)
				}
			}
		})
	}
}

func TestAgnesGuardPresetEndpointAndCatalogStayRegional(t *testing.T) {
	for _, region := range []string{"cn", "international"} {
		for _, change := range []string{"region", "host", "catalog", "extra-endpoint"} {
			t.Run(region+"/"+change, func(t *testing.T) {
				e := newSCEnv(t)
				c := agnesGuardConnection(t, e, region, agnesGuardKeys(1))
				before, err := e.models.GetAPIConnection(c.ID)
				if err != nil {
					t.Fatal(err)
				}
				ep := map[string]any{"baseURL": c.BaseURL, "catalogPath": c.CatalogPath, "apiKeys": agnesGuardKeys(1)}
				endpoints := []map[string]any{ep}
				switch change {
				case "region":
					ep["baseURL"] = "https://apihub.agnes-ai.com"
					if region == "international" {
						ep["baseURL"] = "https://api.agnes-ai.cn"
					}
				case "host":
					ep["baseURL"] = "https://fixture.example"
				case "catalog":
					ep["catalogPath"] = "/custom/models"
				case "extra-endpoint":
					endpoints = append(endpoints, map[string]any{"baseURL": "https://fixture.example", "apiKeys": agnesGuardKeys(1)})
				}
				code, body := e.do("PUT", "/connections/"+c.ID, map[string]any{
					"name": "不应改名", "endpoints": endpoints, "freeTrialConfirmed": true,
				})
				if code != 400 {
					t.Errorf("预设地区地址和目录不可修改，实际 %d %s", code, body)
				}
				after, err := e.models.GetAPIConnection(c.ID)
				if err != nil || !reflect.DeepEqual(before, after) {
					t.Errorf("非法预设更新不应落库，err=%v", err)
				}
			})
		}
	}
}

func TestAgnesGuardConfirmationCanBeRevoked(t *testing.T) {
	for _, mode := range []string{"legacy-omitted-key", "same-explicit-key"} {
		t.Run(mode, func(t *testing.T) {
			e := newSCEnv(t)
			c := agnesGuardConnection(t, e, "cn", agnesGuardKeys(1))
			method, path := "PUT", "/connections/"+c.ID
			request := map[string]any{"name": c.Name, "baseURL": c.BaseURL, "freeTrialConfirmed": false}
			if mode == "same-explicit-key" {
				request["apiKey"] = agnesGuardKeys(1)[0]
			}
			code, body := e.do(method, path, request)
			if code != 200 {
				t.Fatalf("撤销确认请求失败：%d %s", code, body)
			}
			if got := decodeTo[apiConnectionView](t, body); got.FreeTrialConfirmed {
				t.Error("显式 false 必须撤销旧确认，不能与旧值做 OR")
			}
			m, err := e.models.GetByModelID(agnesTextModelID)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := models.ResolveUpstream(m, nil); !errors.Is(err, models.ErrConnectionFreeTrialUnconfirmed) {
				t.Errorf("撤销后必须拒绝解析免费连接，err=%v", err)
			}
		})
	}
}

func TestAgnesGuardLegacyOmissionAndFiftyKeyBoundary(t *testing.T) {
	e := newSCEnv(t)
	c := agnesGuardConnection(t, e, "cn", agnesGuardKeys(49))
	code, body := e.do("PUT", "/connections/"+c.ID, map[string]any{"name": "保留确认", "baseURL": c.BaseURL})
	if code != 200 || !decodeTo[apiConnectionView](t, body).FreeTrialConfirmed {
		t.Fatalf("旧 API 省略确认且不换 Key 时应保留旧值：%d %s", code, body)
	}
	code, body = e.do("PUT", "/connections/"+c.ID, map[string]any{
		"name": c.Name, "endpoints": []map[string]any{{
			"baseURL": c.BaseURL, "appendKeys": []string{agnesGuardKeys(49)[0], "fixture-agnes-guard-last-key"},
		}},
	})
	if code != 200 {
		t.Fatalf("去重后恰好 50 个 Key 应允许：%d %s", code, body)
	}
	got := decodeTo[apiConnectionView](t, body)
	if len(got.Endpoints[0].APIKeysMasked) != 50 || got.FreeTrialConfirmed {
		t.Fatal("Key 数应为 50；换 Key 未显式确认时应撤销旧确认")
	}
}

func TestAgnesGuardRemovedPresetRouteDoesNotAdoptOrRebindModels(t *testing.T) {
	for _, mode := range []string{"orphaned", "occupied"} {
		t.Run(mode, func(t *testing.T) {
			e := newSCEnv(t)
			c := agnesGuardConnection(t, e, "international", agnesGuardKeys(1))
			targetConnectionID := ""
			if mode == "occupied" {
				targetConnectionID = agnesGuardConnection(t, e, "cn", agnesGuardKeys(1)).ID
			}
			rows, err := e.models.List(false)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range rows {
				if m.ConnectionID == c.ID {
					m.ConnectionID = targetConnectionID
					if _, err := e.models.Update(m.ID, m); err != nil {
						t.Fatal(err)
					}
				}
			}
			beforeModels, err := e.models.List(false)
			if err != nil {
				t.Fatal(err)
			}
			beforeConnections, err := e.models.ListAPIConnections()
			if err != nil {
				t.Fatal(err)
			}
			code, body := e.do("POST", "/connections/agnes", map[string]any{
				"region": "international", "apiKeys": []string{"fixture-removed-replacement-key"}, "replaceKeys": true, "freeTrialConfirmed": true,
			})
			if code != 404 && code != 405 {
				t.Fatalf("已移除的预设路由必须拒绝重新绑定：%d %s", code, body)
			}
			afterModels, err := e.models.List(false)
			if err != nil || !reflect.DeepEqual(beforeModels, afterModels) {
				t.Fatalf("旧路由不能接管孤儿行或其它连接的模型：err=%v", err)
			}
			afterConnections, err := e.models.ListAPIConnections()
			if err != nil || !reflect.DeepEqual(beforeConnections, afterConnections) {
				t.Fatalf("旧路由不能修改任何连接或凭据：err=%v", err)
			}
		})
	}
}
