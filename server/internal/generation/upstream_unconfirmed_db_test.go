package generation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// 用事务内的退款记录验证原子性；桌面计费本身是空实现，不能只看进程内调用次数。
type unconfirmedTxBilling struct {
	*billingSpy
	refundErr error
}

func (b *unconfirmedTxBilling) RefundTx(ctx context.Context, tx *sql.Tx, _ int64, taskID, frozen int64, note string) (BillingResult, error) {
	b.record(billingCall{Op: "RefundTx", TaskID: taskID, Frozen: frozen})
	res, err := tx.ExecContext(ctx, `INSERT INTO unconfirmed_test_refunds (task_id, amount, note)
		SELECT id, ?, ? FROM generation_tasks WHERE id=? AND status='failed'`, frozen, note, taskID)
	if err != nil {
		return BillingResult{}, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return BillingResult{}, fmt.Errorf("refund must observe failed task in same transaction: rows=%d err=%v", n, err)
	}
	return BillingResult{}, b.refundErr
}

type unconfirmedResumeHarness struct {
	db       *sql.DB
	svc      *Service
	model    *models.ModelConfig
	upstream *agnesPoolUpstream
	billing  *unconfirmedTxBilling
}

func newUnconfirmedResumeHarness(t *testing.T) *unconfirmedResumeHarness {
	t.Helper()
	mock, a, b := newAgnesPoolUpstream(t)
	model := agnesPoolModel(t, a, b)
	model.ConnectionFreeTrialConfirmed = false
	conn, svc := newAgnesPoolHarness(t, model)
	if _, err := conn.Exec(`CREATE TABLE unconfirmed_test_refunds (task_id INTEGER PRIMARY KEY, amount INTEGER NOT NULL, note TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	billing := &unconfirmedTxBilling{billingSpy: spyOf(svc)}
	svc.billing = billing
	return &unconfirmedResumeHarness{db: conn, svc: svc, model: model, upstream: mock, billing: billing}
}

func (h *unconfirmedResumeHarness) assertCounts(t *testing.T, taskID int64, want int) {
	t.Helper()
	var refunds, amount, outbox int
	if err := h.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(amount), 0) FROM unconfirmed_test_refunds WHERE task_id=?`, taskID).Scan(&refunds, &amount); err != nil {
		t.Fatal(err)
	}
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM generation_sink_outbox WHERE task_id=?`, taskID).Scan(&outbox); err != nil {
		t.Fatal(err)
	}
	if refunds != want || amount != 40*want || outbox != want {
		t.Fatalf("refunds=%d amount=%d outbox=%d, want %d atomic terminal outcome(s)", refunds, amount, outbox, want)
	}
}

func (h *unconfirmedResumeHarness) assertNoRequests(t *testing.T) {
	t.Helper()
	if !h.svc.taskTracker.Wait(5 * time.Second) {
		t.Fatal("unexpected polling did not finish")
	}
	h.upstream.mu.Lock()
	defer h.upstream.mu.Unlock()
	if h.upstream.requests != 0 {
		t.Fatalf("unconfirmed connection must make zero upstream requests, got %d", h.upstream.requests)
	}
}

func insertUnconfirmedOrphan(t *testing.T, h *unconfirmedResumeHarness, fingerprint, status string) int64 {
	t.Helper()
	id := insertOrphan(t, h.db, fingerprint)
	if _, err := h.db.Exec(`UPDATE generation_tasks SET status=?, sink='{"kind":"canvas_node","nodeId":"n"}',
		input='{"inputs":{"prompt":"local test"},"note":"视频生成"}' WHERE id=?`, status, id); err != nil {
		t.Fatal(err)
	}
	return id
}

// 原账号还在但免费条件未确认：所有在途状态（含旧无指纹任务）本地失败、退款且通知发起方。
// 原账号已不在则保留路由变更原因，两种情况都不能重提或拿其它账号去查。
func TestResumeUnconfirmedAgnesTerminatesLocally(t *testing.T) {
	for _, tc := range []struct {
		name, status, change string
	}{
		{"matching_processing", "processing", ""},
		{"matching_running", "running", ""},
		{"matching_settling", "settling", ""},
		{"legacy_no_fingerprint", "processing", "legacy"},
		{"removed_key", "processing", "key"},
		{"removed_endpoint", "processing", "endpoint"},
		{"empty_pool", "processing", "empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newUnconfirmedResumeHarness(t)
			fp := models.UpstreamFingerprint(h.model.ConnectionEndpoints[0].BaseURL, "test-key-a2")
			switch tc.change {
			case "legacy":
				fp = ""
			case "key":
				h.model.ConnectionEndpoints[0].APIKeys = []string{"test-key-a1"}
			case "endpoint":
				h.model.ConnectionEndpoints = h.model.ConnectionEndpoints[1:]
			case "empty":
				h.model.ConnectionEndpoints = nil
			}
			id := insertUnconfirmedOrphan(t, h, fp, tc.status)
			h.svc.ResumeOrphanedTasks()
			status, msg := taskStatusErr(t, h.db, id)
			want := models.ErrConnectionFreeTrialUnconfirmed.Error() + "，已停止查询并退款（上游任务 ID：up-123）"
			if tc.change == "key" || tc.change == "endpoint" || tc.change == "empty" {
				want = upstreamChangedMessage("up-123")
			}
			if status != "failed" || msg != want {
				t.Fatalf("status=%q error=%q, want failed/%q", status, msg, want)
			}
			if _, lease := taskState(t, h.db, id); lease != 4 {
				t.Fatalf("failure must acquire a fresh fenced lease, got %d", lease)
			}
			h.assertCounts(t, id, 1)
			var payload string
			if err := h.db.QueryRow(`SELECT payload FROM generation_sink_outbox WHERE task_id=?`, id).Scan(&payload); err != nil {
				t.Fatal(err)
			}
			var result outboxPayload
			if err := json.Unmarshal([]byte(payload), &result); err != nil || result.Err != want || strings.Contains(payload, "test-key-") {
				t.Fatalf("outbox must contain local failure, without credentials: %s err=%v", payload, err)
			}
			// 重复恢复、旧执行者成功/失败写回都不允许再次动钱或覆盖终态。
			h.svc.ResumeOrphanedTasks()
			if won, err := h.svc.finishFailureTx(context.Background(), id, 3, "stale failure", ""); err != nil || won {
				t.Fatalf("stale failure must lose: won=%v err=%v", won, err)
			}
			if won, err := h.svc.finishSuccessTx(context.Background(), id, 3, finishOutcome{output: json.RawMessage(`{}`)}); err != nil || won {
				t.Fatalf("stale success must lose: won=%v err=%v", won, err)
			}
			h.assertCounts(t, id, 1)
			if ops := h.billing.ops(); len(ops) != 1 || ops[0].Op != "RefundTx" || ops[0].Frozen != 40 {
				t.Fatalf("terminal outcome must refund exactly once: %+v", ops)
			}
			if status, errMsg := taskStatusErr(t, h.db, id); status != "failed" || errMsg != want {
				t.Fatalf("stale writer changed outcome: status=%q error=%q", status, errMsg)
			}
			h.assertNoRequests(t)
		})
	}
}

// 状态、退款和外发箱任一环节失败必须一同回滚；下轮接管成功时只能提交一笔退款。
func TestResumeUnconfirmedAgnesRollbackIsAtomic(t *testing.T) {
	for _, failure := range []string{"refund", "outbox"} {
		t.Run(failure, func(t *testing.T) {
			h := newUnconfirmedResumeHarness(t)
			fp := models.UpstreamFingerprint(h.model.ConnectionEndpoints[0].BaseURL, "test-key-a2")
			id := insertUnconfirmedOrphan(t, h, fp, "processing")
			if failure == "refund" {
				h.billing.refundErr = errors.New("injected refund failure after transactional insert")
			} else if _, err := h.db.Exec(`CREATE TRIGGER reject_unconfirmed_outbox BEFORE INSERT ON generation_sink_outbox
				BEGIN SELECT RAISE(ABORT, 'injected outbox failure'); END`); err != nil {
				t.Fatal(err)
			}
			h.svc.ResumeOrphanedTasks()
			if status, msg := taskStatusErr(t, h.db, id); status != "processing" || msg != "" {
				t.Fatalf("failed terminal transaction must roll back task: status=%q error=%q", status, msg)
			}
			if _, lease := taskState(t, h.db, id); lease != 4 {
				t.Fatalf("takeover remains fenced even when terminal transaction rolls back: lease=%d", lease)
			}
			h.assertCounts(t, id, 0)
			h.assertNoRequests(t)
			h.billing.refundErr = nil
			if failure == "outbox" {
				if _, err := h.db.Exec(`DROP TRIGGER reject_unconfirmed_outbox`); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.db.Exec(`UPDATE generation_tasks SET heartbeat_at=datetime('now','-1 hours') WHERE id=?`, id); err != nil {
				t.Fatal(err)
			}
			h.svc.ResumeOrphanedTasks()
			if status, msg := taskStatusErr(t, h.db, id); status != "failed" || !strings.Contains(msg, models.ErrConnectionFreeTrialUnconfirmed.Error()) {
				t.Fatalf("retry takeover must terminate locally: status=%q error=%q", status, msg)
			}
			h.svc.ResumeOrphanedTasks()
			h.assertCounts(t, id, 1)
			if ops := h.billing.ops(); len(ops) != 2 || ops[0].Op != "RefundTx" || ops[1].Op != "RefundTx" {
				t.Fatalf("want one rolled-back and one committed refund attempt, got %+v", ops)
			}
			h.assertNoRequests(t)
		})
	}
}

// 候选行扫描后原 owner 恢复心跳的竞态：CAS 输者不得退款或通知，哪怕连接未确认。
type unconfirmedRefreshBeforeClaim struct {
	Repository
	db *sql.DB
}

func (r unconfirmedRefreshBeforeClaim) ClaimStaleRunning(taskID int64, instance string, staleSec int) (int64, bool, error) {
	if _, err := r.db.Exec(`UPDATE generation_tasks SET owner_instance='live-owner', heartbeat_at=CURRENT_TIMESTAMP,
		lease_version=lease_version+1 WHERE id=?`, taskID); err != nil {
		return 0, false, err
	}
	return r.Repository.ClaimStaleRunning(taskID, instance, staleSec)
}

func TestResumeUnconfirmedAgnesDoesNotRefundWithoutLease(t *testing.T) {
	for _, racing := range []bool{false, true} {
		t.Run(fmt.Sprintf("refresh_after_scan_%t", racing), func(t *testing.T) {
			h := newUnconfirmedResumeHarness(t)
			fp := models.UpstreamFingerprint(h.model.ConnectionEndpoints[0].BaseURL, "test-key-a2")
			id := insertUnconfirmedOrphan(t, h, fp, "processing")
			wantLease := int64(3)
			if racing {
				h.svc.repo = unconfirmedRefreshBeforeClaim{Repository: h.svc.repo, db: h.db}
				wantLease = 4
			} else if _, err := h.db.Exec(`UPDATE generation_tasks SET heartbeat_at=CURRENT_TIMESTAMP WHERE id=?`, id); err != nil {
				t.Fatal(err)
			}
			h.svc.ResumeOrphanedTasks()
			if status, lease := taskState(t, h.db, id); status != "processing" || lease != wantLease {
				t.Fatalf("active task must remain untouched: status=%q lease=%d", status, lease)
			}
			h.assertCounts(t, id, 0)
			if ops := h.billing.ops(); len(ops) != 0 {
				t.Fatalf("CAS loser must not touch billing: %+v", ops)
			}
			h.assertNoRequests(t)
		})
	}
}
