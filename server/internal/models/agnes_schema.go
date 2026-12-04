package models

import (
	"encoding/json"
	"fmt"
	"reflect"
)

const (
	AgnesImageWireModelID = "agnes-image-2.5-flash"
	AgnesImageBasePath    = "/v1/images/generations"
	AgnesImageRequest     = `{"model":"agnes-image-2.5-flash","prompt":"{{prompt}}",` +
		`"size":{"$if":"size","$then":"{{size}}","$else":"2K"},` +
		`"ratio":{"$if":"ratio","$then":"{{ratio}}","$else":"1:1"},` +
		`"extra_body":{"response_format":"url"}}`

	// 免费档还有 2.0 / 2.1 两个图像型号：同一端点、同一参数表（官方文档称 2.1 是
	// 2.0 的高信息密度升级版，2.5 是最新档），仅 model 字段不同。
	AgnesImage20WireModelID = "agnes-image-2.0-flash"
	AgnesImage21WireModelID = "agnes-image-2.1-flash"
)

// Agnes 文档中的 1K 实际像素；2K–4K 的每条边分别乘以 2–4。
var agnesImageDimensions1K = map[string][2]int{
	"1:1": {1024, 1024}, "3:4": {864, 1152}, "4:3": {1152, 864}, "16:9": {1312, 736},
	"9:16": {736, 1312}, "2:3": {832, 1248}, "3:2": {1248, 832}, "21:9": {1568, 672},
}

// applyAgnesImageCompatibility 只修补应用过去生成的默认协议，不接管自定义路径、轮询。
// 读取时补齐，不改数据库里的用户配置。
func applyAgnesImageCompatibility(m *ModelConfig) {
	if m.Type != "image" || !IsAgnesImageModel(m.WireModelID()) ||
		m.BasePath != AgnesImageBasePath || m.ImageRequestMode != ImageRequestModeJSON ||
		(len(m.PollingTemplate) > 0 && string(m.PollingTemplate) != "null") {
		return
	}
	stockRequest := AgnesImageRequestFor(m.WireModelID())
	var request map[string]any
	if json.Unmarshal(m.RequestTemplate, &request) != nil {
		return
	}
	if reflect.DeepEqual(request, map[string]any{"model": m.WireModelID(), "prompt": "{{prompt}}"}) {
		m.RequestTemplate = json.RawMessage(stockRequest)
	} else {
		var stock map[string]any
		_ = json.Unmarshal([]byte(stockRequest), &stock)
		if !reflect.DeepEqual(request, stock) {
			return
		}
	}
	m.UISchema = NormalizeAgnesImageUISchema(m.Type, m.WireModelID(), m.UISchema)
}

// IsAgnesImageModel 报告是否为免费档图像型号（2.0 / 2.1 / 2.5 flash）。
func IsAgnesImageModel(wireModelID string) bool {
	switch wireModelID {
	case AgnesImageWireModelID, AgnesImage20WireModelID, AgnesImage21WireModelID:
		return true
	}
	return false
}

// AgnesImageRequestFor 返回指定图像型号的默认请求模板。
func AgnesImageRequestFor(wireModelID string) string {
	if wireModelID == AgnesImageWireModelID {
		return AgnesImageRequest
	}
	model := wireModelID
	if !IsAgnesImageModel(model) {
		model = AgnesImageWireModelID
	}
	return `{"model":"` + model + `","prompt":"{{prompt}}",` +
		`"size":{"$if":"size","$then":"{{size}}","$else":"2K"},` +
		`"ratio":{"$if":"ratio","$then":"{{ratio}}","$else":"1:1"},` +
		`"extra_body":{"response_format":"url"}}`
}

// NormalizeAgnesImageUISchema 为既有 Agnes 图像模型补齐原生档位元数据。
// 只对确定的上游模型 ID 生效；保留用户已有字段、选项、默认值和自定义字段，
// 仅删除旧 resolution 字段，并为缺失的官方尺寸与选项补值。返回新 JSON，不写数据库。
func NormalizeAgnesImageUISchema(modelType, wireModelID string, raw json.RawMessage) json.RawMessage {
	if modelType != "image" || !IsAgnesImageModel(wireModelID) {
		return raw
	}
	var schema map[string]json.RawMessage
	if len(raw) > 0 && json.Unmarshal(raw, &schema) != nil {
		return raw
	}
	if schema == nil {
		schema = map[string]json.RawMessage{}
	}
	delete(schema, "resolution")

	var size map[string]json.RawMessage
	if json.Unmarshal(schema["size"], &size) != nil || size == nil {
		size = map[string]json.RawMessage{}
	}
	var existing map[string]map[string]json.RawMessage
	if json.Unmarshal(size["dimensions"], &existing) != nil || existing == nil {
		existing = map[string]map[string]json.RawMessage{}
	}
	for tier := 1; tier <= 4; tier++ {
		key := fmt.Sprintf("%dK", tier)
		if existing[key] == nil {
			existing[key] = map[string]json.RawMessage{}
		}
		for ratio, base := range agnesImageDimensions1K {
			if len(existing[key][ratio]) == 0 || string(existing[key][ratio]) == "null" {
				existing[key][ratio], _ = json.Marshal(fmt.Sprintf("%dx%d", base[0]*tier, base[1]*tier))
			}
		}
	}
	dimensions, err := json.Marshal(existing)
	if err != nil {
		return raw
	}
	size["dimensions"] = dimensions
	size = mergeAgnesOptions(size, "清晰度", "2K", []string{"1K", "2K", "3K", "4K"})
	sizeRaw, err := json.Marshal(size)
	if err != nil {
		return raw
	}
	schema["size"] = sizeRaw

	var ratio map[string]json.RawMessage
	if json.Unmarshal(schema["ratio"], &ratio) != nil || ratio == nil {
		ratio = map[string]json.RawMessage{}
	}
	ratio = mergeAgnesOptions(ratio, "比例", "1:1", []string{"1:1", "3:4", "4:3", "16:9", "9:16", "2:3", "3:2", "21:9"})
	ratioRaw, err := json.Marshal(ratio)
	if err != nil {
		return raw
	}
	schema["ratio"] = ratioRaw
	out, err := json.Marshal(schema)
	if err != nil {
		return raw
	}
	return out
}

func mergeAgnesOptions(field map[string]json.RawMessage, label, defaultValue string, values []string) map[string]json.RawMessage {
	if len(field["label"]) == 0 || string(field["label"]) == "null" {
		field["label"], _ = json.Marshal(label)
	}
	if len(field["default"]) == 0 || string(field["default"]) == "null" {
		field["default"], _ = json.Marshal(defaultValue)
	}
	var options []map[string]json.RawMessage
	if json.Unmarshal(field["options"], &options) != nil || options == nil {
		options = []map[string]json.RawMessage{}
	}
	present := map[string]bool{}
	for _, option := range options {
		var value string
		if json.Unmarshal(option["value"], &value) == nil {
			present[value] = true
		}
	}
	for _, value := range values {
		if present[value] {
			continue
		}
		encoded, _ := json.Marshal(value)
		labelJSON, _ := json.Marshal(value)
		options = append(options, map[string]json.RawMessage{"value": encoded, "label": labelJSON})
	}
	field["options"], _ = json.Marshal(options)
	return field
}
