package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/builtin"
)

// 设置接口由真实装配接上 builtin.Service；/admin/canvas/* 的整份覆盖写接口不存在。
// 五项画布配置的覆盖写路由未注册；Agent 角色模型通过 /agent-models 单独配置。
func TestE2ESettingsCenterWiredAndAdminCanvasAbsent(t *testing.T) {
	e := newE2E(t)
	if err := builtin.Apply(e.conn); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/v1/settings/general", "/api/v1/settings/models"} {
		if resp, body := e.callJSON(t, "GET", p, ""); resp.StatusCode != 200 {
			t.Errorf("GET %s → %d %s", p, resp.StatusCode, body)
		}
	}
	for _, p := range []string{"multi-angle", "light-control", "gen-image-presets", "postprocess-config"} {
		for _, m := range []string{"GET", "PUT"} {
			resp, body := e.callJSON(t, m, "/api/v1/admin/canvas/"+p, `{"presets":[]}`)
			if resp.StatusCode != 404 && resp.StatusCode != 405 {
				t.Errorf("%s /admin/canvas/%s 不应注册：%d %s", m, p, resp.StatusCode, body)
			}
		}
	}
	// 写死的配置经真实装配也写不进去。
	before := map[string]string{}
	for _, k := range []string{"canvas_script_config", "canvas_multi_angle"} {
		var v string
		if err := e.conn.QueryRow(`SELECT value FROM settings WHERE "key" = ?`, k).Scan(&v); err != nil {
			t.Fatal(err)
		}
		before[k] = v
	}
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v1/settings/configs/canvas_multi_angle", ""},
		{"PUT", "/api/v1/settings/configs/canvas_script_config", `{"value":{"styles":[]}}`},
		{"POST", "/api/v1/settings/configs/canvas_multi_angle/restore-default", ""},
		{"PATCH", "/api/v1/settings/agent-models/1", `{"modelName":"gpt-5.5"}`},
		{"PUT", "/api/v1/settings/agent-models/1", `{"modelName":"gpt-5.5"}`},
		{"POST", "/api/v1/settings/agent-models/1/restore-default", ""},
	} {
		resp, body := e.callJSON(t, c.method, c.path, c.body)
		if resp.StatusCode != 404 && resp.StatusCode != 405 {
			t.Errorf("%s %s 应 404/405：%d %s", c.method, c.path, resp.StatusCode, body)
		}
	}
	// 角色集合接口已接上真实仓库，且可从模型中心绑定用户文本模型。
	const modelID = "e2e-agent-text"
	if _, err := e.conn.Exec(`INSERT INTO model_configs
		(type, name, model_id, base_path, request_template, enabled, user_created)
		VALUES ('text', 'E2E text', ?, '/v1/chat/completions', '{}', 1, 1)`, modelID); err != nil {
		t.Fatal(err)
	}
	type roleState struct {
		Role            string   `json:"role"`
		ModelID         *string  `json:"modelId"`
		Temperature     *float64 `json:"temperature"`
		MaxOutputTokens *int     `json:"maxOutputTokens"`
	}
	var roles struct {
		Roles []roleState `json:"roles"`
	}
	for i, method := range []string{"GET", "PUT", "GET"} {
		payload := ""
		if method == "PUT" {
			payload = `{"roles":[{"role":"planner","modelId":"` + modelID + `","temperature":0.2,"maxOutputTokens":2048}]}`
		}
		resp, body := e.callJSON(t, method, "/api/v1/settings/agent-models", payload)
		if resp.StatusCode != 200 || json.Unmarshal(body, &roles) != nil || len(roles.Roles) != 5 {
			t.Fatalf("%s /agent-models: %d %s", method, resp.StatusCode, body)
		}
		if i > 0 {
			got := roles.Roles[0]
			if got.Role != "planner" || got.ModelID == nil || *got.ModelID != modelID ||
				got.Temperature == nil || *got.Temperature != 0.2 || got.MaxOutputTokens == nil || *got.MaxOutputTokens != 2048 {
				t.Fatalf("角色配置未持久化: %+v", got)
			}
		}
	}
	for k, v := range before {
		var now string
		_ = e.conn.QueryRow(`SELECT value FROM settings WHERE "key" = ?`, k).Scan(&now)
		if now != v {
			t.Errorf("%s 被改动", k)
		}
	}
}

// 任意用户模型均可写独立上游；任何接口响应都不带 Key 明文。
func TestE2EModelUpstreamWiredAndNeverLeaksKey(t *testing.T) {
	e := newE2E(t)
	if err := builtin.Apply(e.conn); err != nil {
		t.Fatal(err)
	}
	res, err := e.conn.Exec(`INSERT INTO model_configs(type,name,model_id,base_path,request_template,user_created) VALUES('text','我的模型','my-model','/v1/chat/completions','{}',1)`)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	const key = "sk-e2e-secret-key-9876"
	path := "/api/v1/settings/models/" + itoa(id)
	resp, body := e.callJSON(t, "PATCH", path, `{"name":"我的模型","upstream":{"baseUrl":"https://own.example","apiKey":"`+key+`"}}`)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"configured":true`) {
		t.Fatalf("PATCH: %d %s", resp.StatusCode, body)
	}
	var base, k string
	if err := e.conn.QueryRow(`SELECT upstream_base_url, upstream_api_key FROM model_configs WHERE id = ?`, id).Scan(&base, &k); err != nil || base != "https://own.example" || k != key {
		t.Fatalf("独立上游未保存: %q %q %v", base, k, err)
	}
	for _, p := range []string{"/api/v1/settings/models", "/api/v1/models"} {
		resp, body := e.callJSON(t, "GET", p, "")
		if resp.StatusCode != 200 || strings.Contains(string(body), key) {
			t.Errorf("GET %s → %d，不得含 Key 明文: %s", p, resp.StatusCode, body)
		}
	}
}
