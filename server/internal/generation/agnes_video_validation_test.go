package generation

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/canvasinputs"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

func TestAgnesDerivedSizeIsCanonicalBeforeTaskSnapshot(t *testing.T) {
	model := agnesVideoTestModel()
	model.UISchema = json.RawMessage(`{"resolution":{"default":"720P","options":[{"value":"720P"}]},"ratio":{"default":"16:9","options":[{"value":"16:9"}]}}`)
	inputs := canvasinputs.BuildVideoInputs("测试提示词", "", map[string]any{"resolution": "720P", "ratio": "16:9"}, nil, nil, nil)
	normalized, err := normalizeAgnesVideoInputs(model, inputs)
	if err != nil {
		t.Fatalf("旧 resolution-only 画布的派生 size 应兼容：%v", err)
	}
	if size, ok := normalized["size"].(string); !ok || size != "720P" {
		t.Fatalf("入队快照前应归一到 Agnes 官方 size 字符串，got %T(%v)", normalized["size"], normalized["size"])
	}
	blob, err := json.Marshal(normalized)
	if err != nil {
		t.Fatal(err)
	}
	var snapshotInputs map[string]any
	if err := json.Unmarshal(blob, &snapshotInputs); err != nil {
		t.Fatal(err)
	}
	svc := planService(model, okSettings(), "mock-key")
	plan, err := svc.prepareExecution(context.Background(), 1, model.ModelID, snapshotInputs, "", "", nil)
	if err != nil {
		t.Fatalf("序列化快照经过 worker 重建仍应成功：%v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(plan.payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["size"] != "720P" {
		t.Fatalf("最终 Agnes size 应回到合法档位，got %s", plan.payload)
	}

	// 显式像素 size 不在官方档位白名单内：即使与 resolution 派生值同构，也不存在
	// 对应档位以外的取值空间，统一按非法值拒绝（归一只针对 resolution-only 旧画布）。
	_, err = svc.prepareExecution(context.Background(), 1, model.ModelID, map[string]any{
		"mode": "text", "size": "1281x721", "resolution": "720P", "ratio": "16:9",
	}, "", "", nil)
	var limit *InputLimitError
	if !errors.As(err, &limit) {
		t.Fatalf("任意显式像素 size 必须拒绝，got %v", err)
	}
}

func TestAgnesVideoRejectsInvalidInputsBeforeTaskCreation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		flash bool
		input map[string]any
	}{
		{"非法模式", false, map[string]any{"mode": "bad"}},
		{"显式text不吃图片", false, map[string]any{"mode": "text", "images": []string{"https://cdn.example/a.png"}}},
		{"keyframe缺图", false, map[string]any{"mode": "keyframe"}},
		{"keyframe拒视频", false, map[string]any{"mode": "keyframe", "images": []string{"https://cdn.example/a.png"}, "videos": []string{"https://cdn.example/v.mp4"}}},
		{"keyframe最多双图", false, map[string]any{"mode": "keyframe", "images": []string{"https://cdn.example/1", "https://cdn.example/2", "https://cdn.example/3"}}},
		{"reference不能为空", false, map[string]any{"mode": "reference"}},
		{"独立首帧不能绕过校验", false, map[string]any{"first_frame": "https://cdn.example/a.png"}},
		{"不接受视频对象冒充URL", false, map[string]any{"videos": []any{map[string]any{"url": "https://cdn.example/v"}}}},
		{"不接受非字符串URL", false, map[string]any{"images": []any{42}}},
		{"Flash仅720P", true, map[string]any{"size": "1080P"}},
		{"Flash禁止视频", true, map[string]any{"videos": []string{"https://cdn.example/v"}}},
		{"Flash最多5图", true, map[string]any{"mode": "reference", "images": []string{"https://cdn.example/1", "https://cdn.example/2", "https://cdn.example/3", "https://cdn.example/4", "https://cdn.example/5", "https://cdn.example/6"}}},
		{"不接受像素size", false, map[string]any{"size": "1280x720"}},
		{"非法时长", false, map[string]any{"duration": 3}},
		{"非法比例", false, map[string]any{"ratio": "auto"}},
		{"n固定1", false, map[string]any{"n": 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := agnesVideoTestModel()
			if tc.flash {
				model.UpstreamModelID = "agnes-video-2.5-flash"
				model.RequestTemplate = models.AgnesVideoRequestTemplate(model.UpstreamModelID)
			}
			for _, queued := range []bool{false, true} {
				svc := NewService(nil, planModels{model}, okSettings(), planKeys{key: "mock-key"}, nil, nil, nil, nil, nil, nil, nil)
				in := SubmitInput{ModelID: model.ModelID, Inputs: tc.input}
				var err error
				if queued {
					in.Sink = json.RawMessage(`{}`)
					_, err = svc.SubmitTx(context.Background(), nil, in)
				} else {
					_, err = svc.Submit(context.Background(), in)
				}
				var limit *InputLimitError
				if !errors.As(err, &limit) {
					t.Fatalf("queued=%v 必须在建行/冻结之前拒绝，got=%v", queued, err)
				}
			}
		})
	}
}

func TestAgnesVideoFixedTemplateLiteralsArePreserved(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   string
		inputs map[string]any
		media  map[string]any
	}{
		{"固定文生视频参数", "text", map[string]any{}, map[string]any{}},
		{"固定参考模式保留图片", "reference", map[string]any{"images": []string{"https://cdn.example.com/reference.png"}}, map[string]any{"images": []any{"https://cdn.example.com/reference.png"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := agnesVideoTestModel()
			var template map[string]any
			if err := json.Unmarshal(model.RequestTemplate, &template); err != nil {
				t.Fatal(err)
			}
			template["mode"], template["seconds"], template["size"], template["aspect_ratio"] = tc.mode, "12", "1080P", "9:16"
			model.RequestTemplate, _ = json.Marshal(template)

			normalized, err := normalizeAgnesVideoInputs(model, tc.inputs)
			if err != nil {
				t.Fatalf("固定模板应通过本地输入校验：%v", err)
			}
			payload, err := interpolateGenerationPayload(model, normalized)
			if err != nil {
				t.Fatalf("应构建本地 payload：%v", err)
			}
			var got map[string]any
			if err := json.Unmarshal(payload, &got); err != nil {
				t.Fatal(err)
			}
			t.Logf("fixed-template payload: %s", payload)
			for key, want := range map[string]any{"mode": tc.mode, "seconds": "12", "size": "1080P", "aspect_ratio": "9:16"} {
				if got[key] != want {
					t.Errorf("固定模板 %s 应保留 %v，got %v; payload=%s", key, want, got[key], payload)
				}
			}
			media := map[string]any{}
			for _, key := range []string{"images", "videos", "audios", "first_frame", "last_frame"} {
				if value, ok := got[key]; ok {
					media[key] = value
				}
			}
			if !reflect.DeepEqual(media, tc.media) {
				t.Errorf("固定 %s 模式媒体映射错误：got=%v want=%v; payload=%s", tc.mode, media, tc.media, payload)
			}
		})
	}
}

func TestAgnesVideoDynamicTemplateUsesNormalizedInputs(t *testing.T) {
	model := agnesVideoTestModel()
	normalized, err := normalizeAgnesVideoInputs(model, map[string]any{
		"mode": "text", "size": "1080P", "duration": "12", "ratio": "9:16",
	})
	if err != nil {
		t.Fatalf("动态模板输入应通过校验：%v", err)
	}
	payload, err := interpolateGenerationPayload(model, normalized)
	if err != nil {
		t.Fatalf("应构建本地 payload：%v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	t.Logf("dynamic-template payload: %s", payload)
	for key, want := range map[string]any{"mode": "text", "seconds": "12", "size": "1080P", "aspect_ratio": "9:16"} {
		if got[key] != want {
			t.Errorf("动态模板 %s 应使用归一化输入 %v，got %v; payload=%s", key, want, got[key], payload)
		}
	}
}
