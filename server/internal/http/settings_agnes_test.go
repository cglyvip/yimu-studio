package http

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

func TestAgnesVideoPresetProtocolDefaults(t *testing.T) {
	for _, spec := range agnesModelSpecs() {
		if spec.ModelID != agnesVideoModelID {
			continue
		}
		model := models.ModelConfig{Type: spec.Spec.Type, BasePath: spec.Spec.BasePath,
			ImageInputFormat: spec.Spec.ImageInputFmt, RequestTemplate: []byte(spec.Spec.Request)}
		if model.ImageInputFormat != models.ImageInputFormatURL || model.AgnesVideoCapabilities() == nil {
			t.Fatal("国内/国际共用的视频 spec 必须为已支持的 Agnes URL 协议")
		}
		var schema map[string]struct {
			Options []struct {
				Label string `json:"label"`
				Value any    `json:"value"`
			} `json:"options"`
		}
		if err := json.Unmarshal([]byte(spec.Spec.UISchema), &schema); err != nil {
			t.Fatal(err)
		}
		if schema["duration"].Options[0].Label != "4 秒" || schema["duration"].Options[8].Label != "12 秒" {
			t.Fatalf("时长应为 4–12 秒、不补前导零：%s", spec.Spec.UISchema)
		}
		if len(schema["size"].Options) != 1 || schema["size"].Options[0].Value != "720P" {
			t.Fatal("Flash 预设仅允许 720P")
		}
	}
}

func TestAgnesPresetCreatesFreeModelsOnce(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("POST", "/connections/agnes", map[string]any{
		"region": "cn",
		"apiKeys": []string{
			"key-cn-one-aaaaaaaaaaaa", "key-cn-two-bbbbbbbbbbbb",
		},
		"freeTrialConfirmed": true,
	})
	if code != 200 || strings.Contains(body, "key-cn-one-aaaaaaaaaaaa") {
		t.Fatalf("写入 Agnes 连接返回 %d %s", code, body)
	}
	c := decodeTo[apiConnectionView](t, body)
	if c.Preset != models.PresetAgnesCN || !c.FreeTrialConfirmed || len(c.Endpoints) != 1 ||
		len(c.Endpoints[0].APIKeysMasked) != 2 {
		t.Fatalf("Agnes 连接回显不正确: %+v", c)
	}
	if c.BaseURL != "https://api.agnes-ai.cn" || c.CatalogPath != "/v1/models" {
		t.Fatalf("Agnes 国内站地址不正确: %+v", c)
	}
	agged, err := e.models.List(false)
	if err != nil {
		t.Fatal(err)
	}
	bound := map[string]models.ModelConfig{}
	for _, m := range agged {
		if m.ConnectionID == c.ID {
			bound[m.ModelID] = m
		}
	}
	for _, id := range []string{"agnes-3.0-flash", "agnes-image-2.5-flash", "agnes-video-2.5-flash"} {
		m, ok := bound[id]
		if !ok {
			t.Fatalf("缺少免费模型 %s（已绑定：%v）", id, bound)
		}
		if !m.UserCreated || len(m.RequestTemplate) == 0 {
			t.Fatalf("免费模型 %s 应带请求模板: %+v", id, m)
		}
	}
	if video := bound["agnes-video-2.5-flash"]; len(video.PollingTemplate) == 0 ||
		!strings.Contains(string(video.PollingTemplate), "agnesapi") {
		t.Fatalf("视频模型缺少轮询模板: %s", video.PollingTemplate)
	}
	if video := bound[agnesVideoModelID]; video.ImageInputFormat != models.ImageInputFormatURL {
		t.Fatalf("Agnes 视频公共图床必须保留 URL 图片格式，got %q", video.ImageInputFormat)
	}
	// 第二次写入同一地区只追加 Key，不重复建模型。
	code, body = e.do("POST", "/connections/agnes", map[string]any{
		"region": "cn", "apiKeys": []string{"key-cn-three-cccccccccc"}, "freeTrialConfirmed": true,
	})
	if code != 200 {
		t.Fatalf("追加 Agnes Key 返回 %d %s", code, body)
	}
	c = decodeTo[apiConnectionView](t, body)
	if len(c.Endpoints[0].APIKeysMasked) != 3 {
		t.Fatalf("追加后 Key 数量不正确: %+v", c.Endpoints)
	}
	count := 0
	agged, _ = e.models.List(false)
	for _, m := range agged {
		if strings.HasPrefix(m.ModelID, "agnes-") {
			count++
		}
	}
	// 免费档共 5 个型号：1 文本 + 3 图像（2.0/2.1/2.5）+ 1 视频。
	if count != 5 {
		t.Fatalf("免费模型应只有五行，实际 %d", count)
	}
}

func TestAgnesRegionsStaySeparate(t *testing.T) {
	e := newSCEnv(t)
	cn := decodeTo[apiConnectionView](t, agnesOK(t, e.do, "POST", "/connections/agnes", map[string]any{
		"region": "cn", "apiKeys": []string{"key-cn-aaaaaaaaaaaaaa"}, "freeTrialConfirmed": true,
	}))
	intl := decodeTo[apiConnectionView](t, agnesOK(t, e.do, "POST", "/connections/agnes", map[string]any{
		"region": "international", "apiKeys": []string{"key-intl-bbbbbbbbbbbb"}, "freeTrialConfirmed": true,
	}))
	if cn.ID == intl.ID || cn.Preset == intl.Preset {
		t.Fatalf("国内站与国际站必须是两个连接: %+v %+v", cn, intl)
	}
	if intl.BaseURL != "https://apihub.agnes-ai.com" {
		t.Fatalf("国际站地址不正确: %s", intl.BaseURL)
	}
	if code, body := e.do("POST", "/connections/agnes", map[string]any{"region": "mars"}); code != 400 {
		t.Fatalf("未知地区应被拒绝，返回 %d %s", code, body)
	}
}

func TestAgnesUnconfirmedFreeTrialIsRefused(t *testing.T) {
	e := newSCEnv(t)
	c := decodeTo[apiConnectionView](t, agnesOK(t, e.do, "POST", "/connections/agnes", map[string]any{
		"region": "cn", "apiKeys": []string{"key-cn-aaaaaaaaaaaaaa"},
	}))
	if c.FreeTrialConfirmed {
		t.Fatal("未勾选确认时不应标记为已确认")
	}
	m, err := e.models.GetByModelID("agnes-3.0-flash")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := models.ResolveUpstream(m, nil); err == nil {
		t.Fatal("未确认免费试用时不应放行请求")
	}
	// 再次提交并勾选确认后放行。
	if _, body := e.do("POST", "/connections/agnes", map[string]any{
		"region": "cn", "freeTrialConfirmed": true,
	}); strings.Contains(body, "key-cn-aaaaaaaaaaaaaa") {
		t.Fatal("响应泄露 Key 明文")
	}
	m, err = e.models.GetByModelID("agnes-3.0-flash")
	if err != nil {
		t.Fatal(err)
	}
	base, key, err := models.ResolveUpstream(m, nil)
	if err != nil || base != "https://api.agnes-ai.cn" || key != "key-cn-aaaaaaaaaaaaaa" {
		t.Fatalf("确认后应能解析到 Agnes 上游: %q %q %v", base, key, err)
	}
}

func TestAgnesPresetOnlyBindsFreeModels(t *testing.T) {
	e := newSCEnv(t)
	c := decodeTo[apiConnectionView](t, agnesOK(t, e.do, "POST", "/connections/agnes", map[string]any{
		"region": "cn", "apiKeys": []string{"key-cn-aaaaaaaaaaaaaa"}, "freeTrialConfirmed": true,
	}))
	code, body := e.do("POST", "/models", map[string]any{
		"type": "image", "name": "别的模型", "upstreamModelId": "gpt-image-2", "connectionId": c.ID,
	})
	if code != 400 || !strings.Contains(body, `"field":"connectionId"`) {
		t.Fatalf("预设连接不应绑定其它模型，返回 %d %s", code, body)
	}
	// 官方免费模型可以手工再建一行。
	code, body = e.do("POST", "/models", map[string]any{
		"type": "text", "name": "Agnes 备用", "upstreamModelId": "agnes-3.0-flash", "connectionId": c.ID,
	})
	if code != 201 {
		t.Fatalf("免费模型应允许绑定预设连接，返回 %d %s", code, body)
	}
}

func TestGeneralSettingsPublishesAgnesPricingURLs(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("GET", "/general", nil)
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	view := decodeTo[generalSettingsView](t, body)
	for _, region := range []string{"cn", "international"} {
		if !strings.HasPrefix(view.AgnesPricingURL[region], "https://") {
			t.Fatalf("%s 价格页地址缺失: %+v", region, view.AgnesPricingURL)
		}
	}
}

func agnesOK(t *testing.T, do func(string, string, any) (int, string), method, path string, body any) string {
	t.Helper()
	code, text := do(method, path, body)
	if code != 200 {
		t.Fatalf("期望 200，返回 %d %s", code, text)
	}
	return text
}
