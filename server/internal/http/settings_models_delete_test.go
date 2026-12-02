package http

import (
	"encoding/json"
	"testing"
)

func TestDeleteModelRejectsReferencedModelThenDeletesUnused(t *testing.T) {
	e := newSCEnv(t)
	id := jsonInt(e.ids["gpt-image-2"])

	// 正在被画布设置引用时返回冲突，模型与配置都保持原样。
	if code, body := e.do("DELETE", "/models/"+id, nil); code != 409 {
		t.Fatalf("引用模型应返回 409：%d %s", code, body)
	}
	m, err := e.models.GetByID(e.ids["gpt-image-2"])
	if err != nil || m == nil {
		t.Fatalf("409 后模型应保留：%v", err)
	}

	// 此测试 Agent fake 引用了 canvas-gpt-5.5；移除 settings 引用后，普通未使用模型可删除。
	if err := e.settings.Set("canvas_multi_angle", `{"models":[]}`); err != nil {
		t.Fatal(err)
	}
	if err := e.settings.Set("gen_image_prompt_presets", `{"models":[],"presets":[]}`); err != nil {
		t.Fatal(err)
	}
	if code, body := e.do("DELETE", "/models/"+id, nil); code != 204 {
		t.Fatalf("未引用模型删除应成功：%d %s", code, body)
	}
	if _, err := e.models.GetByID(e.ids["gpt-image-2"]); err == nil {
		t.Fatal("DELETE 成功后模型仍存在")
	}

	if code, body := e.do("DELETE", "/models/999999", ""); code != 404 {
		t.Fatalf("删除不存在模型应 404：%d %s", code, body)
	}
}

func TestDeleteModelConflictListsReferences(t *testing.T) {
	e := newSCEnv(t)
	id := jsonInt(e.ids["canvas-gpt-5.5"])
	code, body := e.do("DELETE", "/models/"+id, nil)
	if code != 409 {
		t.Fatalf("Agent 引用应返回 409：%d %s", code, body)
	}
	var payload struct {
		Error      string   `json:"error"`
		References []string `json:"references"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.References) == 0 || payload.Error == "" {
		t.Fatalf("应包含可操作的引用清单：%s", body)
	}
}
