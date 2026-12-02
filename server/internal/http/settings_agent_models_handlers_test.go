package http

import (
	"database/sql"
	"encoding/json"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/agent"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/agent/agentseed"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/builtin"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/db/dbtest"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/settings"
)

// agentModelsRole 是契约里的单条角色配置。
type agentModelsRole struct {
	Role            string   `json:"role"`
	ModelID         *string  `json:"modelId"`
	Temperature     *float64 `json:"temperature"`
	MaxOutputTokens *int     `json:"maxOutputTokens"`
}

type agentModelsView struct {
	Roles []agentModelsRole `json:"roles"`
}

// agentModelsEnv 是角色模型设置专用测试环境：真实 SQLite + 内置模型 + 真实 backbone 仓库。
// 不复用 settings_center_env_test 的 fakeAgent，保证绑定校验、事务都走真实实现。
type agentModelsEnv struct {
	t    *testing.T
	h    nethttp.Handler
	conn *sql.DB
}

func newAgentModelsEnv(t *testing.T) *agentModelsEnv {
	t.Helper()
	conn := dbtest.Open(t)
	if err := builtin.Apply(conn); err != nil {
		t.Fatalf("builtin.Apply: %v", err)
	}
	if _, err := agentseed.Import(conn); err != nil {
		t.Fatalf("agentseed.Import: %v", err)
	}
	// 开放版不再内置模型（见 builtin.Apply 注释）：按真实流程建几个模型，
	// 让绑定校验、停用校验都走真实 model_configs 数据。
	for _, m := range []struct {
		id      string
		typ     string
		enabled int
	}{
		{"gpt-latest", "text", 1},
		{"doubao-seed-2-0-lite-260428", "text", 1},
		{"gemini-3.1-flash-image-preview", "image", 1},
	} {
		if _, err := conn.Exec(`INSERT INTO model_configs (type, name, model_id, base_path, request_template, enabled)
			VALUES (?,?,?,?,?,?)`, m.typ, m.id, m.id, "/v1/chat/completions", "{}", m.enabled); err != nil {
			t.Fatalf("建模型 %s: %v", m.id, err)
		}
	}
	r := chi.NewRouter()
	mountSettingsCenter(r, SettingsCenterDeps{
		Settings: settings.NewSQLiteRepository(conn),
		Models:   models.NewSQLiteRepository(conn),
		Agent:    NewBackboneAgentModels(agent.NewBackboneRepo(conn)),
		DataDir:  t.TempDir(),
		Version:  "test",
	})
	return &agentModelsEnv{t: t, h: r, conn: conn}
}

func (e *agentModelsEnv) do(method, path, body string) (int, string) {
	e.t.Helper()
	req := httptest.NewRequest(method, "/api/v1/settings"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func (e *agentModelsEnv) getRoles() (int, agentModelsView, string) {
	e.t.Helper()
	code, body := e.do("GET", "/agent-models", "")
	var view agentModelsView
	if code == nethttp.StatusOK {
		if err := json.Unmarshal([]byte(body), &view); err != nil {
			e.t.Fatalf("解析 GET 响应: %v body=%s", err, body)
		}
	}
	return code, view, body
}

func (e *agentModelsEnv) findRole(v agentModelsView, role string) *agentModelsRole {
	e.t.Helper()
	for i := range v.Roles {
		if v.Roles[i].Role == role {
			return &v.Roles[i]
		}
	}
	return nil
}

func (e *agentModelsEnv) requireRole(t *testing.T, role string) agentModelsRole {
	t.Helper()
	_, view, _ := e.getRoles()
	got := e.findRole(view, role)
	if got == nil {
		t.Fatalf("响应缺少角色 %s: %+v", role, view.Roles)
	}
	return *got
}

// 新库没有任何绑定：GET 返回固定五个角色、固定顺序，全部为 null。
func TestAgentModelsGetReturnsFiveEmptyRoles(t *testing.T) {
	e := newAgentModelsEnv(t)
	code, view, body := e.getRoles()
	if code != nethttp.StatusOK {
		t.Fatalf("GET 状态码 %d, body=%s", code, body)
	}
	want := []string{"planner", "subagent_vision", "subagent_video", "subagent_audio", "utility"}
	if len(view.Roles) != len(want) {
		t.Fatalf("角色数量 %d, want %d: %s", len(view.Roles), len(want), body)
	}
	for i, role := range want {
		if view.Roles[i].Role != role {
			t.Fatalf("第 %d 个角色 %q, want %q", i, view.Roles[i].Role, role)
		}
		if view.Roles[i].ModelID != nil || view.Roles[i].Temperature != nil || view.Roles[i].MaxOutputTokens != nil {
			t.Fatalf("新库 %s 应全为 null: %+v", role, view.Roles[i])
		}
	}
}

// GET 不能泄漏任何上游密钥/地址。
func TestAgentModelsGetDoesNotLeakUpstreamSecrets(t *testing.T) {
	e := newAgentModelsEnv(t)
	if code, body := e.do("PUT", "/agent-models", `{"roles":[{"role":"planner","modelId":"gpt-latest"}]}`); code != nethttp.StatusOK {
		t.Fatalf("准备绑定失败: %d %s", code, body)
	}
	if _, err := e.conn.Exec(`UPDATE model_configs SET upstream_api_key=?, upstream_base_url=? WHERE model_id=?`,
		"sk-super-secret-value", "https://upstream.example.invalid/v1", "gpt-latest"); err != nil {
		t.Fatalf("写入假密钥: %v", err)
	}
	code, _, body := e.getRoles()
	if code != nethttp.StatusOK {
		t.Fatalf("GET 状态码 %d, body=%s", code, body)
	}
	for _, leak := range []string{"sk-super-secret-value", "upstream.example.invalid", "upstream_api_key", "apiKey"} {
		if strings.Contains(body, leak) {
			t.Fatalf("响应泄漏了 %q: %s", leak, body)
		}
	}
}

// 绑定 enabled 的 text 模型到空角色：新建行并写 overridden 标记。
func TestAgentModelsPutBindsTextModel(t *testing.T) {
	e := newAgentModelsEnv(t)
	code, body := e.do("PUT", "/agent-models",
		`{"roles":[{"role":"subagent_vision","modelId":"gpt-latest","temperature":0.2,"maxOutputTokens":2048}]}`)
	if code != nethttp.StatusOK {
		t.Fatalf("PUT 状态码 %d, body=%s", code, body)
	}
	var view agentModelsView
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatalf("解析 PUT 响应: %v body=%s", err, body)
	}
	got := e.findRole(view, "subagent_vision")
	if got == nil || got.ModelID == nil || *got.ModelID != "gpt-latest" ||
		got.Temperature == nil || *got.Temperature != 0.2 ||
		got.MaxOutputTokens == nil || *got.MaxOutputTokens != 2048 {
		t.Fatalf("PUT 响应未反映绑定: %+v", got)
	}

	var name string
	var temp float64
	var maxTokens, active, overridden, rows int
	if err := e.conn.QueryRow(`SELECT model_name, temperature, max_tokens, is_active, model_name_overridden
		FROM agent_backbone_models WHERE role='subagent_vision'`).Scan(&name, &temp, &maxTokens, &active, &overridden); err != nil {
		t.Fatalf("读行: %v", err)
	}
	if name != "gpt-latest" || temp != 0.2 || maxTokens != 2048 || active != 1 || overridden != 1 {
		t.Fatalf("行不符: name=%q temp=%v max=%d active=%d overridden=%d", name, temp, maxTokens, active, overridden)
	}
	if err := e.conn.QueryRow(`SELECT COUNT(*) FROM agent_backbone_models WHERE role='subagent_vision'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("subagent_vision 应只有 1 行，得到 %d", rows)
	}

	// GET 也读得到。
	if again := e.requireRole(t, "subagent_vision"); again.ModelID == nil || *again.ModelID != "gpt-latest" {
		t.Fatalf("GET 未反映绑定: %+v", again)
	}
}

// 图片模型、停用文本模型、未知模型都不可绑定，且请求整体不落库。
func TestAgentModelsPutRejectsUnbindableModels(t *testing.T) {
	e := newAgentModelsEnv(t)
	if _, err := e.conn.Exec(`UPDATE model_configs SET enabled=0 WHERE model_id='doubao-seed-2-0-lite-260428'`); err != nil {
		t.Fatalf("停用模型: %v", err)
	}
	cases := []struct {
		name    string
		modelID string
	}{
		{"图片模型", "gemini-3.1-flash-image-preview"},
		{"停用文本模型", "doubao-seed-2-0-lite-260428"},
		{"不存在模型", "ghost-model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := e.do("PUT", "/agent-models",
				`{"roles":[{"role":"subagent_vision","modelId":"`+tc.modelID+`"}]}`)
			if code != nethttp.StatusBadRequest {
				t.Fatalf("状态码 %d, want 400, body=%s", code, body)
			}
			if !strings.Contains(body, "roles[0].modelId") {
				t.Fatalf("错误应指向 roles[0].modelId: %s", body)
			}
			var n int
			if err := e.conn.QueryRow(`SELECT COUNT(*) FROM agent_backbone_models WHERE role='subagent_vision'`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatalf("失败请求不应写入行，得到 %d 行", n)
			}
		})
	}
}

// 一个角色失败时，同一请求里靠前的角色更新必须回滚。
func TestAgentModelsPutIsAtomic(t *testing.T) {
	e := newAgentModelsEnv(t)
	// 先把 planner 从 gpt-latest 换成种子里的另一个文本模型，便于观察回滚。
	if code, body := e.do("PUT", "/agent-models", `{"roles":[{"role":"planner","modelId":"doubao-seed-2-0-lite-260428"}]}`); code != nethttp.StatusOK {
		t.Fatalf("准备绑定失败: %d %s", code, body)
	}
	code, body := e.do("PUT", "/agent-models", `{"roles":[
		{"role":"planner","modelId":"gpt-latest"},
		{"role":"subagent_vision","modelId":"gemini-3.1-flash-image-preview"}]}`)
	if code != nethttp.StatusBadRequest {
		t.Fatalf("状态码 %d, want 400, body=%s", code, body)
	}
	if !strings.Contains(body, "roles[1].modelId") {
		t.Fatalf("错误应指向 roles[1].modelId: %s", body)
	}
	planner := e.requireRole(t, "planner")
	if planner.ModelID == nil || *planner.ModelID != "doubao-seed-2-0-lite-260428" {
		t.Fatalf("planner 应回滚为 doubao，实际 %+v", planner)
	}
}

// modelId 传 null 清空绑定；随后省略数字字段重新绑定，参数沿用。
func TestAgentModelsPutClearAndKeepNumbers(t *testing.T) {
	e := newAgentModelsEnv(t)
	code, body := e.do("PUT", "/agent-models",
		`{"roles":[{"role":"planner","modelId":"gpt-latest","temperature":0.4,"maxOutputTokens":1024}]}`)
	if code != nethttp.StatusOK {
		t.Fatalf("设置参数失败: %d %s", code, body)
	}

	code, body = e.do("PUT", "/agent-models", `{"roles":[{"role":"planner","modelId":null}]}`)
	if code != nethttp.StatusOK {
		t.Fatalf("清空失败: %d %s", code, body)
	}
	var view agentModelsView
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatal(err)
	}
	cleared := e.findRole(view, "planner")
	if cleared == nil || cleared.ModelID != nil || cleared.Temperature != nil || cleared.MaxOutputTokens != nil {
		t.Fatalf("清空后应全部为 null: %+v", cleared)
	}
	// 行还在，只是失效，参数保留。
	var temp float64
	var maxTokens, active int
	if err := e.conn.QueryRow(`SELECT temperature, max_tokens, is_active FROM agent_backbone_models WHERE role='planner'`).
		Scan(&temp, &maxTokens, &active); err != nil {
		t.Fatalf("清空后应保留行: %v", err)
	}
	if active != 0 || temp != 0.4 || maxTokens != 1024 {
		t.Fatalf("清空应只置 is_active=0 并保留参数: active=%d temp=%v max=%d", active, temp, maxTokens)
	}

	// 省略 temperature/maxOutputTokens：保留 0.4 / 1024。
	code, body = e.do("PUT", "/agent-models", `{"roles":[{"role":"planner","modelId":"gpt-latest"}]}`)
	if code != nethttp.StatusOK {
		t.Fatalf("重新绑定失败: %d %s", code, body)
	}
	rebound := e.requireRole(t, "planner")
	if rebound.ModelID == nil || *rebound.ModelID != "gpt-latest" ||
		rebound.Temperature == nil || *rebound.Temperature != 0.4 ||
		rebound.MaxOutputTokens == nil || *rebound.MaxOutputTokens != 1024 {
		t.Fatalf("省略数字字段应保留现值: %+v", rebound)
	}

	// 数字字段显式传 null（modelId 一起给出）同样保留现值。
	code, body = e.do("PUT", "/agent-models",
		`{"roles":[{"role":"planner","modelId":"gpt-latest","temperature":null,"maxOutputTokens":null}]}`)
	if code != nethttp.StatusOK {
		t.Fatalf("null 参数失败: %d %s", code, body)
	}
	kept := e.requireRole(t, "planner")
	if kept.Temperature == nil || *kept.Temperature != 0.4 || kept.MaxOutputTokens == nil || *kept.MaxOutputTokens != 1024 {
		t.Fatalf("null 参数应保留现值: %+v", kept)
	}

	// 只传参数、不传 modelId：绑定不变，只改数字。
	code, body = e.do("PUT", "/agent-models", `{"roles":[{"role":"planner","temperature":0.9,"maxOutputTokens":2048}]}`)
	if code != nethttp.StatusOK {
		t.Fatalf("只改参数失败: %d %s", code, body)
	}
	tuned := e.requireRole(t, "planner")
	if tuned.ModelID == nil || *tuned.ModelID != "gpt-latest" ||
		tuned.Temperature == nil || *tuned.Temperature != 0.9 ||
		tuned.MaxOutputTokens == nil || *tuned.MaxOutputTokens != 2048 {
		t.Fatalf("只改参数后绑定与数字都应正确: %+v", tuned)
	}
}

// 部分更新：只改请求里出现的角色，其余角色不动。
func TestAgentModelsPutPartialKeepsOtherRoles(t *testing.T) {
	e := newAgentModelsEnv(t)
	// 先给 subagent_video 建立绑定，再改 utility，验证只动请求里的角色。
	if code, body := e.do("PUT", "/agent-models",
		`{"roles":[{"role":"subagent_video","modelId":"doubao-seed-2-0-lite-260428","temperature":0.7}]}`); code != nethttp.StatusOK {
		t.Fatalf("准备绑定失败: %d %s", code, body)
	}
	code, body := e.do("PUT", "/agent-models", `{"roles":[{"role":"utility","modelId":"doubao-seed-2-0-lite-260428","temperature":0.1}]}`)
	if code != nethttp.StatusOK {
		t.Fatalf("PUT 状态码 %d, body=%s", code, body)
	}
	utility := e.requireRole(t, "utility")
	if utility.ModelID == nil || *utility.ModelID != "doubao-seed-2-0-lite-260428" || utility.Temperature == nil || *utility.Temperature != 0.1 {
		t.Fatalf("utility 未更新: %+v", utility)
	}
	video := e.requireRole(t, "subagent_video")
	if video.ModelID == nil || *video.ModelID != "doubao-seed-2-0-lite-260428" || video.Temperature == nil || *video.Temperature != 0.7 {
		t.Fatalf("subagent_video 应保持不变: %+v", video)
	}
}

// 非法请求体统一 400，且带字段定位。
func TestAgentModelsPutRejectsBadInput(t *testing.T) {
	e := newAgentModelsEnv(t)
	cases := []struct {
		name string
		body string
		want string // 期望 body 里出现的字段路径片段
	}{
		{"未知角色", `{"roles":[{"role":"hacker","modelId":"gpt-latest"}]}`, "roles[0].role"},
		{"重复角色", `{"roles":[{"role":"planner","modelId":"gpt-latest"},{"role":"planner","modelId":"gpt-latest"}]}`, "roles[1].role"},
		{"空字符串 modelId", `{"roles":[{"role":"planner","modelId":""}]}`, "roles[0].modelId"},
		{"空 roles", `{"roles":[]}`, "roles"},
		{"缺少 roles", `{}`, "roles"},
		{"temperature 越界", `{"roles":[{"role":"planner","modelId":"gpt-latest","temperature":2.5}]}`, "roles[0].temperature"},
		{"temperature 负数", `{"roles":[{"role":"planner","temperature":-0.5}]}`, "roles[0].temperature"},
		{"maxOutputTokens 为 0", `{"roles":[{"role":"planner","modelId":"gpt-latest","maxOutputTokens":0}]}`, "roles[0].maxOutputTokens"},
		{"maxOutputTokens 负数", `{"roles":[{"role":"planner","modelId":"gpt-latest","maxOutputTokens":-3}]}`, "roles[0].maxOutputTokens"},
		{"没有任何改动", `{"roles":[{"role":"planner"}]}`, "roles[0]"},
		{"未知字段", `{"roles":[{"role":"planner","modelId":"gpt-latest","model_id":"x"}]}`, "model_id"},
		{"modelId 类型错误", `{"roles":[{"role":"planner","modelId":123}]}`, "roles[0].modelId"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := e.do("PUT", "/agent-models", tc.body)
			if code != nethttp.StatusBadRequest {
				t.Fatalf("状态码 %d, want 400, body=%s", code, body)
			}
			if !strings.Contains(body, tc.want) {
				t.Fatalf("错误应包含 %q: %s", tc.want, body)
			}
		})
	}
}
