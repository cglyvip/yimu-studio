package models

import (
	"encoding/json"
	"testing"
)

func TestAgnesVideoCapabilityTableAndTemplateBoundary(t *testing.T) {
	for _, tc := range []struct {
		id                 string
		wantSizes          []string
		imageMax, videoMax int
	}{
		{"agnes-video-2.5", []string{"720P", "1080P", "1K", "2K"}, 8, 1},
		{"agnes-video-2.5-flash", []string{"720P"}, 5, 0},
	} {
		t.Run(tc.id, func(t *testing.T) {
			m := ModelConfig{Type: "video", BasePath: "/v1/videos", UpstreamModelID: tc.id, RequestTemplate: AgnesVideoRequestTemplate(tc.id)}
			cap := m.AgnesVideoCapabilities()
			if cap == nil || len(cap.Sizes) != len(tc.wantSizes) {
				t.Fatalf("未识别能力/size：%+v", cap)
			}
			for i, v := range tc.wantSizes {
				if cap.Sizes[i] != v {
					t.Fatalf("size[%d]=%q", i, cap.Sizes[i])
				}
			}
			if cap.Modes["reference"].ImageMax != tc.imageMax || cap.Modes["reference"].VideoMax != tc.videoMax || cap.Modes["reference"].AudioMax != 3 {
				t.Fatalf("reference 限制错误：%+v", cap.Modes["reference"])
			}
		})
	}
	m := ModelConfig{Type: "video", BasePath: "/v1/videos", UpstreamModelID: "agnes-video-2.5", RequestTemplate: AgnesVideoRequestTemplate("agnes-video-2.5")}
	for name, mutate := range map[string]func(map[string]any){
		"非法width字段":    func(v map[string]any) { v["width"] = 1280 },
		"seconds必须字符串": func(v map[string]any) { v["seconds"] = float64(5) },
		"size默认必须字符串": func(v map[string]any) {
			v["size"] = map[string]any{"$if": "size", "$then": "{{size}}", "$else": float64(5)}
		},
		"ratio默认必须字符串": func(v map[string]any) {
			v["aspect_ratio"] = map[string]any{"$if": "ratio", "$then": "{{ratio}}", "$else": float64(5)}
		},
		"seed必须整数": func(v map[string]any) { v["seed"] = 3.5 },
		"未知字段":     func(v map[string]any) { v["custom"] = true },
	} {
		t.Run(name, func(t *testing.T) {
			var value map[string]any
			_ = json.Unmarshal(AgnesVideoRequestTemplate("agnes-video-2.5"), &value)
			mutate(value)
			m.RequestTemplate, _ = json.Marshal(value)
			if m.AgnesVideoCapabilities() != nil {
				t.Fatal("不精确字段形状不得识别 Agnes")
			}
		})
	}
	m.RequestTemplate = AgnesVideoRequestTemplate("agnes-video-2.5")
	for _, format := range []string{ImageInputFormatDataURI, ImageInputFormatBase64} {
		m.ImageInputFormat = format
		if m.AgnesVideoCapabilities() != nil {
			t.Fatalf("内联图片格式 %s 不得识别为 Agnes URL 协议", format)
		}
	}
	m.ImageInputFormat = ImageInputFormatURL
	m.ImageRequestMode = ImageRequestModeOpenAIImageEdits
	if m.AgnesVideoCapabilities() != nil {
		t.Fatal("multipart 协议不得识别为 Agnes JSON 视频协议")
	}
	m.ImageRequestMode = ImageRequestModeJSON
	m.Type = "image"
	m.RequestTemplate = AgnesVideoRequestTemplate("agnes-video-2.5")
	if m.AgnesVideoCapabilities() != nil {
		t.Fatal("非视频模型不得识别 Agnes 视频能力")
	}
}
