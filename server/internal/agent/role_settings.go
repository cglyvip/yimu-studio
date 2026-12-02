package agent

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Agent 角色模型设置：每个角色最多一条生效行（is_active=1），行的 model_name 是
// model_configs.model_id（本地模型标识），temperature / max_tokens 是角色级参数。
// 这里只读写 agent_backbone_models，不碰 model_configs 的密钥等字段。

// AgentRoleNames 是允许配置的角色，顺序即设置页展示顺序。
var AgentRoleNames = []string{
	RolePlanner,
	RoleSubagentVision,
	RoleSubagentVideo,
	RoleSubagentAudio,
	RoleUtility,
}

// agentRoleAliases 是新建角色行时用的展示别名，与内置种子保持一致。
var agentRoleAliases = map[string]string{
	RolePlanner:        "主Agent",
	RoleSubagentVision: "子Agent分析图片",
	RoleSubagentVideo:  "子Agent分析视频",
	RoleSubagentAudio:  "子Agent分析音频",
	RoleUtility:        "上下文自动压缩",
}

// IsAgentRole 判断角色名是否受支持。
func IsAgentRole(role string) bool {
	_, ok := agentRoleAliases[role]
	return ok
}

// AgentRoleSettings 是某个角色当前的生效绑定；Bound=false 时其余字段无意义。
type AgentRoleSettings struct {
	Role        string
	ModelName   string
	Temperature float64
	MaxTokens   int
	Bound       bool
}

// AgentRoleUpdate 是一次角色更新：ModelName 为 nil 表示不改绑定，指向空串表示清空绑定；
// Temperature / MaxTokens 为 nil 表示保留现值。
type AgentRoleUpdate struct {
	Role        string
	ModelName   *string
	Temperature *float64
	MaxTokens   *int
}

// RoleSettingsError 是面向用户的校验错误，HTTP 层映射为 400。
type RoleSettingsError struct {
	Role    string
	Field   string
	Message string
}

func (e *RoleSettingsError) Error() string { return e.Message }

// RoleSettingsRepo 是角色模型设置需要的读写能力，由 sqliteBackboneRepo 实现。
// 单独成接口，避免给 BackboneRepo 增加方法、影响既有实现与测试桩。
type RoleSettingsRepo interface {
	ListRoleSettings(ctx context.Context) ([]AgentRoleSettings, error)
	UpdateRoleSettings(ctx context.Context, updates []AgentRoleUpdate) error
}

func roleSettingsErrorf(role, field, format string, args ...any) *RoleSettingsError {
	return &RoleSettingsError{Role: role, Field: field, Message: fmt.Sprintf(format, args...)}
}

// ListRoleSettings 返回每个角色的生效绑定，按角色名去重（同角色多行时取生效且权重最高的一行）。
func (r *sqliteBackboneRepo) ListRoleSettings(ctx context.Context) ([]AgentRoleSettings, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT role, model_name, temperature, max_tokens
		FROM agent_backbone_models
		WHERE is_active=1
		ORDER BY role ASC, sort_weight DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	seen := make(map[string]bool, len(AgentRoleNames))
	out := make([]AgentRoleSettings, 0, len(AgentRoleNames))
	for rows.Next() {
		var s AgentRoleSettings
		if err := rows.Scan(&s.Role, &s.ModelName, &s.Temperature, &s.MaxTokens); err != nil {
			return nil, err
		}
		if seen[s.Role] {
			continue
		}
		seen[s.Role] = true
		s.Bound = true
		out = append(out, s)
	}
	return out, rows.Err()
}

// UpdateRoleSettings 在一个事务里按顺序应用更新：任一角色校验或写入失败，整批回滚。
func (r *sqliteBackboneRepo) UpdateRoleSettings(ctx context.Context, updates []AgentRoleUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, u := range updates {
		if err := applyRoleUpdate(ctx, tx, u); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func applyRoleUpdate(ctx context.Context, tx *sql.Tx, u AgentRoleUpdate) error {
	if !IsAgentRole(u.Role) {
		return roleSettingsErrorf(u.Role, "role", "未知的 Agent 角色 %q", u.Role)
	}
	if u.ModelName == nil && u.Temperature == nil && u.MaxTokens == nil {
		return roleSettingsErrorf(u.Role, "role", "没有要修改的字段")
	}

	var id int64
	var active int
	err := tx.QueryRowContext(ctx, `SELECT id, is_active FROM agent_backbone_models
		WHERE role=? ORDER BY is_active DESC, sort_weight DESC, id ASC LIMIT 1`, u.Role).Scan(&id, &active)
	if errors.Is(err, sql.ErrNoRows) {
		id, active = 0, 0
	} else if err != nil {
		return err
	}

	// 清空绑定：让该角色所有行失效，参数保留，之后重新绑定可沿用。
	if u.ModelName != nil && *u.ModelName == "" {
		if u.Temperature != nil || u.MaxTokens != nil {
			return roleSettingsErrorf(u.Role, "modelId", "清空模型绑定时不能同时修改角色参数")
		}
		if id == 0 || active == 0 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE agent_backbone_models SET is_active=0 WHERE role=?`, u.Role)
		return err
	}

	if u.ModelName != nil {
		if err := validateRoleModel(ctx, tx, u.Role, *u.ModelName); err != nil {
			return err
		}
		if id == 0 {
			res, err := tx.ExecContext(ctx, `INSERT INTO agent_backbone_models
				(alias, provider, model_name, role, is_active, sort_weight, model_name_overridden)
				VALUES (?, 'openai', ?, ?, 1, 0, 1)`, agentRoleAliases[u.Role], *u.ModelName, u.Role)
			if err != nil {
				return err
			}
			if id, err = res.LastInsertId(); err != nil {
				return err
			}
		} else {
			// 用户显式选择：标记 overridden，内置数据升级时不覆盖（见 agentseed）。
			if _, err := tx.ExecContext(ctx, `UPDATE agent_backbone_models
				SET model_name=?, model_name_overridden=1, is_active=1 WHERE id=?`, *u.ModelName, id); err != nil {
				return err
			}
		}
	} else if id == 0 || active == 0 {
		return roleSettingsErrorf(u.Role, "modelId", "该角色还没有绑定模型，不能单独设置参数")
	}

	if u.Temperature != nil || u.MaxTokens != nil {
		sets := make([]string, 0, 2)
		args := make([]any, 0, 3)
		if u.Temperature != nil {
			sets = append(sets, "temperature=?")
			args = append(args, *u.Temperature)
		}
		if u.MaxTokens != nil {
			sets = append(sets, "max_tokens=?")
			args = append(args, *u.MaxTokens)
		}
		args = append(args, id)
		if _, err := tx.ExecContext(ctx,
			`UPDATE agent_backbone_models SET `+strings.Join(sets, ", ")+` WHERE id=?`, args...); err != nil {
			return err
		}
	}
	return nil
}

// validateRoleModel 要求 modelId 是已存在、已启用、类型为 text 的本地模型。
func validateRoleModel(ctx context.Context, tx *sql.Tx, role, modelID string) error {
	var typ string
	var enabled int
	err := tx.QueryRowContext(ctx, `SELECT type, enabled FROM model_configs WHERE model_id=?`, modelID).
		Scan(&typ, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return roleSettingsErrorf(role, "modelId", "模型 %q 不存在", modelID)
	}
	if err != nil {
		return err
	}
	if typ != "text" {
		return roleSettingsErrorf(role, "modelId", "Agent 角色只能绑定文本模型（%q 是 %s 模型）", modelID, typ)
	}
	if enabled == 0 {
		return roleSettingsErrorf(role, "modelId", "模型 %q 已停用，请先在模型中心启用", modelID)
	}
	return nil
}
