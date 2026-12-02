package canvasscript

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

func runOneTask(t *testing.T, svc *Service, sk *fakeSkills) {
	t.Helper()
	submitOne(t, svc)
	task, ok := svc.claimOne(context.Background())
	if !ok {
		t.Fatal("应抢到任务")
	}
	svc.execute(context.Background(), task, testConfig())
	if len(sk.runs) != 1 {
		t.Fatalf("应调一次上游, got %d", len(sk.runs))
	}
}

// 剧本生成分镜：canvas_script_config 选中的模型配了独立上游，就用模型自己的地址和 Key。
func TestExecuteUsesModelOwnUpstream(t *testing.T) {
	sk := &fakeSkills{content: validCandidate}
	svc, _ := newTestService(t, testConfig(), sk, fakeModels{upstream: map[string][2]string{testModel: {"https://own.example", "sk-own"}}})
	runOneTask(t, svc, sk)
	if m := sk.runs[0].Model; m.BaseURL != "https://own.example" || m.APIKey != "sk-own" {
		t.Fatalf("应走模型独立上游: %#v", m)
	}
}

func TestExecuteUsesSavedConnectionAndUpstreamModelID(t *testing.T) {
	sk := &fakeSkills{content: validCandidate}
	svc, _ := newTestService(t, testConfig(), sk, fakeModels{configs: map[string]*models.ModelConfig{
		testModel: {
			ModelID:           testModel,
			UpstreamModelID:   "upstream-text",
			ConnectionID:      "account-a",
			ConnectionBaseURL: "https://saved.example/v1/",
			ConnectionAPIKey:  "sk-saved",
			RequestTemplate:   json.RawMessage(`{"model":"template-text","max_tokens":8000}`),
		},
	}})
	id := submitOne(t, svc)
	ctx := context.Background()
	task, ok := svc.claimOne(ctx)
	if !ok {
		t.Fatal("应抢到任务")
	}
	svc.execute(ctx, task, testConfig())
	if len(sk.runs) != 1 {
		t.Fatalf("应调一次技能, got %d", len(sk.runs))
	}
	m := sk.runs[0].Model
	if m.BaseURL != "https://saved.example" || m.APIKey != "sk-saved" || m.Model != "upstream-text" {
		t.Fatalf("应使用保存的连接和上游模型 ID: %#v", m)
	}
	if _, ok := m.ExtraFields["model"]; ok || m.ExtraFields["max_tokens"] != float64(8000) {
		t.Fatalf("模板参数透传不对: %#v", m.ExtraFields)
	}
	got, err := svc.Get(ctx, 1, id)
	if err != nil || got.Status != StatusSucceeded || got.Model != testModel {
		t.Fatalf("任务应成功并保留本地模型 ID: %#v, %v", got, err)
	}
}

func TestExecuteFallsBackToGlobalUpstream(t *testing.T) {
	sk := &fakeSkills{content: validCandidate}
	svc, _ := newTestService(t, testConfig(), sk, fakeModels{})
	runOneTask(t, svc, sk)
	if m := sk.runs[0].Model; m.BaseURL != "https://up.example" || m.APIKey != "sk-test" {
		t.Fatalf("应走全局上游: %#v", m)
	}
}

// 全局地址没配，但模型配了独立上游：不应以“未配置上游地址”失败。
func TestExecuteModelOwnUpstreamWithoutGlobal(t *testing.T) {
	sk := &fakeSkills{content: validCandidate}
	svc, conn := newTestService(t, testConfig(), sk, fakeModels{upstream: map[string][2]string{testModel: {"https://own.example", "sk-own"}}})
	_ = svc.settings.Set("base_domain", "")
	id := submitOne(t, svc)
	task, _ := svc.claimOne(context.Background())
	svc.execute(context.Background(), task, testConfig())
	if st, msg, _ := taskRow(t, conn, id); st != StatusSucceeded {
		t.Fatalf("status=%s err=%s", st, msg)
	}
}

// 独立上游地址存成了 .../v1（旧值），交给 skillruntime 的是根地址，由它补一层 /v1。
func TestExecuteOwnUpstreamWithTrailingV1(t *testing.T) {
	sk := &fakeSkills{content: validCandidate}
	svc, _ := newTestService(t, testConfig(), sk, fakeModels{upstream: map[string][2]string{testModel: {"https://own.example/v1", "sk-own"}}})
	runOneTask(t, svc, sk)
	if m := sk.runs[0].Model; m.BaseURL != "https://own.example" {
		t.Fatalf("应交出规范化后的根地址: %#v", m)
	}
}

// 查模型行遇到 ErrNotFound 以外的错误（数据库忙等）时不能静默回落全局——那可能是另一个
// 计费账号，剧本内容也会发过去。应失败（按既有逻辑重试），不调上游。
func TestExecuteModelLookupErrorDoesNotFallBackToGlobal(t *testing.T) {
	sk := &fakeSkills{content: validCandidate}
	svc, conn := newTestService(t, testConfig(), sk, fakeModels{})
	id := submitOne(t, svc)
	svc.models = fakeModels{err: errors.New("database is locked")}
	task, _ := svc.claimOne(context.Background())
	svc.execute(context.Background(), task, testConfig())
	if len(sk.runs) != 0 {
		t.Fatalf("不应调上游: %d", len(sk.runs))
	}
	if st, _, _ := taskRow(t, conn, id); st == StatusSucceeded {
		t.Fatalf("status=%s", st)
	}
}
