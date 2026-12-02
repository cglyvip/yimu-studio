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
func agnesGuardConnection(t *testing.T, e *scEnv, region string, keys []string) apiConnectionView {
	t.Helper()
	return decodeTo[apiConnectionView](t, agnesOK(t, e.do, "POST", "/connections/agnes", map[string]any{
		"region": region, "apiKeys": keys, "freeTrialConfirmed": true,
	}))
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

func TestAgnesGuardPresetPostCountsAllKeys(t *testing.T) {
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
			if code != 400 || !strings.Contains(body, `"field":"apiKeys"`) {
				t.Errorf("Agnes 总 Key 超过 50 必须拒绝，实际 %d %s", code, body)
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
	for _, mode := range []string{"legacy-omitted-key", "same-explicit-key", "agnes-post"} {
		t.Run(mode, func(t *testing.T) {
			e := newSCEnv(t)
			c := agnesGuardConnection(t, e, "cn", agnesGuardKeys(1))
			method, path := "PUT", "/connections/"+c.ID
			request := map[string]any{"name": c.Name, "baseURL": c.BaseURL, "freeTrialConfirmed": false}
			if mode == "same-explicit-key" {
				request["apiKey"] = agnesGuardKeys(1)[0]
			} else if mode == "agnes-post" {
				method, path = "POST", "/connections/agnes"
				request = map[string]any{"region": "cn", "freeTrialConfirmed": false}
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

func TestAgnesGuardAdoptsOrphanedModelsOnResave(t *testing.T) {
	// 解绑（或删除连接）后残留的同名模型行不应永久阻塞重新保存 Agnes 连接；
	// 其它连接仍在使用的同名行仍必须拒绝接管。
	e := newSCEnv(t)
	c := agnesGuardConnection(t, e, "international", agnesGuardKeys(1))
	// 模拟解绑：把三行免费模型全部解绑（与 UI 删除连接前的清理一致）。
	agged, err := e.models.List(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range agged {
		if m.ConnectionID == c.ID {
			m.ConnectionID = ""
			if _, err := e.models.Update(m.ID, m); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 重新保存同一地区（Key 换新并确认）应接管孤儿行而不是 400。
	if code, body := e.do("POST", "/connections/agnes", map[string]any{
		"region": "international", "apiKeys": agnesGuardKeys(1), "replaceKeys": true, "freeTrialConfirmed": true,
	}); code != 200 {
		t.Fatalf("孤儿行应被接管，返回 %d %s", code, body)
	}
	for _, id := range []string{agnesTextModelID, agnesImageModelID, agnesVideoModelID} {
		m, err := e.models.GetByModelID("agnes-international-" + id)
		if err != nil {
			t.Fatalf("免费模型 %s 应存在且绑定新连接: %v", id, err)
		}
		if m.ConnectionID == "" {
			t.Fatalf("免费模型 %s 未绑定新连接", id)
		}
	}
	// 另一连接占用的同名行必须继续拒绝，不能被抢走。
	other := agnesGuardConnection(t, e, "cn", agnesGuardKeys(1))
	for _, m := range agnesModelSpecs() {
		// 国际站的三行已归属新连接；把它们的归属改成另一连接，模拟“同名行被占用”。
		row, err := e.models.GetByModelID("agnes-international-" + m.ModelID)
		if err != nil {
			t.Fatal(err)
		}
		row.ConnectionID = other.ID
		if _, err := e.models.Update(row.ID, *row); err != nil {
			t.Fatal(err)
		}
	}
	if code, body := e.do("POST", "/connections/agnes", map[string]any{
		"region": "international", "apiKeys": agnesGuardKeys(1), "freeTrialConfirmed": true,
	}); code != 400 || !strings.Contains(body, `"field":"modelId"`) {
		t.Fatalf("被其它连接占用的同名行应拒绝接管，返回 %d %s", code, body)
	}
}
