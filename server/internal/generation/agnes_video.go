package generation

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/canvasinputs"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/upstream"
)

// normalizeAgnesVideoInputs 在建行/冻结之前纯计算校验，队列重建时再跑一次。
// 三类 canonical 数组是唯一媒体来源，不能用独立首尾帧绕过模型的数量限制。
func agnesTemplateStringLiteral(model *models.ModelConfig, key string) (string, bool) {
	var request map[string]any
	if json.Unmarshal(model.RequestTemplate, &request) != nil {
		return "", false
	}
	value, ok := request[key].(string)
	if !ok || strings.HasPrefix(value, "{{") && strings.HasSuffix(value, "}}") {
		return "", false
	}
	return value, true
}

func normalizeAgnesVideoInputs(model *models.ModelConfig, inputs map[string]any) (map[string]any, error) {
	cap := model.AgnesVideoCapabilities()
	if cap == nil {
		// 来源类型只供 Agnes 转换；其它协议仍得到与旧版相同的普通像素字符串。
		if size, ok := inputs["size"].(canvasinputs.DerivedVideoSize); ok {
			out := cloneInputs(inputs)
			out["size"] = string(size)
			return out, nil
		}
		return inputs, nil
	}
	bad := func(msg string) (map[string]any, error) { return nil, &InputLimitError{Msg: msg} }
	for _, key := range []string{"first_frame", "last_frame", "image", "video", "audio"} {
		if _, ok := inputs[key]; ok {
			return bad("Agnes 视频请通过 images/videos/audios 数组传入参考素材，首尾帧由图片顺序派生")
		}
	}
	out := cloneInputs(inputs)
	media := map[string][]string{}
	for _, key := range []string{"images", "videos", "audios"} {
		refs, err := agnesMediaArray(inputs[key])
		if err != nil {
			return bad(key + " 必须是非空媒体地址字符串数组")
		}
		media[key] = refs
		out[key] = refs
	}
	mode, ok := inputs["mode"].(string)
	if inputs["mode"] != nil && !ok {
		return bad("Agnes 视频模式必须为 auto、text、keyframe 或 reference")
	}
	if fixedMode, fixed := agnesTemplateStringLiteral(model, "mode"); fixed {
		mode = fixedMode
	}
	if mode == "" || mode == "auto" {
		switch {
		case len(media["videos"])+len(media["audios"]) > 0 || len(media["images"]) > 2:
			mode = "reference"
		case len(media["images"]) > 0:
			mode = "keyframe"
		default:
			mode = "text"
		}
	}
	limits, ok := cap.Modes[mode]
	if !ok {
		return bad("Agnes 视频模式必须为 auto、text、keyframe 或 reference")
	}
	counts := []int{len(media["images"]), len(media["videos"]), len(media["audios"])}
	maxima := []int{limits.ImageMax, limits.VideoMax, limits.AudioMax}
	labels := []string{"图片", "视频", "音频"}
	total := 0
	for i, n := range counts {
		total += n
		if n > maxima[i] {
			if maxima[i] == 0 {
				return bad(fmt.Sprintf("Agnes %s 模式不支持%s参考", mode, labels[i]))
			}
			return bad(fmt.Sprintf("Agnes %s 模式最多支持 %d 个%s参考，当前有 %d 个", mode, maxima[i], labels[i], n))
		}
	}
	if counts[0] < limits.ImageMin {
		return bad("Agnes keyframe 模式需要 1 或 2 张图片，按连线顺序作为首帧、尾帧")
	}
	if total < limits.TotalMin {
		return bad("Agnes reference 模式至少需要一个参考素材")
	}
	if total > limits.TotalMax {
		return bad(fmt.Sprintf("Agnes %s 模式参考素材总数不能超过 %d 个", mode, limits.TotalMax))
	}

	// 显式 size 优先。只有 CLI 的专用来源类型、resolution-only schema 与精确派生值
	// 同时匹配，才回用旧 resolution 档位；入队前直接归一到普通官方档位字符串。
	size := inputs["size"]
	if size == nil {
		size = inputs["resolution"]
	}
	if size == nil {
		size = "720P"
	}
	if derivedSize, isDerived := size.(canvasinputs.DerivedVideoSize); isDerived {
		var schema map[string]json.RawMessage
		_ = json.Unmarshal(model.UISchema, &schema)
		_, hasSize := schema["size"]
		_, hasResolution := schema["resolution"]
		resolution, _ := inputs["resolution"].(string)
		ratio, _ := inputs["ratio"].(string)
		if ratio == "" {
			ratio = "16:9"
		}
		derived := canvasinputs.CalculateResolution(ratio, resolution)
		if hasSize || !hasResolution || !slices.Contains(cap.Sizes, resolution) || string(derivedSize) != derived.Str {
			return bad("Agnes 视频 size 仅支持 " + strings.Join(cap.Sizes, "、"))
		}
		size = resolution
	}
	sizeText, ok := size.(string)
	if !ok || !slices.Contains(cap.Sizes, sizeText) {
		return bad("Agnes 视频 size 仅支持 " + strings.Join(cap.Sizes, "、"))
	}
	ratio := inputs["ratio"]
	if ratio == nil {
		ratio = "16:9"
	}
	ratioText, ok := ratio.(string)
	if !ok || !slices.Contains(cap.Ratios, ratioText) {
		return bad("Agnes 视频比例不在允许范围内")
	}
	duration := inputs["duration"]
	if duration == nil {
		duration = "5"
	}
	seconds, ok := enumString(duration)
	if !ok {
		return bad("Agnes 视频时长必须为 4–12 秒的整数")
	}
	n, err := strconv.Atoi(seconds)
	if err != nil || n < 4 || n > 12 {
		return bad("Agnes 视频时长必须为 4–12 秒的整数")
	}
	if value, exists := inputs["n"]; exists {
		v, valid := enumString(value)
		if !valid || v != "1" {
			return bad("Agnes 视频 n 仅支持 1")
		}
	}
	out["mode"], out["size"], out["ratio"], out["duration"], out["n"] = mode, sizeText, ratioText, seconds, 1
	return out, nil
}

func agnesMediaArray(v any) ([]string, error) {
	refs := []string{}
	if v == nil {
		return refs, nil
	}
	var values []any
	switch arr := v.(type) {
	case []string:
		for _, s := range arr {
			values = append(values, s)
		}
	case []any:
		values = arr
	default:
		return nil, fmt.Errorf("invalid array")
	}
	for _, v := range values {
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, fmt.Errorf("invalid reference")
		}
		u, err := url.Parse(s)
		if err != nil || u.User != nil || u.Fragment != "" {
			return nil, fmt.Errorf("invalid reference")
		}
		if !(u.Scheme == "https" && u.Host != "" || u.Scheme == "media" && (u.Host != "" || u.Path != "")) {
			return nil, fmt.Errorf("invalid reference")
		}
		refs = append(refs, s)
	}
	return refs, nil
}

// interpolateGenerationPayload 仅适配精确识别的 Agnes 请求；未知自定义协议保持原样。
// 已发布的媒体在这里分配字段，保证 text 无媒体、keyframe 无数组、reference 无首尾帧。
func interpolateGenerationPayload(model *models.ModelConfig, inputs map[string]any) ([]byte, error) {
	payload, err := upstream.InterpolateTemplate(model.RequestTemplate, inputs)
	if err != nil || model.AgnesVideoCapabilities() == nil {
		return payload, err
	}
	var request map[string]any
	if err := json.Unmarshal(payload, &request); err != nil {
		return nil, err
	}
	for _, key := range []string{"images", "videos", "audios", "first_frame", "last_frame"} {
		delete(request, key)
	}
	mode, _ := inputs["mode"].(string)
	if fixedMode, fixed := agnesTemplateStringLiteral(model, "mode"); fixed {
		mode = fixedMode
	} else {
		request["mode"] = mode
	}
	request["n"] = 1
	for _, key := range []string{"seconds", "size", "aspect_ratio"} {
		if _, fixed := agnesTemplateStringLiteral(model, key); fixed {
			continue
		}
		source := map[string]string{"seconds": "duration", "aspect_ratio": "ratio"}[key]
		if source == "" {
			source = key
		}
		if value, exists := inputs[source]; exists {
			request[key] = value
		}
	}
	for _, key := range []string{"images", "videos", "audios"} {
		refs, err := agnesMediaArray(inputs[key])
		if err != nil {
			return nil, err
		}
		for _, ref := range refs {
			u, _ := url.Parse(ref)
			if u.Scheme != "https" {
				return nil, &InputLimitError{Msg: "Agnes 参考素材需要公共 HTTPS 地址，请配置图床（图片）或对象存储（视频/音频）"}
			}
		}
		switch {
		case mode == "keyframe" && key == "images":
			if len(refs) > 0 {
				request["first_frame"] = refs[0]
			}
			if len(refs) > 1 {
				request["last_frame"] = refs[1]
			}
		case mode == "reference" && len(refs) > 0:
			if key == "videos" {
				videos := make([]map[string]any, len(refs))
				for i, ref := range refs {
					videos[i] = map[string]any{"url": ref, "start_seconds": 0, "require_audio": false}
				}
				request[key] = videos
			} else {
				request[key] = refs
			}
		}
	}
	return json.Marshal(request)
}
