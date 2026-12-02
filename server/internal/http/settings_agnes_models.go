package http

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// Agnes 免费档的三个模型。国内站与国际站的 Key 不通用，因此同一组模型的三个行会分别绑定
// 到各自的预设连接；这里只放与地区无关的模型定义。
const (
	agnesTextModelID  = "agnes-3.0-flash"
	agnesImageModelID = "agnes-image-2.5-flash"
	agnesVideoModelID = "agnes-video-2.5-flash"
)

// agnesModelIDs 允许绑定 Agnes 预设连接的模型。其它模型绑预设连接会被拒绝：预设连接的
// Key 属于免费试用账户，让任意模型复用会绕过免费条件。
var agnesModelIDs = map[string]bool{
	agnesTextModelID:  true,
	agnesImageModelID: true,
	agnesVideoModelID: true,
}

type agnesModelSpec struct {
	Type          string
	Name          string
	BasePath      string
	Request       string
	Polling       string
	UISchema      string
	ImageInputFmt string
}

func agnesModelSpecs() []struct {
	ModelID string
	Spec    agnesModelSpec
} {
	return []struct {
		ModelID string
		Spec    agnesModelSpec
	}{
		{
			ModelID: agnesTextModelID,
			Spec: agnesModelSpec{
				Type: "text", Name: "Agnes 3.0 Flash", BasePath: "/v1/chat/completions",
				Request: `{"model":"agnes-3.0-flash","messages":[{"role":"user","content":"{{prompt}}"}]}`,
			},
		},
		{
			ModelID: agnesImageModelID,
			Spec: agnesModelSpec{
				Type: "image", Name: "Agnes Image 2.5 Flash", BasePath: "/v1/images/generations",
				Request: `{"model":"agnes-image-2.5-flash","prompt":"{{prompt}}",` +
					`"size":{"$if":"size","$then":"{{size}}","$else":"2K"},` +
					`"ratio":{"$if":"ratio","$then":"{{ratio}}","$else":"1:1"},` +
					`"extra_body":{"response_format":"url"}}`,
				UISchema: `{"size":{"label":"清晰度","default":"2K","options":[` +
					`{"label":"1K","value":"1K"},{"label":"2K","value":"2K"},` +
					`{"label":"3K","value":"3K"},{"label":"4K","value":"4K"}]},` +
					`"ratio":{"label":"比例","default":"1:1","options":[` +
					`{"label":"1:1","value":"1:1"},{"label":"16:9","value":"16:9"},` +
					`{"label":"9:16","value":"9:16"},{"label":"4:3","value":"4:3"},{"label":"3:4","value":"3:4"}]}}`,
			},
		},
		{
			ModelID: agnesVideoModelID,
			Spec: agnesModelSpec{
				Type: "video", Name: "Agnes Video 2.5 Flash", BasePath: "/v1/videos",
				Request: `{"model":"agnes-video-2.5-flash","mode":"text","prompt":"{{prompt}}",` +
					`"seconds":{"$if":"duration","$then":"{{duration}}","$else":5},` +
					`"size":{"$if":"resolution","$then":"{{resolution}}","$else":"720P"},` +
					`"aspect_ratio":{"$if":"ratio","$then":"{{ratio}}","$else":"16:9"},"n":1}`,
				Polling: `{"method":"GET","path":"/agnesapi?video_id={{task_id}}&model_name=agnes-video-2.5-flash",` +
					`"taskIdField":"video_id","statusField":"status","completedValue":"completed",` +
					`"failedValue":"failed","urlField":"url","interval":5,"maxWait":600}`,
				UISchema: `{"duration":{"label":"时长","default":5,"options":[` +
					`{"label":"4 秒","value":4},{"label":"5 秒","value":5},{"label":"8 秒","value":8},` +
					`{"label":"10 秒","value":10},{"label":"12 秒","value":12}]},` +
					`"resolution":{"label":"清晰度","default":"720P","options":[{"label":"720P","value":"720P"}]},` +
					`"ratio":{"label":"比例","default":"16:9","options":[` +
					`{"label":"16:9","value":"16:9"},{"label":"9:16","value":"9:16"},{"label":"1:1","value":"1:1"},` +
					`{"label":"4:3","value":"4:3"},{"label":"3:4","value":"3:4"},{"label":"21:9","value":"21:9"}]}}`,
			},
		},
	}
}

// agnesLocalModelID 是数据库中的本地唯一标识。SQLite 对 model_id 有全局唯一约束，
// 因此国内保留历史兼容的 canonical slug，国际站使用地区前缀；两者的上游 ID 仍相同。
func agnesLocalModelID(preset, wireID string) string {
	if preset == models.PresetAgnesInternational {
		return "agnes-international-" + wireID
	}
	return wireID
}

// validateAgnesBinding 拒绝把 Agnes 预设连接绑到其它模型上。
func (h *modelSettingsHandler) validateAgnesBinding(connectionID, modelID string) error {
	if connectionID == "" {
		return nil
	}
	store, ok := h.d.ModelUpstream.(apiConnectionStore)
	if !ok {
		return nil
	}
	c, err := store.GetAPIConnection(connectionID)
	if err != nil {
		return scValidation("connectionId", "API 连接不存在")
	}
	if c.Preset != "" && !agnesModelIDs[modelID] {
		return scValidation("connectionId", "Agnes 免费连接只能绑定 Agnes 的三个免费模型")
	}
	return nil
}

// validateAgnesProtocol 校验真正发出的模型与路径，而不仅是模型行的展示元数据。
// 通用连接仍可自由编辑协议；免费预设不能把 model 元数据保留为 Flash、请求却改成付费模型。
func (h *modelSettingsHandler) validateAgnesProtocol(m models.ModelConfig) error {
	if err := h.validateAgnesBinding(m.ConnectionID, m.WireModelID()); err != nil {
		return err
	}
	if m.ConnectionID == "" {
		return nil
	}
	store, ok := h.d.ModelUpstream.(apiConnectionStore)
	if !ok {
		return nil
	}
	c, err := store.GetAPIConnection(m.ConnectionID)
	if err != nil || c.Preset == "" {
		return err
	}
	var spec agnesModelSpec
	for _, item := range agnesModelSpecs() {
		if item.ModelID == m.WireModelID() {
			spec = item.Spec
		}
	}
	if m.Type != spec.Type || m.BasePath != spec.BasePath || m.ImageRequestMode == models.ImageRequestModeOpenAIImageEdits {
		return scValidation("basePath", "Agnes 免费连接必须使用该模型的官方请求路径和类型")
	}
	var request map[string]any
	if json.Unmarshal(m.RequestTemplate, &request) != nil || request["model"] != m.WireModelID() {
		return scValidation("requestTemplate", "Agnes 免费连接的请求模型必须与所选免费模型一致")
	}
	var validModels func(any) bool
	validModels = func(value any) bool {
		switch v := value.(type) {
		case map[string]any:
			for k, child := range v {
				if (k == "model" || k == "model_name") && child != m.WireModelID() {
					return false
				}
				if !validModels(child) {
					return false
				}
			}
		case []any:
			for _, child := range v {
				if !validModels(child) {
					return false
				}
			}
		}
		return true
	}
	if !validModels(request) {
		return scValidation("requestTemplate", "Agnes 免费连接的请求不能包含其它模型")
	}
	if spec.Polling == "" {
		if len(m.PollingTemplate) > 0 && strings.TrimSpace(string(m.PollingTemplate)) != "null" {
			return scValidation("pollingTemplate", "此 Agnes 免费模型不使用轮询接口")
		}
	} else {
		var actual, expected map[string]any
		if json.Unmarshal(m.PollingTemplate, &actual) != nil || json.Unmarshal([]byte(spec.Polling), &expected) != nil ||
			actual["method"] != expected["method"] || actual["path"] != expected["path"] {
			return scValidation("pollingTemplate", "Agnes 免费视频必须使用官方视频查询路径")
		}
	}
	return nil
}

// agnesModelOccupied 报告同名模型行是否不能被本连接使用：
// 已存在且归属其它连接。孤儿行（解绑/删除连接后无归属）可被接管，不算占用。
func (h *modelSettingsHandler) agnesModelOccupied(localID, connectionID string) (bool, error) {
	m, err := h.d.Models.GetByModelID(localID)
	if errors.Is(err, models.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return m.ConnectionID != connectionID && m.ConnectionID != "", nil
}

// ensureAgnesModels 只更新本地区绑定的模型；显示名、排序与启用状态不覆盖。
func (h *modelSettingsHandler) ensureAgnesModels(conn models.APIConnection) error {
	regionName := "国内站"
	if conn.Preset == models.PresetAgnesInternational {
		regionName = "国际站"
	}
	for _, item := range agnesModelSpecs() {
		localID := agnesLocalModelID(conn.Preset, item.ModelID)
		occupied, err := h.agnesModelOccupied(localID, conn.ID)
		if err != nil {
			return err
		}
		if occupied {
			// 兼容旧版 canonical slug 已被另一地区或用户模型占用的情况，不接管它。
			localID = conn.Preset + "-" + item.ModelID
			occupied, err = h.agnesModelOccupied(localID, conn.ID)
			if err != nil {
				return err
			}
			if occupied {
				return scValidation("modelId", "Agnes 地区模型标识已被其它连接使用，请先修改冲突模型的本地标识")
			}
		}
		existing, err := h.d.Models.GetByModelID(localID)
		if err != nil && !errors.Is(err, models.ErrNotFound) {
			return err
		}
		m := models.ModelConfig{
			Type: item.Spec.Type, Name: item.Spec.Name + " · " + regionName, ModelID: localID,
			BasePath: item.Spec.BasePath, Enabled: true, UserCreated: true,
			ConnectionID: conn.ID, UpstreamModelID: item.ModelID,
			RequestTemplate: json.RawMessage(item.Spec.Request),
			PollingTemplate: json.RawMessage(item.Spec.Polling), UISchema: json.RawMessage(item.Spec.UISchema),
		}
		if existing != nil {
			m.ID, m.Name, m.Enabled, m.Hidden, m.SortOrder = existing.ID, existing.Name, existing.Enabled, existing.Hidden, existing.SortOrder
			m.UserCreated, m.GenControlRaw = existing.UserCreated, existing.GenControlRaw
			if _, err := h.d.Models.Update(m.ID, m); err != nil {
				return err
			}
		} else if _, err := h.d.Models.Create(m); err != nil {
			return err
		}
	}
	return nil
}
