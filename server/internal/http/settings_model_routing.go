package http

import (
	"encoding/json"
	"strings"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

type modelRoutingStore interface {
	UpdateModelRouting(models.ModelConfig, bool, bool, bool) error
}

func (h *modelSettingsHandler) prepareRoutingPatch(m *models.ModelConfig, p ModelPatch, legacy *upstreamWrite) (next models.ModelConfig, store modelRoutingStore, err error) {
	next = *m
	if len(p.ConnectionID) == 0 && p.UpstreamModelID == nil && p.customModelProtocol.empty() {
		if legacy != nil && m.ConnectionID != "" && legacy.baseURL != "" {
			err = scValidation("upstream", "请先解除此模型绑定的 API 连接")
		}
		return
	}
	store, ok := h.d.Models.(modelRoutingStore)
	if !ok {
		return next, nil, scValidation("connectionId", "当前版本不支持修改模型连接")
	}
	if len(p.ConnectionID) > 0 {
		next.ConnectionID = ""
		if err := json.Unmarshal(p.ConnectionID, &next.ConnectionID); err != nil {
			return next, nil, scValidation("connectionId", "无效的 API 连接")
		}
		if err := h.validateConnectionID(next.ConnectionID); err != nil {
			return next, nil, err
		}
	}
	if legacy != nil {
		next.UpstreamBaseURL, next.UpstreamAPIKey = legacy.baseURL, legacy.apiKey
	}
	if next.ConnectionID != "" && next.HasOwnUpstream() {
		return next, nil, scValidation("connectionId", "请选择 API 连接或独立上游中的一种")
	}
	if p.UpstreamModelID != nil || !p.customModelProtocol.empty() {
		if !m.UserCreated {
			return next, nil, scValidation("source", "只有自定义模型可以修改上游模型 ID 或协议")
		}
		if len(p.UISchema) > 0 && len(p.UISchemaDefaults) > 0 {
			return next, nil, scValidation("uiSchema", "请分别保存协议与参数默认值")
		}
		if p.UpstreamModelID != nil {
			next.UpstreamModelID = strings.TrimSpace(*p.UpstreamModelID)
			if !validCustomModelID(next.UpstreamModelID) {
				return next, nil, scValidation("upstreamModelId", "请输入有效的上游模型 ID")
			}
			if len(p.RequestTemplate) == 0 && next.UpstreamModelID != m.WireModelID() && !m.UsesFishAudioTTS() {
				raw, err := cloneRequestTemplate(m.RequestTemplate, m.WireModelID(), next.UpstreamModelID)
				if err != nil {
					return next, nil, scValidation("requestTemplate", "请同时更新自定义请求模板中的模型 ID")
				}
				next.RequestTemplate = raw
			}
		}
		if err := p.customModelProtocol.apply(&next); err != nil {
			return next, nil, err
		}
	}
	return next, store, nil
}
