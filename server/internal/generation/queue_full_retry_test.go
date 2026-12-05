package generation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// 免费档视频队列是共享的：满了上游在提交阶段 503 拒收，不创建任何任务。
// 这种拒收没有上游副作用，重试绝对安全；用户的期望是「一直排队直到成功」，
// 而不是「失败，请手动重试」。这里钉住：队列满转 retry_pending，且不受
// gen_control.maxRetries 限制。

type queueFullUpstream struct {
	mu       sync.Mutex
	rejected int // 前 N 次返回队列满
	attempts int
	keys     []string
}

func (u *queueFullUpstream) handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		defer u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		u.keys = append(u.keys, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		u.attempts++
		if u.attempts <= u.rejected {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code":"video_queue_full","message":"video queue is full, please retry later"}`))
			return
		}
		_, _ = w.Write([]byte(`{"video_id":"vid-ok"}`))
	}
}

func queueFullTestModel(t *testing.T, baseURL string, keys ...string) *models.ModelConfig {
	t.Helper()
	return &models.ModelConfig{
		ModelID: "queue-full-video", Type: "video", Enabled: true, BasePath: "/v1/videos",
		ConnectionID: t.Name(),
		ConnectionEndpoints: []models.ConnectionEndpoint{
			{BaseURL: baseURL, APIKeys: keys},
		},
		RequestTemplate: json.RawMessage(`{"model":"agnes-video-2.5-flash","mode":"text","prompt":"{{prompt}}","seconds":5,"size":"720P","aspect_ratio":"16:9","n":1}`),
		PollingTemplate: json.RawMessage(`{"method":"GET","path":"/agnesapi?video_id={{task_id}}","taskIdField":"video_id","statusField":"status","completedValue":"completed","failedValue":"failed","urlField":"url","interval":1,"maxWait":2}`),
		// 关键：常规重试配 0 次。队列满必须仍然能重试——这是本测试的核心。
		GenControlRaw: json.RawMessage(`{"modules":{"canvas":{"maxRetries":0,"retryIntervalSec":0}}}`),
	}
}

func submitQueueTask(t *testing.T, svc *Service, modelID string) int64 {
	t.Helper()
	res, err := svc.Submit(context.Background(), SubmitInput{
		UserID: 1, ModelID: modelID,
		Inputs: map[string]any{"prompt": "park scene"},
		Sink:   json.RawMessage(`{"kind":"canvas_node","projectId":1,"nodeId":"n1"}`),
	})
	if err != nil {
		t.Fatalf("入队失败: %v", err)
	}
	return res.TaskID
}

func runOneQueueRound(t *testing.T, svc *Service, modelID string, taskID int64) {
	t.Helper()
	tasks, err := svc.repo.ListQueuedForModel(modelID, 10)
	if err != nil {
		t.Fatalf("取排队任务失败: %v", err)
	}
	var task *Task
	for i := range tasks {
		if tasks[i].ID == taskID {
			task = &tasks[i]
		}
	}
	if task == nil {
		t.Fatalf("队列里没有 task=%d", taskID)
	}
	lease, won, err := svc.repo.ClaimQueued(taskID, "test-instance")
	if err != nil || !won {
		t.Fatalf("领取失败: won=%v err=%v", won, err)
	}
	svc.runQueuedTask(*task, lease)
}

// 队列满即使 maxRetries=0 也必须转 retry_pending，不能终态失败。
func TestQueueFullRetriesEvenWithZeroMaxRetries(t *testing.T) {
	up := &queueFullUpstream{rejected: 1}
	srv := httptest.NewServer(up.handler())
	defer srv.Close()

	model := queueFullTestModel(t, srv.URL, "key-a")
	conn, svc := newFingerprintHarness(t, model, okSettings(), "")
	taskID := submitQueueTask(t, svc, model.ModelID)

	runOneQueueRound(t, svc, model.ModelID, taskID)

	status, msg := taskStatusErr(t, conn, taskID)
	if status != "retry_pending" {
		t.Fatalf("队列满应转 retry_pending，got status=%s error=%q", status, msg)
	}
	if !strings.Contains(msg, "queue") {
		t.Fatalf("重试原因应保留上游原文，got %q", msg)
	}
	// 重试不动钱：只有一次冻结，没有退款/结算。
	assertOps(t, svc, "FreezeTx")
}

// 队列满重试会换 Key（每次领取重新解析连接），最终能排上并进入执行流程。
func TestQueueFullEventuallySucceedsAcrossKeys(t *testing.T) {
	up := &queueFullUpstream{rejected: 2}
	srv := httptest.NewServer(up.handler())
	defer srv.Close()

	model := queueFullTestModel(t, srv.URL, "key-a", "key-b", "key-c")
	conn, svc := newFingerprintHarness(t, model, okSettings(), "")
	taskID := submitQueueTask(t, svc, model.ModelID)

	for round := 0; round < 3; round++ {
		if round > 0 {
			if _, err := svc.db.Exec(`UPDATE generation_tasks SET next_retry_at=datetime('now','-1 seconds') WHERE id=?`, taskID); err != nil {
				t.Fatalf("推进重试时间失败: %v", err)
			}
			if n, err := svc.repo.PromoteDueRetries(10); err != nil || n == 0 {
				t.Fatalf("第 %d 轮重排失败: n=%d err=%v", round+1, n, err)
			}
		}
		runOneQueueRound(t, svc, model.ModelID, taskID)
	}

	up.mu.Lock()
	defer up.mu.Unlock()
	if len(up.keys) != 3 {
		t.Fatalf("应提交 3 次，got %d: %v", len(up.keys), up.keys)
	}
	for i, want := range []string{"key-a", "key-b", "key-c"} {
		if up.keys[i] != want {
			t.Fatalf("第 %d 次应换用 %s，got %s（必须轮换 Key）", i+1, want, up.keys[i])
		}
	}
	status, msg := taskStatusErr(t, conn, taskID)
	if status != "processing" && status != "succeeded" {
		t.Fatalf("第三次被受理后应进入执行流程，got %s (%s)", status, msg)
	}
}

// 鉴权失败仍然终态失败，不能被队列满的无限重试掩盖。
func TestAuthErrorStillFailsImmediately(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid api key"}`))
	}))
	defer srv.Close()

	model := queueFullTestModel(t, srv.URL, "key-a", "key-b")
	conn, svc := newFingerprintHarness(t, model, okSettings(), "")
	taskID := submitQueueTask(t, svc, model.ModelID)

	runOneQueueRound(t, svc, model.ModelID, taskID)

	status, msg := taskStatusErr(t, conn, taskID)
	if status != "failed" {
		t.Fatalf("鉴权失败必须终态失败，got %s (%s)", status, msg)
	}
	assertOps(t, svc, "FreezeTx", "RefundTx")
}

// 国内站返回中文文案，也必须识别为队列满。
func TestQueueFullDetectsChineseMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"video_queue_full","message":"视频队列已满，请稍后重试"}`))
	}))
	defer srv.Close()

	model := queueFullTestModel(t, srv.URL, "key-a")
	conn, svc := newFingerprintHarness(t, model, okSettings(), "")
	taskID := submitQueueTask(t, svc, model.ModelID)

	runOneQueueRound(t, svc, model.ModelID, taskID)

	if status, msg := taskStatusErr(t, conn, taskID); status != "retry_pending" {
		t.Fatalf("中文队列满文案也应重试，got %s (%s)", status, msg)
	}
}

// 普通 503（上游挂了）不应被当成队列满无限重试。
func TestPlain503IsNotQueueFull(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"code":"upstream_unavailable","message":"上游服务暂不可用"}`))
	}))
	defer srv.Close()

	model := queueFullTestModel(t, srv.URL, "key-a")
	conn, svc := newFingerprintHarness(t, model, okSettings(), "")
	taskID := submitQueueTask(t, svc, model.ModelID)

	runOneQueueRound(t, svc, model.ModelID, taskID)

	if status, msg := taskStatusErr(t, conn, taskID); status != "failed" {
		t.Fatalf("普通 503 应终态失败，got %s (%s)", status, msg)
	}
}
