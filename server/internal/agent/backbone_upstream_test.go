package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/cloudwego/eino/schema"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// chatUpstream 是一个最小的 OpenAI 兼容上游：记录收到的路径、Authorization 和模型 ID。
type chatUpstream struct {
	srv      *httptest.Server
	mu       sync.Mutex
	auths    []string
	paths    []string
	modelIDs []string
}

func newChatUpstream(t *testing.T) *chatUpstream {
	t.Helper()
	u := &chatUpstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid chat request", http.StatusBadRequest)
			return
		}
		u.mu.Lock()
		u.auths = append(u.auths, r.Header.Get("Authorization"))
		u.paths = append(u.paths, r.URL.Path)
		u.modelIDs = append(u.modelIDs, req.Model)
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *chatUpstream) calls() ([]string, []string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.auths...), append([]string(nil), u.paths...)
}

func generateOnce(t *testing.T, deps PlannerDeps) {
	t.Helper()
	cm, err := BuildPlannerForUser(context.Background(), 1, deps)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cm.Generate(context.Background(), []*schema.Message{schema.UserMessage("hi")}); err != nil {
		t.Fatal(err)
	}
}

// Agent backbone：按 model_name 找到 model_configs 里同 model_id 的行，配了独立上游就用它的地址和 Key。
func TestBackboneUsesModelOwnUpstream(t *testing.T) {
	global, own := newChatUpstream(t), newChatUpstream(t)
	deps := PlannerDeps{
		Backbones:   &stubBackboneRepo{active: &BackboneModel{ModelName: "gpt-x", MaxTokens: 100}},
		Settings:    stubSettings{base: global.srv.URL},
		UpstreamKey: stubKeyResolver{key: "sk-global"},
		Models:      stubModels{cfg: &models.ModelConfig{ModelID: "gpt-x", UpstreamBaseURL: own.srv.URL + "/", UpstreamAPIKey: "sk-own"}},
	}
	generateOnce(t, deps)
	auths, paths := own.calls()
	if len(auths) != 1 || auths[0] != "Bearer sk-own" || paths[0] != "/v1/chat/completions" {
		t.Fatalf("独立上游: auths=%v paths=%v", auths, paths)
	}
	if a, _ := global.calls(); len(a) != 0 {
		t.Fatalf("不应打到全局上游: %v", a)
	}
}

type backboneModelRows map[string]*models.ModelConfig

func (r backboneModelRows) GetByModelID(id string) (*models.ModelConfig, error) {
	if m := r[id]; m != nil {
		return m, nil
	}
	return nil, models.ErrNotFound
}

func TestBackboneUsesSavedConnectionAndUpstreamModelID(t *testing.T) {
	global := newChatUpstream(t)
	first, second := newChatUpstream(t), newChatUpstream(t)
	rows := backboneModelRows{
		"local-a": {
			ModelID:           "local-a",
			UpstreamModelID:   "same-model",
			ConnectionID:      "account-a",
			ConnectionBaseURL: first.srv.URL + "/v1/",
			ConnectionAPIKey:  "sk-a",
			BillingConfigRaw:  json.RawMessage(`{"freezeEstimate":10}`),
		},
		"local-b": {
			ModelID:           "local-b",
			UpstreamModelID:   "same-model",
			ConnectionID:      "account-b",
			ConnectionBaseURL: second.srv.URL,
			ConnectionAPIKey:  "sk-b",
			BillingConfigRaw:  json.RawMessage(`{"freezeEstimate":20}`),
		},
	}
	for _, tc := range []struct {
		id, role, key string
		upstream      *chatUpstream
		freeze        int64
	}{
		{"local-a", RolePlanner, "sk-a", first, 10},
		{"local-b", RoleUtility, "sk-b", second, 20},
	} {
		t.Run(tc.id, func(t *testing.T) {
			ctx := context.Background()
			cm, cfg, billing, err := BuildModelForUserWithCfg(ctx, 1, tc.role, PlannerDeps{
				Backbones:   &stubBackboneRepo{active: &BackboneModel{ModelName: tc.id, MaxTokens: 100}},
				Settings:    stubSettings{base: global.srv.URL},
				UpstreamKey: stubKeyResolver{key: "sk-global"},
				Models:      rows,
			})
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ModelName != tc.id || billing.FreezeEstimate != tc.freeze {
				t.Fatalf("模型元数据应保留本地 ID 和计费配置: id=%q billing=%+v", cfg.ModelName, billing)
			}
			if _, err := cm.Generate(ctx, []*schema.Message{schema.UserMessage("hi")}); err != nil {
				t.Fatal(err)
			}
			tc.upstream.mu.Lock()
			defer tc.upstream.mu.Unlock()
			if len(tc.upstream.auths) != 1 || tc.upstream.auths[0] != "Bearer "+tc.key || tc.upstream.paths[0] != "/v1/chat/completions" || tc.upstream.modelIDs[0] != "same-model" {
				t.Fatalf("应发送上游模型 ID 并使用对应连接: auth=%v paths=%v models=%v", tc.upstream.auths, tc.upstream.paths, tc.upstream.modelIDs)
			}
		})
	}
	if auths, _ := global.calls(); len(auths) != 0 {
		t.Fatalf("不应打到全局上游: %v", auths)
	}
}

func TestBackboneFallsBackToGlobalUpstream(t *testing.T) {
	for name, m := range map[string]stubModels{
		"模型未配置独立上游":          {cfg: &models.ModelConfig{ModelID: "gpt-x"}},
		"model_configs 没有该行": {err: models.ErrNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			global := newChatUpstream(t)
			generateOnce(t, PlannerDeps{
				Backbones:   &stubBackboneRepo{active: &BackboneModel{ModelName: "gpt-x", MaxTokens: 100}},
				Settings:    stubSettings{base: global.srv.URL},
				UpstreamKey: stubKeyResolver{key: "sk-global"},
				Models:      m,
			})
			if auths, _ := global.calls(); len(auths) != 1 || auths[0] != "Bearer sk-global" {
				t.Fatalf("应走全局: %v", auths)
			}
		})
	}
}

// 全局没配地址/Key，但 backbone 的模型配了独立上游：照样可用。
func TestBackboneModelOwnUpstreamWithoutGlobal(t *testing.T) {
	own := newChatUpstream(t)
	generateOnce(t, PlannerDeps{
		Backbones:   &stubBackboneRepo{active: &BackboneModel{ModelName: "gpt-x", MaxTokens: 100}},
		Settings:    stubSettings{},
		UpstreamKey: stubKeyResolver{},
		Models:      stubModels{cfg: &models.ModelConfig{ModelID: "gpt-x", UpstreamBaseURL: own.srv.URL, UpstreamAPIKey: "sk-own"}},
	})
	if auths, _ := own.calls(); len(auths) != 1 {
		t.Fatalf("应打到独立上游: %v", auths)
	}
}

// 独立上游地址存成了 .../v1（旧值），Agent 仍只拼一层 /v1。
func TestBackboneOwnUpstreamWithTrailingV1(t *testing.T) {
	own := newChatUpstream(t)
	generateOnce(t, PlannerDeps{
		Backbones:   &stubBackboneRepo{active: &BackboneModel{ModelName: "gpt-x", MaxTokens: 100}},
		Settings:    stubSettings{},
		UpstreamKey: stubKeyResolver{},
		Models:      stubModels{cfg: &models.ModelConfig{ModelID: "gpt-x", UpstreamBaseURL: own.srv.URL + "/v1/", UpstreamAPIKey: "sk-own"}},
	})
	if _, paths := own.calls(); len(paths) != 1 || paths[0] != "/v1/chat/completions" {
		t.Fatalf("paths=%v", paths)
	}
}

// 查模型行遇到 ErrNotFound 以外的错误时直接失败，不静默回落全局账号。
func TestBackboneModelLookupErrorDoesNotFallBackToGlobal(t *testing.T) {
	global := newChatUpstream(t)
	_, err := BuildPlannerForUser(context.Background(), 1, PlannerDeps{
		Backbones:   &stubBackboneRepo{active: &BackboneModel{ModelName: "gpt-x", MaxTokens: 100}},
		Settings:    stubSettings{base: global.srv.URL},
		UpstreamKey: stubKeyResolver{key: "sk-global"},
		Models:      stubModels{err: errors.New("database is locked")},
	})
	if err == nil {
		t.Fatal("应返回错误")
	}
	if auths, _ := global.calls(); len(auths) != 0 {
		t.Fatalf("不应打到全局: %v", auths)
	}
}
