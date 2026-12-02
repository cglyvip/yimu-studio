package agent

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// insertRoleTestModels 造三个模型：两个文本（一个停用）和一个图片模型。
func insertRoleTestModels(t *testing.T, conn *sql.DB) {
	t.Helper()
	for _, m := range []struct {
		id      string
		typ     string
		enabled int
	}{
		{"model-a", "text", 1},
		{"model-b", "text", 0},
		{"model-img", "image", 1},
	} {
		if _, err := conn.Exec(`INSERT INTO model_configs (type, name, model_id, base_path, request_template, enabled)
			VALUES (?,?,?,?,?,?)`, m.typ, m.id, m.id, "/v1/chat/completions", "{}", m.enabled); err != nil {
			t.Fatalf("seed model %s: %v", m.id, err)
		}
	}
}

func roleSettingsRepo(t *testing.T, conn *sql.DB) RoleSettingsRepo {
	t.Helper()
	repo, ok := NewBackboneRepo(conn).(RoleSettingsRepo)
	if !ok {
		t.Fatal("sqlite backbone repo 应实现 RoleSettingsRepo")
	}
	return repo
}

func roleRow(t *testing.T, conn *sql.DB, role string) (modelName string, temperature float64, maxTokens, active, overridden int) {
	t.Helper()
	err := conn.QueryRow(`SELECT model_name, temperature, max_tokens, is_active, model_name_overridden
		FROM agent_backbone_models WHERE role=? ORDER BY is_active DESC, sort_weight DESC, id ASC LIMIT 1`, role).
		Scan(&modelName, &temperature, &maxTokens, &active, &overridden)
	if err != nil {
		t.Fatalf("读 %s 行: %v", role, err)
	}
	return
}

// 绑定已有文本模型时只改这一行；空角色绑定会新建一行，并标记 model_name_overridden。
func TestRoleSettingsUpdateBindsTextModel(t *testing.T) {
	conn := openTestDB(t)
	insertRoleTestModels(t, conn)
	repo := roleSettingsRepo(t, conn)
	ctx := context.Background()

	if err := repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{
		{Role: RoleSubagentVision, ModelName: strPtr("model-a"), Temperature: f64Ptr(0.2), MaxTokens: intPtr(2048)},
	}); err != nil {
		t.Fatalf("UpdateRoleSettings: %v", err)
	}
	name, temp, maxTokens, active, overridden := roleRow(t, conn, RoleSubagentVision)
	if name != "model-a" || temp != 0.2 || maxTokens != 2048 || active != 1 || overridden != 1 {
		t.Fatalf("行不符: name=%q temp=%v max=%d active=%d overridden=%d", name, temp, maxTokens, active, overridden)
	}

	list, err := repo.ListRoleSettings(ctx)
	if err != nil {
		t.Fatalf("ListRoleSettings: %v", err)
	}
	var found *AgentRoleSettings
	for i := range list {
		if list[i].Role == RoleSubagentVision {
			found = &list[i]
		}
	}
	if found == nil || !found.Bound || found.ModelName != "model-a" || found.Temperature != 0.2 || found.MaxTokens != 2048 {
		t.Fatalf("列表未反映绑定: %+v", list)
	}
}

// 图片模型、停用文本模型、不存在的模型都不能绑定；事务回滚，已处理角色不落库。
func TestRoleSettingsRejectsInvalidModelAtomically(t *testing.T) {
	conn := openTestDB(t)
	insertRoleTestModels(t, conn)
	repo := roleSettingsRepo(t, conn)
	ctx := context.Background()
	if err := repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{{Role: RolePlanner, ModelName: strPtr("model-a")}}); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		modelID string
	}{
		{"图片模型", "model-img"},
		{"停用模型", "model-b"},
		{"不存在", "ghost"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{
				{Role: RoleSubagentVideo, ModelName: strPtr("model-a")},
				{Role: RoleSubagentVision, ModelName: strPtr(tc.modelID)},
			})
			var rse *RoleSettingsError
			if !errors.As(err, &rse) || rse.Role != RoleSubagentVision || rse.Field != "modelId" {
				t.Fatalf("want RoleSettingsError(modelId), got %v", err)
			}
			// 第一个角色必须回滚。
			var n int
			if err := conn.QueryRow(`SELECT COUNT(*) FROM agent_backbone_models WHERE role=?`, RoleSubagentVideo).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Fatalf("事务应回滚，subagent_video 却有 %d 行", n)
			}
		})
	}
}

// 清空绑定 = 让该角色所有行失效；参数保留，之后重新绑定不传参数时沿用。
func TestRoleSettingsClearKeepsParameters(t *testing.T) {
	conn := openTestDB(t)
	insertRoleTestModels(t, conn)
	repo := roleSettingsRepo(t, conn)
	bb := NewBackboneRepo(conn)
	ctx := context.Background()

	if err := repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{
		{Role: RolePlanner, ModelName: strPtr("model-a"), Temperature: f64Ptr(0.4), MaxTokens: intPtr(1024)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{{Role: RolePlanner, ModelName: strPtr("")}}); err != nil {
		t.Fatalf("清空绑定: %v", err)
	}
	_, temp, maxTokens, active, _ := roleRow(t, conn, RolePlanner)
	if active != 0 || temp != 0.4 || maxTokens != 1024 {
		t.Fatalf("清空应只失效并保留参数: active=%d temp=%v max=%d", active, temp, maxTokens)
	}
	if _, err := bb.GetActiveByRole(RolePlanner); !errors.Is(err, ErrNoActiveBackbone) {
		t.Fatalf("清空后 GetActiveByRole 应返回 ErrNoActiveBackbone，得到 %v", err)
	}

	list, err := repo.ListRoleSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.Role == RolePlanner && s.Bound {
			t.Fatalf("清空后不应出现在生效列表: %+v", s)
		}
	}

	// 重新绑定，不传参数：保留原参数。
	if err := repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{{Role: RolePlanner, ModelName: strPtr("model-a")}}); err != nil {
		t.Fatalf("重新绑定: %v", err)
	}
	name, temp, maxTokens, active, _ := roleRow(t, conn, RolePlanner)
	if name != "model-a" || active != 1 || temp != 0.4 || maxTokens != 1024 {
		t.Fatalf("重新绑定应保留参数: name=%q active=%d temp=%v max=%d", name, active, temp, maxTokens)
	}
}

// 只给参数不给绑定：未绑定角色报错；已绑定角色只改参数。
func TestRoleSettingsParamsRequireBinding(t *testing.T) {
	conn := openTestDB(t)
	insertRoleTestModels(t, conn)
	repo := roleSettingsRepo(t, conn)
	ctx := context.Background()

	err := repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{{Role: RoleUtility, Temperature: f64Ptr(0.5)}})
	var rse *RoleSettingsError
	if !errors.As(err, &rse) || rse.Field != "modelId" {
		t.Fatalf("未绑定角色只设参数应报 RoleSettingsError(modelId)，got %v", err)
	}

	if err := repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{{Role: RolePlanner, ModelName: strPtr("model-a")}}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{{Role: RolePlanner, Temperature: f64Ptr(0.9)}}); err != nil {
		t.Fatalf("已绑定角色改参数: %v", err)
	}
	_, temp, _, _, _ := roleRow(t, conn, RolePlanner)
	if temp != 0.9 {
		t.Fatalf("温度未更新: %v", temp)
	}

	// 清空绑定同时改参数是矛盾请求。
	err = repo.UpdateRoleSettings(ctx, []AgentRoleUpdate{{Role: RolePlanner, ModelName: strPtr(""), Temperature: f64Ptr(0.1)}})
	if !errors.As(err, &rse) {
		t.Fatalf("清空绑定同时改参数应报错，got %v", err)
	}
}

func TestRoleSettingsRejectsUnknownRole(t *testing.T) {
	conn := openTestDB(t)
	repo := roleSettingsRepo(t, conn)
	err := repo.UpdateRoleSettings(context.Background(), []AgentRoleUpdate{{Role: "hacker", ModelName: strPtr("model-a")}})
	var rse *RoleSettingsError
	if !errors.As(err, &rse) || rse.Field != "role" {
		t.Fatalf("未知角色应报 RoleSettingsError(role)，got %v", err)
	}
}

func strPtr(s string) *string   { return &s }
func f64Ptr(f float64) *float64 { return &f }
