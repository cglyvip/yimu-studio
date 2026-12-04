package http

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"unicode"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

type customModelProtocol struct {
	BasePath        *string         `json:"basePath,omitempty"`
	RequestTemplate json.RawMessage `json:"requestTemplate,omitempty"`
	PollingTemplate json.RawMessage `json:"pollingTemplate,omitempty"`
	UISchema        json.RawMessage `json:"uiSchema,omitempty"`
}

func (p customModelProtocol) empty() bool {
	return p.BasePath == nil && len(p.RequestTemplate) == 0 && len(p.PollingTemplate) == 0 && len(p.UISchema) == 0
}

func (p customModelProtocol) apply(m *models.ModelConfig) error {
	if p.BasePath != nil {
		path := strings.TrimSpace(*p.BasePath)
		u, err := url.Parse(path)
		if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\?#") || u.Host != "" || hasInvalidConnectionPath(u.Path) {
			return scValidation("basePath", "请求路径必须是以 / 开头的 API 路径，不含主机、查询参数或片段")
		}
		m.BasePath = path
	}
	for _, f := range []struct {
		name   string
		raw    json.RawMessage
		target *json.RawMessage
	}{
		{"requestTemplate", p.RequestTemplate, &m.RequestTemplate}, {"pollingTemplate", p.PollingTemplate, &m.PollingTemplate}, {"uiSchema", p.UISchema, &m.UISchema},
	} {
		if len(f.raw) == 0 {
			continue
		}
		if f.name != "requestTemplate" && string(f.raw) == "null" {
			*f.target = nil
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(f.raw, &obj) != nil || obj == nil {
			return scValidation(f.name, "请输入 JSON 对象")
		}
		*f.target = f.raw
	}
	return nil
}

func (h *modelSettingsHandler) validateFishAudioProtocol(m models.ModelConfig) error {
	if !m.UsesFishAudioTTS() {
		return nil
	}
	if m.Type != "audio" || m.BasePath != models.FishAudioTTSPath {
		return scValidation("basePath", "Fish Audio 需要音频模型和 /v1/tts 请求路径")
	}
	if !models.IsFishAudioFreeModel(m.WireModelID()) {
		return scValidation("upstreamModelId", "Fish Audio 免费协议仅支持 s3-pro-free 和 s2.1-pro-free")
	}
	if m.ConnectionID == "" {
		return scValidation("connectionId", "请为 Fish Audio 绑定专用 API 连接，不使用全局上游")
	}
	if polling := strings.TrimSpace(string(m.PollingTemplate)); polling != "" && polling != "null" {
		return scValidation("pollingTemplate", "Fish Audio 直接返回音频，不需要轮询模板")
	}
	store, ok := h.d.ModelUpstream.(apiConnectionStore)
	if !ok {
		return scValidation("connectionId", "当前版本不支持 API 连接")
	}
	conn, err := store.GetAPIConnection(m.ConnectionID)
	if err != nil {
		return err
	}
	for _, endpoint := range conn.Endpoints {
		if _, err := models.FishAudioOrigin(endpoint.BaseURL); err != nil {
			return scValidation("connectionId", err.Error())
		}
	}
	return nil
}

func validCustomModelID(id string) bool {
	return id != "" && len(id) <= 256 && !strings.ContainsAny(id, "{}") && strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) == -1
}

func newCustomModelID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "custom-" + hex.EncodeToString(b[:]), nil
}

func defaultCustomModel(kind, wireID string, protocol customModelProtocol) (models.ModelConfig, error) {
	m := models.ModelConfig{Type: kind}
	if kind == "image" && wireID == models.AgnesImageWireModelID && protocol.empty() {
		m.BasePath = models.AgnesImageBasePath
		m.RequestTemplate = json.RawMessage(models.AgnesImageRequest)
		m.UISchema = models.NormalizeAgnesImageUISchema(kind, wireID, nil)
		return m, nil
	}
	body := map[string]any{"model": wireID}
	switch kind {
	case "text":
		m.BasePath = "/v1/chat/completions"
		body["messages"] = []map[string]string{{"role": "user", "content": "{{prompt}}"}}
	case "image":
		m.BasePath = "/v1/images/generations"
		body["prompt"] = "{{prompt}}"
	case "audio":
		m.BasePath = "/v1/audio/speech"
		body["input"], body["voice"], body["response_format"] = "{{prompt}}", "alloy", "mp3"
	case "video":
		// 视频上游没有统一请求和轮询协议，由用户填写或继承模板。
	default:
		return m, scValidation("type", "请选择图片、视频、音频或文本类型")
	}
	m.RequestTemplate, _ = json.Marshal(body)
	return m, nil
}

func (h *modelSettingsHandler) validateConnectionID(id string) error {
	if id == "" {
		return nil
	}
	repo, ok := h.d.Models.(interface {
		GetAPIConnection(string) (models.APIConnection, error)
	})
	if !ok {
		return scValidation("connectionId", "当前版本不支持 API 连接")
	}
	_, err := repo.GetAPIConnection(id)
	if errors.Is(err, models.ErrNotFound) {
		return scValidation("connectionId", "API 连接不存在")
	}
	return err
}
