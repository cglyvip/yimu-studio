package http

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// Agnes 免费档模型：1 个文本 + 3 个图像（2.0/2.1/2.5）+ 1 个视频。国内站与国际站的
// Key 不通用，因此同一组模型的行会分别绑定到各自的预设连接；这里只放与地区无关的定义。
const (
	agnesTextModelID  = "agnes-3.0-flash"
	agnesVideoModelID = "agnes-video-2.5-flash"
	agnesImage25      = models.AgnesImageWireModelID
	agnesImage21      = models.AgnesImage21WireModelID
	agnesImage20      = models.AgnesImage20WireModelID
)

// agnesModelIDs 允许绑定 Agnes 预设连接的模型。其它模型绑预设连接会被拒绝：预设连接的
// Key 属于免费试用账户，让任意模型复用会绕过免费条件。
var agnesModelIDs = map[string]bool{
	agnesTextModelID:  true,
	agnesVideoModelID: true,
	agnesImage25:      true,
	agnesImage21:      true,
	agnesImage20:      true,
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

func agnesVideoUISchema(flash bool) string {
	sizes := []string{"720P", "1080P", "1K", "2K"}
	if flash {
		sizes = []string{"720P"}
	}
	sizeOptions := make([]map[string]string, 0, len(sizes))
	for _, size := range sizes {
		sizeOptions = append(sizeOptions, map[string]string{"label": size, "value": size})
	}
	durations := make([]map[string]any, 0, 9)
	for i := 4; i <= 12; i++ {
		durations = append(durations, map[string]any{"label": strconv.Itoa(i) + " 秒", "value": i})
	}
	schema := map[string]any{
		"duration": map[string]any{"label": "时长", "default": 5, "options": durations},
		"size":     map[string]any{"label": "清晰度", "default": "720P", "options": sizeOptions},
		"ratio":    map[string]any{"label": "比例", "default": "16:9", "options": []map[string]string{{"label": "21:9", "value": "21:9"}, {"label": "16:9", "value": "16:9"}, {"label": "4:3", "value": "4:3"}, {"label": "1:1", "value": "1:1"}, {"label": "3:4", "value": "3:4"}, {"label": "9:16", "value": "9:16"}}},
	}
	raw, _ := json.Marshal(schema)
	return string(raw)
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
			ModelID: agnesImage25,
			Spec: agnesModelSpec{
				Type: "image", Name: "Agnes Image 2.5 Flash", BasePath: models.AgnesImageBasePath,
				Request:  models.AgnesImageRequest,
				UISchema: string(models.NormalizeAgnesImageUISchema("image", agnesImage25, nil)),
			},
		},
		{
			ModelID: agnesImage21,
			Spec: agnesModelSpec{
				Type: "image", Name: "Agnes Image 2.1 Flash", BasePath: models.AgnesImageBasePath,
				Request:  models.AgnesImageRequestFor(agnesImage21),
				UISchema: string(models.NormalizeAgnesImageUISchema("image", agnesImage21, nil)),
			},
		},
		{
			ModelID: agnesImage20,
			Spec: agnesModelSpec{
				Type: "image", Name: "Agnes Image 2.0 Flash", BasePath: models.AgnesImageBasePath,
				Request:  models.AgnesImageRequestFor(agnesImage20),
				UISchema: string(models.NormalizeAgnesImageUISchema("image", agnesImage20, nil)),
			},
		},
		{
			ModelID: agnesVideoModelID,
			Spec: agnesModelSpec{
				Type: "video", Name: "Agnes Video 2.5 Flash", BasePath: "/v1/videos",
				ImageInputFmt: models.ImageInputFormatURL,
				Request:       string(models.AgnesVideoRequestTemplate("agnes-video-2.5-flash")),
				Polling: `{"method":"GET","path":"/agnesapi?video_id={{task_id}}&model_name=agnes-video-2.5-flash",` +
					`"taskIdField":"video_id","statusField":"status","completedValue":"completed",` +
					`"failedValue":"failed","urlField":"url","interval":5,"maxWait":600}`,
				UISchema: agnesVideoUISchema(true),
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
		if json.Unmarshal(m.PollingTemplate, &actual) != nil || json.Unmarshal([]byte(spec.Polling), &expected) != nil || actual["method"] != expected["method"] || actual["path"] != expected["path"] {
			return scValidation("pollingTemplate", "Agnes 免费视频必须使用官方视频查询路径")
		}
	}
	return nil
}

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
		m := models.ModelConfig{Type: item.Spec.Type, Name: item.Spec.Name + " · " + regionName, ModelID: localID, BasePath: item.Spec.BasePath, ImageInputFormat: item.Spec.ImageInputFmt, Enabled: true, UserCreated: true, ConnectionID: conn.ID, UpstreamModelID: item.ModelID, RequestTemplate: json.RawMessage(item.Spec.Request), PollingTemplate: json.RawMessage(item.Spec.Polling), UISchema: json.RawMessage(item.Spec.UISchema)}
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
