package http

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/upstream"
)

func TestAgnesImageSchemaAdvertisesOfficialSizeAndRatioMatrix(t *testing.T) {
	var imageSpec *agnesModelSpec
	for _, item := range agnesModelSpecs() {
		if item.ModelID == agnesImageModelID {
			imageSpec = &item.Spec
			break
		}
	}
	if imageSpec == nil {
		t.Fatal("Agnes 图像模型规格缺失")
	}

	var schema struct {
		Size struct {
			Default string `json:"default"`
			Options []struct {
				Value string `json:"value"`
			} `json:"options"`
			Dimensions map[string]map[string]string `json:"dimensions"`
		} `json:"size"`
		Ratio struct {
			Default string `json:"default"`
			Options []struct {
				Value string `json:"value"`
			} `json:"options"`
		} `json:"ratio"`
	}
	if err := json.Unmarshal([]byte(imageSpec.UISchema), &schema); err != nil {
		t.Fatalf("Agnes Image UI schema 无效: %v", err)
	}
	if schema.Size.Default != "2K" {
		t.Fatalf("默认 size = %q，期望 2K", schema.Size.Default)
	}
	wantSizes := []string{"1K", "2K", "3K", "4K"}
	wantRatios := []string{"1:1", "3:4", "4:3", "16:9", "9:16", "2:3", "3:2", "21:9"}
	gotSizes := make([]string, 0, len(schema.Size.Options))
	for _, option := range schema.Size.Options {
		gotSizes = append(gotSizes, option.Value)
	}
	gotRatios := make([]string, 0, len(schema.Ratio.Options))
	for _, option := range schema.Ratio.Options {
		gotRatios = append(gotRatios, option.Value)
	}
	if strings.Join(gotSizes, ",") != strings.Join(wantSizes, ",") {
		t.Fatalf("size options = %v, want %v", gotSizes, wantSizes)
	}
	if strings.Join(gotRatios, ",") != strings.Join(wantRatios, ",") {
		t.Fatalf("ratio options = %v, want %v", gotRatios, wantRatios)
	}

	oneK := map[string]string{
		"1:1": "1024x1024", "3:4": "864x1152", "4:3": "1152x864", "16:9": "1312x736",
		"9:16": "736x1312", "2:3": "832x1248", "3:2": "1248x832", "21:9": "1568x672",
	}
	if len(schema.Size.Dimensions) != 4 {
		t.Fatalf("需要1K–4K四组尺寸映射，得到%v", schema.Size.Dimensions)
	}
	for _, tier := range wantSizes {
		multiplier := int(tier[0] - '0')
		got := schema.Size.Dimensions[tier]
		if len(got) != len(wantRatios) {
			t.Fatalf("%s尺寸映射缺比例: %v", tier, got)
		}
		for _, ratio := range wantRatios {
			base := strings.Split(oneK[ratio], "x")
			want := strings.TrimSpace(base[0])
			width, height := 0, 0
			if _, err := fmt.Sscanf(base[0], "%d", &width); err != nil {
				t.Fatal(err)
			}
			if _, err := fmt.Sscanf(base[1], "%d", &height); err != nil {
				t.Fatal(err)
			}
			want = fmt.Sprintf("%dx%d", width*multiplier, height*multiplier)
			if got[ratio] != want {
				t.Errorf("dimensions[%s][%s] = %q, want %q", tier, ratio, got[ratio], want)
			}
		}
	}
}

func TestAgnesImageRequestPreservesNativeSizeAndRatio(t *testing.T) {
	var imageSpec *agnesModelSpec
	for _, item := range agnesModelSpecs() {
		if item.ModelID == agnesImageModelID {
			imageSpec = &item.Spec
			break
		}
	}
	if imageSpec == nil {
		t.Fatal("Agnes 图像模型规格缺失")
	}
	body, err := upstream.InterpolateTemplate(json.RawMessage(imageSpec.Request), map[string]any{
		"prompt": "fixture", "size": "4K", "ratio": "21:9",
	})
	if err != nil {
		t.Fatalf("渲染图像请求模板: %v", err)
	}
	var request map[string]any
	if err := json.Unmarshal(body, &request); err != nil {
		t.Fatalf("渲染结果不是有效JSON: %v", err)
	}
	if request["model"] != agnesImageModelID || request["size"] != "4K" || request["ratio"] != "21:9" {
		t.Fatalf("上游请求没有保留模型/原生尺寸档位/比例: %s", body)
	}
	extra, ok := request["extra_body"].(map[string]any)
	if !ok || extra["response_format"] != "url" {
		t.Fatalf("URL响应格式须放在extra_body: %s", body)
	}
}

func TestAgnesImageCustomModelUsesNativeDefaults(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("POST", "/models", map[string]any{
		"type": "image", "name": "Agnes Image", "upstreamModelId": agnesImageModelID,
	})
	if code != 201 {
		t.Fatalf("创建自定义模型: %d %s", code, body)
	}
	got := decodeTo[settingsModelView](t, body)
	wantSchema := models.NormalizeAgnesImageUISchema("image", agnesImageModelID, nil)
	if got.BasePath != "/v1/images/generations" || string(got.UISchema) != string(wantSchema) {
		t.Fatalf("创建返回值应包含原生尺寸 schema: %s", body)
	}
	for _, tc := range []struct {
		inputs map[string]any
		size   string
		ratio  string
	}{
		{map[string]any{"prompt": "fixture"}, "2K", "1:1"},
		{map[string]any{"prompt": "fixture", "size": "4K", "ratio": "21:9", "width": 6272, "height": 2688}, "4K", "21:9"},
	} {
		payload, err := upstream.InterpolateTemplate(got.RequestTemplate, tc.inputs)
		if err != nil {
			t.Fatal(err)
		}
		var request map[string]any
		if err := json.Unmarshal(payload, &request); err != nil {
			t.Fatal(err)
		}
		want := map[string]any{"model": agnesImageModelID, "prompt": "fixture", "size": tc.size, "ratio": tc.ratio,
			"extra_body": map[string]any{"response_format": "url"}}
		if !reflect.DeepEqual(request, want) {
			t.Fatalf("默认模板应使用原生档位，而不是像素元数据: got %s want %+v", payload, want)
		}
	}
}

func TestAgnesImageCustomModelPreservesExplicitProtocol(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("POST", "/models", map[string]any{
		"type": "image", "name": "Agnes Custom", "upstreamModelId": agnesImageModelID,
		"basePath": "/custom/images", "requestTemplate": map[string]any{"model": agnesImageModelID, "custom_prompt": "{{prompt}}"},
	})
	if code != 201 {
		t.Fatalf("创建自定义模型: %d %s", code, body)
	}
	got := decodeTo[settingsModelView](t, body)
	if got.BasePath != "/custom/images" || string(got.RequestTemplate) != `{"custom_prompt":"{{prompt}}","model":"agnes-image-2.5-flash"}` {
		t.Fatalf("显式协议不应被替换: %s", body)
	}
}
