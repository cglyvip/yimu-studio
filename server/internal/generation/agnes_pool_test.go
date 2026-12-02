package generation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/lifecycle"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// 全程只访问 httptest：每个 video_id 都属于提交时的 (地址, Key)，查询错账号立即记错。
type agnesPoolOwner struct {
	endpoint string
	key      string
	polls    int
}

type agnesPoolUpstream struct {
	mu         sync.Mutex
	owners     map[string]*agnesPoolOwner
	submits    []agnesPoolOwner
	violations []string
	requests   int
}

func newAgnesPoolUpstream(t *testing.T) (*agnesPoolUpstream, *httptest.Server, *httptest.Server) {
	t.Helper()
	mock := &agnesPoolUpstream{owners: make(map[string]*agnesPoolOwner)}
	makeServer := func(endpoint string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mock.mu.Lock()
			defer mock.mu.Unlock()
			mock.requests++
			w.Header().Set("Content-Type", "application/json")
			key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			bad := func(message string) {
				mock.violations = append(mock.violations, message)
				http.Error(w, message, http.StatusBadRequest)
			}
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v1/videos":
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["model"] != "agnes-video-2.5-flash" {
					bad("invalid Agnes video payload")
					return
				}
				owner := agnesPoolOwner{endpoint: endpoint, key: key}
				mock.submits = append(mock.submits, owner)
				id := fmt.Sprintf("agnes-video-%d", len(mock.submits))
				mock.owners[id] = &owner
				// 故意不返回 id/task_id：必须使用 pollingTemplate.taskIdField。
				_ = json.NewEncoder(w).Encode(map[string]any{"video_id": id})
			case r.Method == http.MethodGet && r.URL.Path == "/agnesapi":
				id := r.URL.Query().Get("video_id")
				owner := mock.owners[id]
				if owner == nil || owner.endpoint != endpoint || owner.key != key ||
					r.URL.Query().Get("model_name") != "agnes-video-2.5-flash" {
					bad("video query crossed upstream account or changed query parameters")
					return
				}
				owner.polls++
				if owner.polls == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"status": "processing"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status": "completed", "url": "http://" + r.Host + "/output/" + id + ".mp4",
				})
			default:
				bad("unexpected upstream request: " + r.Method + " " + r.URL.Path)
			}
		}))
	}
	a, b := makeServer("a"), makeServer("b")
	t.Cleanup(a.Close)
	t.Cleanup(b.Close)
	return mock, a, b
}

func agnesPoolModel(t *testing.T, a, b *httptest.Server) *models.ModelConfig {
	t.Helper()
	return &models.ModelConfig{
		ModelID: "m", Type: "video", Enabled: true, BasePath: "/v1/videos",
		ConnectionID: t.Name() + ":" + a.URL, ConnectionPreset: models.PresetAgnesCN,
		ConnectionFreeTrialConfirmed: true,
		ConnectionEndpoints: []models.ConnectionEndpoint{
			{BaseURL: a.URL + "/v1/", APIKeys: []string{"test-key-a1", "test-key-a2"}},
			{BaseURL: b.URL, APIKeys: []string{"test-key-b1"}},
		},
		RequestTemplate: json.RawMessage(`{"model":"agnes-video-2.5-flash","mode":"text","prompt":"{{prompt}}","seconds":5,"size":"720P","aspect_ratio":"16:9","n":1}`),
		// 与 Agnes 预设保持相同字段/路径，只有间隔缩短为 1 秒。
		PollingTemplate: json.RawMessage(`{"method":"GET","path":"/agnesapi?video_id={{task_id}}&model_name=agnes-video-2.5-flash","taskIdField":"video_id","statusField":"status","completedValue":"completed","failedValue":"failed","urlField":"url","interval":1,"maxWait":10}`),
	}
}

func newAgnesPoolHarness(t *testing.T, m *models.ModelConfig) (*sql.DB, *Service) {
	t.Helper()
	conn, svc := newFingerprintHarness(t, m, nil, "")
	svc.taskTracker = &lifecycle.Tracker{}
	t.Cleanup(func() {
		if !svc.taskTracker.Wait(5 * time.Second) {
			t.Error("Agnes polling goroutine did not finish")
		}
	})
	return conn, svc
}

func TestAgnesPoolVideoSubmitRoundRobinAndPinnedPolling(t *testing.T) {
	mock, a, b := newAgnesPoolUpstream(t)
	model := agnesPoolModel(t, a, b)
	conn, svc := newAgnesPoolHarness(t, model)
	var ids []int64
	// 六个新任务覆盖两轮：a/key1 → a/key2 → b/key1，后台查询不得推进新任务游标。
	for i := 0; i < 6; i++ {
		result, err := svc.Submit(context.Background(), SubmitInput{
			UserID: 1, ModelID: "m", Inputs: map[string]any{"prompt": "local acceptance test"},
		})
		if err != nil {
			t.Fatalf("submit %d: %v", i, err)
		}
		if result.Status != "processing" {
			t.Fatalf("video_id should start async polling, got %q", result.Status)
		}
		ids = append(ids, result.TaskID)
	}
	if !svc.taskTracker.Wait(5 * time.Second) {
		t.Fatal("video polling did not finish")
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.violations) != 0 {
		t.Fatalf("unsafe upstream requests: %v", mock.violations)
	}
	want := []agnesPoolOwner{{endpoint: "a", key: "test-key-a1"}, {endpoint: "a", key: "test-key-a2"}, {endpoint: "b", key: "test-key-b1"}}
	for i, taskID := range ids {
		owner := mock.submits[i]
		if expected := want[i%len(want)]; owner != expected {
			t.Fatalf("submit %d routed to %+v, want %+v", i, owner, expected)
		}
		upstreamID := fmt.Sprintf("agnes-video-%d", i+1)
		if mock.owners[upstreamID].polls != 2 {
			t.Fatalf("%s should be queried twice with its original account", upstreamID)
		}
		base := a.URL
		if owner.endpoint == "b" {
			base = b.URL
		}
		var status, recordedID, fingerprint, output string
		if err := conn.QueryRow(`SELECT status, upstream_task_id, upstream_fingerprint, output FROM generation_tasks WHERE id=?`, taskID).
			Scan(&status, &recordedID, &fingerprint, &output); err != nil {
			t.Fatal(err)
		}
		if status != "succeeded" || recordedID != upstreamID || fingerprint != models.UpstreamFingerprint(base, owner.key) {
			t.Fatalf("task %d: status=%q upstreamID=%q fingerprint=%q", taskID, status, recordedID, fingerprint)
		}
		if !strings.Contains(output, base+"/output/"+upstreamID+".mp4") || strings.Contains(fingerprint, owner.key) {
			t.Fatalf("missing final video URL or plaintext key persisted: output=%s fingerprint=%q", output, fingerprint)
		}
	}
}

func TestAgnesPoolVideoResumePinsOriginalAccountAfterReorder(t *testing.T) {
	mock, a, b := newAgnesPoolUpstream(t)
	model := agnesPoolModel(t, a, b)
	conn, svc := newAgnesPoolHarness(t, model)
	// 模拟提交给 a/key2 后进程退出；新进程的连接顺序已被调整为 b、a。
	mock.owners["up-123"] = &agnesPoolOwner{endpoint: "a", key: "test-key-a2"}
	id := insertOrphan(t, conn, models.UpstreamFingerprint(a.URL, "test-key-a2"))
	model.ConnectionEndpoints[0], model.ConnectionEndpoints[1] = model.ConnectionEndpoints[1], model.ConnectionEndpoints[0]
	svc.ResumeOrphanedTasks()
	if !svc.taskTracker.Wait(5 * time.Second) {
		t.Fatal("resumed polling did not finish")
	}
	if status, msg := taskStatusErr(t, conn, id); status != "succeeded" {
		t.Fatalf("resume status=%q error=%q", status, msg)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if len(mock.violations) != 0 || len(mock.submits) != 0 || mock.owners["up-123"].polls != 2 {
		t.Fatalf("resume must query only original a/key2, without resubmit: violations=%v submits=%d polls=%d", mock.violations, len(mock.submits), mock.owners["up-123"].polls)
	}
	assertOps(t, svc, "SettleTx")
}

func TestAgnesPoolVideoResumeRejectsRemovedKeyWithoutCrossAccountRequest(t *testing.T) {
	mock, a, b := newAgnesPoolUpstream(t)
	model := agnesPoolModel(t, a, b)
	conn, svc := newAgnesPoolHarness(t, model)
	mock.owners["up-123"] = &agnesPoolOwner{endpoint: "a", key: "test-key-a2"}
	id := insertOrphan(t, conn, models.UpstreamFingerprint(a.URL, "test-key-a2"))
	// 仍然有相同地址的其它 Key 和其它地址，但原账号已被删除，不能偷偷切账号。
	model.ConnectionEndpoints[0].APIKeys = []string{"test-key-a1"}
	svc.ResumeOrphanedTasks()
	if !svc.taskTracker.Wait(5 * time.Second) {
		t.Fatal("removed-key recovery did not finish")
	}
	if status, msg := taskStatusErr(t, conn, id); status != "failed" || !strings.Contains(msg, "上游配置已变更") || !strings.Contains(msg, "up-123") {
		t.Fatalf("removed key: status=%q error=%q", status, msg)
	}
	mock.mu.Lock()
	defer mock.mu.Unlock()
	if mock.requests != 0 {
		t.Fatalf("removed key must fail locally before any upstream request, got %d requests", mock.requests)
	}
	assertOps(t, svc, "RefundTx")
}
