package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	nethttp "net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/agent"
)

// Agent 角色模型设置：GET/PUT /api/v1/settings/agent-models。
// 契约：{"roles":[{role, modelId, temperature, maxOutputTokens}]}；PUT 按 role 部分更新，
// modelId 为 model_configs.model_id，null 清空绑定；数字字段省略或 null 保留现值。

// agentRoleState 是一条角色配置视图。只暴露模型标识与角色参数，不含任何上游地址/密钥。
type agentRoleState struct {
	Role            string   `json:"role"`
	ModelID         *string  `json:"modelId"`
	Temperature     *float64 `json:"temperature"`
	MaxOutputTokens *int     `json:"maxOutputTokens"`
}

// agentRoleChange 是一条角色更新：ModelName 为 nil 表示不改绑定，指向空串表示清空绑定。
type agentRoleChange struct {
	Role            string
	ModelName       *string
	Temperature     *float64
	MaxOutputTokens *int
}

// errAgentRoleUnsupported 表示当前仓库没有实现角色模型设置（路由不注册，正常走不到）。
var errAgentRoleUnsupported = errors.New("agent: 当前仓库不支持 Agent 角色模型设置")

// agentRoleService 是角色模型设置的读写能力；d.Agent 不提供时对应路由不注册。
type agentRoleService interface {
	ListAgentRoles(ctx context.Context) ([]agentRoleState, error)
	UpdateAgentRoles(ctx context.Context, changes []agentRoleChange) ([]agentRoleState, error)
}

func init() {
	settingsRouteRegistrars = append(settingsRouteRegistrars, registerAgentModelSettings)
}

func registerAgentModelSettings(r chi.Router, d SettingsCenterDeps) {
	svc, ok := d.Agent.(agentRoleService)
	if !ok {
		return
	}
	h := &agentModelSettingsHandler{svc: svc}
	r.Get("/agent-models", h.get)
	r.Put("/agent-models", h.put)
}

type agentModelSettingsHandler struct {
	svc agentRoleService
}

func (h *agentModelSettingsHandler) get(w nethttp.ResponseWriter, r *nethttp.Request) {
	roles, err := h.svc.ListAgentRoles(r.Context())
	if err != nil {
		scWriteError(w, err)
		return
	}
	writeJSON(w, nethttp.StatusOK, map[string]any{"roles": roles})
}

// agentModelsPutBody 的 modelId 用 json.RawMessage 区分「缺省 = 不改」与「null = 清空」。
type agentModelsPutBody struct {
	Roles []agentModelsPutRole `json:"roles"`
}

type agentModelsPutRole struct {
	Role            string          `json:"role"`
	ModelID         json.RawMessage `json:"modelId"`
	Temperature     *float64        `json:"temperature"`
	MaxOutputTokens *int            `json:"maxOutputTokens"`
}

func (h *agentModelSettingsHandler) put(w nethttp.ResponseWriter, r *nethttp.Request) {
	var body agentModelsPutBody
	if err := scDecodeStrict(w, r, &body); err != nil {
		scWriteError(w, err)
		return
	}
	if len(body.Roles) == 0 {
		scWriteError(w, scValidation("roles", "至少需要一个角色"))
		return
	}

	changes := make([]agentRoleChange, 0, len(body.Roles))
	index := make(map[string]int, len(body.Roles))
	for i, e := range body.Roles {
		field := func(name string) string { return fmt.Sprintf("roles[%d].%s", i, name) }
		if !agent.IsAgentRole(e.Role) {
			scWriteError(w, scValidation(field("role"), "未知的 Agent 角色"))
			return
		}
		if _, dup := index[e.Role]; dup {
			scWriteError(w, scValidation(field("role"), "同一角色不能重复出现"))
			return
		}
		index[e.Role] = i

		modelName, err := parseAgentModelID(e.ModelID, field("modelId"))
		if err != nil {
			scWriteError(w, err)
			return
		}
		if e.Temperature != nil && (*e.Temperature < 0 || *e.Temperature > 2) {
			scWriteError(w, scValidation(field("temperature"), "temperature 需在 0 到 2 之间"))
			return
		}
		if e.MaxOutputTokens != nil && (*e.MaxOutputTokens < 1 || *e.MaxOutputTokens > 1_000_000) {
			scWriteError(w, scValidation(field("maxOutputTokens"), "maxOutputTokens 需在 1 到 1000000 之间"))
			return
		}
		if modelName == nil && e.Temperature == nil && e.MaxOutputTokens == nil {
			scWriteError(w, scValidation(fmt.Sprintf("roles[%d]", i), "没有要修改的字段"))
			return
		}
		changes = append(changes, agentRoleChange{
			Role:            e.Role,
			ModelName:       modelName,
			Temperature:     e.Temperature,
			MaxOutputTokens: e.MaxOutputTokens,
		})
	}

	roles, err := h.svc.UpdateAgentRoles(r.Context(), changes)
	if err != nil {
		var rse *agent.RoleSettingsError
		if errors.As(err, &rse) {
			f := rse.Field
			if i, ok := index[rse.Role]; ok && f != "" {
				f = fmt.Sprintf("roles[%d].%s", i, f)
			}
			err = scValidation(f, rse.Message)
		}
		scWriteError(w, err)
		return
	}
	writeJSON(w, nethttp.StatusOK, map[string]any{"roles": roles})
}

// parseAgentModelID 归一化 modelId：缺省 → nil（不改），null → 空串（清空），字符串 → 绑定。
func parseAgentModelID(raw json.RawMessage, field string) (*string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if strings.TrimSpace(string(raw)) == "null" {
		empty := ""
		return &empty, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, scValidation(field, "modelId 必须是字符串或 null")
	}
	if strings.TrimSpace(s) == "" {
		return nil, scValidation(field, "modelId 不能为空字符串；清空绑定请传 null")
	}
	return &s, nil
}

// ListAgentRoles 返回五个角色的当前配置（固定顺序，未绑定角色 modelId 为 null）。
func (a *backboneAgentModels) ListAgentRoles(ctx context.Context) ([]agentRoleState, error) {
	if a.roles == nil {
		return nil, errAgentRoleUnsupported
	}
	list, err := a.roles.ListRoleSettings(ctx)
	if err != nil {
		return nil, err
	}
	byRole := make(map[string]agent.AgentRoleSettings, len(list))
	for _, s := range list {
		byRole[s.Role] = s
	}
	out := make([]agentRoleState, 0, len(agent.AgentRoleNames))
	for _, role := range agent.AgentRoleNames {
		st := agentRoleState{Role: role}
		if s, ok := byRole[role]; ok && s.Bound && s.ModelName != "" {
			modelID := s.ModelName
			st.ModelID = &modelID
			// 0 与 agent.buildModel 的 intPtr/float32Ptr 语义一致：表示未设置。
			if s.Temperature != 0 {
				t := s.Temperature
				st.Temperature = &t
			}
			if s.MaxTokens != 0 {
				m := s.MaxTokens
				st.MaxOutputTokens = &m
			}
		}
		out = append(out, st)
	}
	return out, nil
}

// UpdateAgentRoles 原子应用一批角色更新，成功后返回完整的五角色视图。
func (a *backboneAgentModels) UpdateAgentRoles(ctx context.Context, changes []agentRoleChange) ([]agentRoleState, error) {
	if a.roles == nil {
		return nil, errAgentRoleUnsupported
	}
	updates := make([]agent.AgentRoleUpdate, 0, len(changes))
	for _, c := range changes {
		updates = append(updates, agent.AgentRoleUpdate{
			Role:        c.Role,
			ModelName:   c.ModelName,
			Temperature: c.Temperature,
			MaxTokens:   c.MaxOutputTokens,
		})
	}
	if err := a.roles.UpdateRoleSettings(ctx, updates); err != nil {
		return nil, err
	}
	return a.ListAgentRoles(ctx)
}
