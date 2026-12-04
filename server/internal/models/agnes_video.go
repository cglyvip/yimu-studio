package models

import (
	"encoding/json"
	"reflect"
	"slices"
)

// VideoModeLimits 集中描述一种模式所接受的媒体数量，避免多个布尔标志重复表达状态。
type VideoModeLimits struct {
	ImageMin int `json:"imageMin"`
	ImageMax int `json:"imageMax"`
	VideoMax int `json:"videoMax"`
	AudioMax int `json:"audioMax"`
	TotalMin int `json:"totalMin"`
	TotalMax int `json:"totalMax"`
}

type VideoCapabilities struct {
	Protocol string                     `json:"protocol"`
	Sizes    []string                   `json:"sizes"`
	Ratios   []string                   `json:"ratios"`
	Modes    map[string]VideoModeLimits `json:"modes"`
}

// AgnesVideoCapabilities 只识别已支持的官方模板形状；未知字段、改过的映射或其它模型
// 不适配、不猜测，也不改写数据库里的用户模板。协议依据见官方 agnes-video-25/-flash 文档。
func (m ModelConfig) AgnesVideoCapabilities() *VideoCapabilities {
	if m.Type != "video" || m.BasePath != "/v1/videos" ||
		m.ImageInputFormat != "" && m.ImageInputFormat != ImageInputFormatURL ||
		m.ImageRequestMode != "" && m.ImageRequestMode != ImageRequestModeJSON {
		return nil
	}
	var request map[string]any
	if json.Unmarshal(m.RequestTemplate, &request) != nil {
		return nil
	}
	id, _ := request["model"].(string)
	if id != "agnes-video-2.5" && id != "agnes-video-2.5-flash" {
		return nil
	}
	if m.UpstreamModelID != "" && m.UpstreamModelID != id {
		return nil
	}
	for k, value := range request {
		var ok bool
		switch k {
		case "model":
			ok = true
		case "mode":
			ok = value == "text" || value == "keyframe" || value == "reference" || value == "auto" || value == "{{mode}}"
		case "prompt":
			ok = value == "{{prompt}}"
		case "n":
			ok = value == float64(1)
		case "seconds":
			ok = knownAgnesStringValue(value, []string{"duration"}, []string{"4", "5", "6", "7", "8", "9", "10", "11", "12"}, "5")
		case "size":
			ok = knownAgnesStringValue(value, []string{"size", "resolution"}, []string{"720P", "1080P", "1K", "2K"}, "720P")
		case "aspect_ratio":
			ok = knownAgnesStringValue(value, []string{"ratio"}, []string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}, "16:9")
		case "first_frame":
			ok = value == "{{images[0]}}"
		case "last_frame":
			ok = value == "{{images[1]}}"
		case "images", "videos", "audios":
			ok = value == "{{"+k+"}}"
		case "seed":
			// 官方协议只声明 seed 为 integer，本任务不推断范围，因此仅接受整数 JSON 数值。
			if seed, isNumber := value.(float64); isNumber && seed >= 0 && seed == float64(int64(seed)) {
				ok = true
			}
		}
		if !ok {
			return nil
		}
	}
	for _, key := range []string{"model", "mode", "prompt", "seconds", "size", "aspect_ratio", "n"} {
		if _, ok := request[key]; !ok {
			return nil
		}
	}
	images, videos := 8, 1
	sizes := []string{"720P", "1080P", "1K", "2K"}
	if id == "agnes-video-2.5-flash" {
		images, videos, sizes = 5, 0, []string{"720P"}
	}
	return &VideoCapabilities{Protocol: "agnes-video", Sizes: sizes,
		Ratios: []string{"21:9", "16:9", "4:3", "1:1", "3:4", "9:16"},
		Modes: map[string]VideoModeLimits{
			"text":      {},
			"keyframe":  {ImageMin: 1, ImageMax: 2, TotalMin: 1, TotalMax: 2},
			"reference": {ImageMax: images, VideoMax: videos, AudioMax: 3, TotalMin: 1, TotalMax: 12},
		},
	}
}

func knownAgnesStringValue(value any, keys, literals []string, fallback string) bool {
	if s, ok := value.(string); ok {
		if slices.Contains(literals, s) {
			return true
		}
	}
	for _, key := range keys {
		if reflect.DeepEqual(value, map[string]any{"$if": key, "$then": "{{" + key + "}}", "$else": fallback}) {
			return true
		}
	}
	return false
}

// AgnesVideoRequestTemplate 是新预设的唯一服务端构造入口。媒体从 canonical 数组派生，
// 只在执行期按已校验模式选择，绝不把互斥媒体字段或派生 width/height 发往上游。
func AgnesVideoRequestTemplate(id string) json.RawMessage {
	request := map[string]any{
		"model": id, "mode": "{{mode}}", "prompt": "{{prompt}}", "n": 1,
		"seconds":      map[string]any{"$if": "duration", "$then": "{{duration}}", "$else": "5"},
		"size":         map[string]any{"$if": "size", "$then": "{{size}}", "$else": "720P"},
		"aspect_ratio": map[string]any{"$if": "ratio", "$then": "{{ratio}}", "$else": "16:9"},
		"first_frame":  "{{images[0]}}", "last_frame": "{{images[1]}}",
		"images": "{{images}}", "videos": "{{videos}}", "audios": "{{audios}}",
	}
	raw, _ := json.Marshal(request)
	return raw
}
