package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/agent"
)

type modelViewResp struct {
	ID              int64          `json:"id"`
	ModelID         string         `json:"modelId"`
	Name            string         `json:"name"`
	Enabled         bool           `json:"enabled"`
	RequestTemplate map[string]any `json:"requestTemplate"`
	ModifiedFields  []string       `json:"modifiedFields"`
	References      []string       `json:"references"`
}

func TestCreateUserModelFromTemplate(t *testing.T) {
	e := newSCEnv(t)
	template, err := e.models.GetByID(e.ids["gpt-image-2"])
	if err != nil {
		t.Fatal(err)
	}
	template.Enabled, template.Hidden = false, true
	if _, err := e.models.Update(template.ID, *template); err != nil {
		t.Fatal(err)
	}
	if err := e.models.SetUpstream(template.ID, "https://template.example", "template-secret"); err != nil {
		t.Fatal(err)
	}
	code, body := e.do("POST", "/models", map[string]any{
		"templateId": e.ids["gpt-image-2"], "name": " 自定义图片 ", "modelId": "custom-image",
	})
	if code != 201 {
		t.Fatalf("%d %s", code, body)
	}
	v := decodeTo[settingsModelView](t, body)
	if v.Source != "user" || v.Name != "自定义图片" || v.ModelID != "custom-image" {
		t.Fatalf("创建结果错误: %+v", v)
	}
	m, err := e.models.GetByID(v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !m.UserCreated || !m.Enabled || m.Hidden || string(m.RequestTemplate) != `{"model":"custom-image"}` || m.UpstreamBaseURL != "" || m.UpstreamAPIKey != "" || len(m.BillingConfigRaw) != 0 || m.AdminNote != "" {
		t.Fatalf("用户模型不应继承密钥、计费和管理备注: %+v", m)
	}
	if code, body := e.do("POST", fmt.Sprintf("/models/%d/restore-default", v.ID), nil); code != 400 {
		t.Fatalf("恢复用户模型应被拒绝: %d %s", code, body)
	}
	if code, body := e.do("POST", "/models", map[string]any{
		"templateId": e.ids["gpt-image-2"], "name": "重复", "modelId": "custom-image",
	}); code != 400 {
		t.Fatalf("重复标识应被拒绝: %d %s", code, body)
	}
}

func TestCreateUserModelCreatesPublishedGenericAgentToolAndDeleteCascades(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("POST", "/models", map[string]any{"templateId": e.ids["gpt-image-2"], "name": "动态视频", "type": "image", "modelId": "generic-image"})
	if code != 201 {
		t.Fatalf("create: %d %s", code, body)
	}
	m := decodeTo[settingsModelView](t, body)
	rows, err := e.tools.List()
	if err != nil {
		t.Fatal(err)
	}
	var found *agent.AgentToolRow
	for i := range rows {
		if rows[i].SourceModelID == m.ID {
			found = &rows[i]
		}
	}
	if found == nil || !found.IsPublished || found.ToolName != fmt.Sprintf("generate_image_model_%d", m.ID) {
		t.Fatalf("generic published tool missing: %+v", found)
	}
	var schema map[string]agent.ParameterSpec
	if err := json.Unmarshal(found.ParamsSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if !schema["prompt"].Required || schema["input"].Type != "array" {
		t.Fatalf("unsafe/incorrect generic schema: %+v", schema)
	}
	if code, body := e.do("DELETE", fmt.Sprintf("/models/%d", m.ID), nil); code != 204 {
		t.Fatalf("delete after owned tool: %d %s", code, body)
	}
	if _, err := e.tools.Get(found.ID); err == nil {
		t.Fatal("model delete should cascade tool delete")
	}
}

func TestCloneRequestTemplateOnlyReplacesModelFields(t *testing.T) {
	raw, err := cloneRequestTemplate([]byte(`{"body":{"model":"old","prompt":"old"},"count":9007199254740993}`), "old", "new")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"body":{"model":"new","prompt":"old"},"count":9007199254740993}` {
		t.Fatalf("不应修改提示词或损失数字精度: %s", raw)
	}
	for _, template := range []string{`{}`, `{"model":"different"}`, `{"model":"old","body":{"model":"different"}}`, `{"model":123}`} {
		if _, err := cloneRequestTemplate([]byte(template), "old", "new"); err == nil {
			t.Fatalf("应拒绝无法可靠替换的模板: %s", template)
		}
	}
}

func TestCreateUserModelRejectsUnsafeTemplatesAndFields(t *testing.T) {
	e := newSCEnv(t)
	for _, body := range []any{
		map[string]any{"templateId": e.ids["old-text"], "name": "模型", "modelId": "custom-text"},
		map[string]any{"templateId": e.ids["gpt-image-2"], "name": "模型", "modelId": "bad id"},
		map[string]any{"templateId": e.ids["gpt-image-2"], "name": "模型", "modelId": "custom-image", "userCreated": false},
	} {
		if code, resp := e.do("POST", "/models", body); code != 400 {
			t.Errorf("应拒绝非法创建: %d %s", code, resp)
		}
	}
}

func TestModelsListHidesBillingAndShowsReferences(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("GET", "/models", nil)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	for _, banned := range []string{"billingConfig", "priceNote", "adminNote", "10积分", "内部备注"} {
		if strings.Contains(body, banned) {
			t.Errorf("响应不应包含 %q", banned)
		}
	}
	list := decodeTo[struct{ Data []modelViewResp }](t, body).Data
	if len(list) != 4 {
		t.Fatalf("应返回含停用模型在内的全部 4 个，got %d", len(list))
	}
	refs := map[string][]string{}
	byModel := map[string]modelViewResp{}
	for _, m := range list {
		refs[m.ModelID] = m.References
		byModel[m.ModelID] = m
	}
	if got := strings.Join(refs["gpt-image-2"], ","); got != "绘图预设,多角度" {
		t.Errorf("gpt-image-2 引用=%q", got)
	}
	if got := strings.Join(refs["canvas-gpt-5.5"], ","); got != "剧本生成分镜,Agent · 主Agent" {
		t.Errorf("canvas-gpt-5.5 引用=%q", got)
	}
	if byModel["gpt-image-2"].RequestTemplate["model"] != "gpt-image-2" {
		t.Errorf("技术字段应原样只读返回: %+v", byModel["gpt-image-2"])
	}
}

func TestPatchModelForwardsAllowedFields(t *testing.T) {
	e := newSCEnv(t)
	id := e.ids["old-text"]
	code, body := e.do("PATCH", fmt.Sprintf("/models/%d", id), map[string]any{"name": "  新名字 ", "sortOrder": 5, "concurrency": 2, "canvasMaxRetries": 3, "canvasRetryIntervalSec": 10})
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	v := decodeTo[modelViewResp](t, body)
	if v.Name != "新名字" || strings.Join(v.ModifiedFields, ",") != "name,sortOrder" {
		t.Fatalf("%+v", v)
	}
	p := e.modelEdit.lastPatch
	if *p.Concurrency != 2 || *p.CanvasMaxRetries != 3 || *p.CanvasRetryIntervalSec != 10 {
		t.Fatalf("patch 未完整转发: %+v", p)
	}
}

func TestPatchModelRejectsTechnicalFieldsAndBadValues(t *testing.T) {
	e := newSCEnv(t)
	path := fmt.Sprintf("/models/%d", e.ids["gpt-image-2"])
	for _, body := range []any{
		map[string]any{"requestTemplate": map[string]any{}},
		map[string]any{"basePath": "/x"},
		map[string]any{"billingConfig": map[string]any{}},
		map[string]any{},
		map[string]any{"name": "   "},
		map[string]any{"name": strings.Repeat("长", 65)},
		map[string]any{"concurrency": -1},
		map[string]any{"concurrency": 201},
		map[string]any{"canvasMaxRetries": 11},
		map[string]any{"canvasRetryIntervalSec": 601},
		map[string]any{"uiSchemaDefaults": map[string]any{"ratio": "4:3"}},
		map[string]any{"uiSchemaDefaults": map[string]any{"nope": "1:1"}},
		map[string]any{"uiSchemaDefaults": map[string]any{"n": "1"}},
	} {
		if code, resp := e.do("PATCH", path, body); code != 400 {
			t.Errorf("%v → %d %s", body, code, resp)
		}
	}
	if e.modelEdit.lastPatch != nil {
		t.Fatal("被拒的请求不应到达编辑服务")
	}
}

func TestPatchModelAcceptsValidUISchemaDefault(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("PATCH", fmt.Sprintf("/models/%d", e.ids["gpt-image-2"]), map[string]any{"uiSchemaDefaults": map[string]any{"ratio": "16:9", "n": 2}})
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if string(e.modelEdit.lastPatch.UISchemaDefaults["n"]) != "2" {
		t.Fatalf("%s", e.modelEdit.lastPatch.UISchemaDefaults["n"])
	}
}

func TestPatchRejectsDisablingReferencedModel(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("PATCH", fmt.Sprintf("/models/%d", e.ids["canvas-gpt-5.5"]), map[string]any{"enabled": false})
	if code != 400 || !strings.Contains(body, "剧本生成分镜") || !strings.Contains(body, "Agent · 主Agent") {
		t.Fatalf("%d %s", code, body)
	}
	// 隐藏不影响引用方，允许。
	if code, body := e.do("PATCH", fmt.Sprintf("/models/%d", e.ids["canvas-gpt-5.5"]), map[string]any{"hidden": false}); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
}

func TestPatchModelNotFoundAndServiceError(t *testing.T) {
	e := newSCEnv(t)
	if code, _ := e.do("PATCH", "/models/99999", map[string]any{"name": "x"}); code != 404 {
		t.Fatalf("want 404, got %d", code)
	}
	if code, _ := e.do("PATCH", "/models/abc", map[string]any{"name": "x"}); code != 400 {
		t.Fatalf("want 400, got %d", code)
	}
	e.modelEdit.err = &SettingsValidationError{Field: "name", Message: "策略拒绝"}
	if code, body := e.do("PATCH", fmt.Sprintf("/models/%d", e.ids["old-text"]), map[string]any{"name": "x"}); code != 400 || !strings.Contains(body, "策略拒绝") {
		t.Fatalf("%d %s", code, body)
	}
	e.modelEdit.err = errors.New("boom")
	if code, _ := e.do("PATCH", fmt.Sprintf("/models/%d", e.ids["old-text"]), map[string]any{"name": "x"}); code != 500 {
		t.Fatalf("want 500, got %d", code)
	}
}

func TestRestoreModelDefault(t *testing.T) {
	e := newSCEnv(t)
	id := e.ids["old-text"]
	e.do("PATCH", fmt.Sprintf("/models/%d", id), map[string]any{"name": "改过"})
	code, body := e.do("POST", fmt.Sprintf("/models/%d/restore-default", id), nil)
	v := decodeTo[modelViewResp](t, body)
	if code != 200 || v.Name != "旧文本模型" || len(v.ModifiedFields) != 0 {
		t.Fatalf("%d %s", code, body)
	}
}
