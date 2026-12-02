package builtin

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/db/dbtest"
)

func TestInitializeOpenConfigurationPreservesConnectionAndCredentials(t *testing.T) {
	conn := dbtest.Open(t)
	simulateUserEdit(t, conn, `INSERT INTO api_connections(id,name,base_url,api_key,catalog_path,preset) VALUES('legacy','custom name','https://example.invalid','synthetic-test-key','/v1/models','legacy-preset')`)
	simulateUserEdit(t, conn, `INSERT INTO api_connection_endpoints(id,connection_id,position,base_url,catalog_path) VALUES('legacy-ep','legacy',0,'https://example.invalid','/v1/models')`)
	simulateUserEdit(t, conn, `INSERT INTO api_connection_keys(id,endpoint_id,position,api_key) VALUES('legacy-key','legacy-ep',0,'synthetic-pooled-key')`)
	simulateUserEdit(t, conn, `INSERT INTO model_configs(id,type,name,model_id,base_path,request_template,connection_id,upstream_model_id) VALUES(9,'image','legacy model','legacy-image','/v1/images/generations','{}','legacy','wire-image')`)
	for i := 0; i < 2; i++ {
		if err := InitializeOpenConfiguration(conn); err != nil {
			t.Fatal(err)
		}
	}
	var name, base, key, path, preset string
	if err := conn.QueryRow(`SELECT name,base_url,api_key,catalog_path,preset FROM api_connections WHERE id='legacy'`).Scan(&name, &base, &key, &path, &preset); err != nil {
		t.Fatal(err)
	}
	if name != "custom name" || base != "https://example.invalid" || key != "synthetic-test-key" || path != "/v1/models" || preset != "" {
		t.Fatalf("connection metadata not preserved/unlocked: name=%q base=%q path=%q preset=%q", name, base, path, preset)
	}
	var pooled, linked, wire string
	if err := conn.QueryRow(`SELECT api_key FROM api_connection_keys WHERE id='legacy-key'`).Scan(&pooled); err != nil || pooled != "synthetic-pooled-key" {
		t.Fatalf("pooled credential changed: %v", err)
	}
	if err := conn.QueryRow(`SELECT connection_id,upstream_model_id FROM model_configs WHERE id=9 AND user_created=1`).Scan(&linked, &wire); err != nil || linked != "legacy" || wire != "wire-image" {
		t.Fatalf("model connection changed: %q %q %v", linked, wire, err)
	}
}

func TestOpenConfigurationAllowsTechnicalModelEditsWithoutSecrets(t *testing.T) {
	conn := dbtest.Open(t)
	simulateUserEdit(t, conn, `INSERT INTO model_configs(id,type,name,model_id,base_path,request_template,upstream_base_url,upstream_api_key) VALUES(9,'image','legacy','legacy-image','/v1/images/generations','{}','https://local.example','synthetic-local-key')`)
	if err := InitializeOpenConfiguration(conn); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(conn)
	if err != nil {
		t.Fatal(err)
	}
	patch := edits("base_path", `"/custom/images"`, "request_template", `{"model":"my-wire","prompt":"{{prompt}}"}`, "polling_template", `{"path":"/tasks/{{task_id}}"}`, "image_input_format", `"data_uri"`, "image_request_mode", `"json"`, "billing_config", `{"items":[],"flatFee":0,"freezeEstimate":0}`, "admin_note", `"mine"`, "price_note", `"local"`)
	got, err := svc.UpdateModel(context.Background(), "legacy-image", patch)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 9 || got.ModelID != "legacy-image" || got.BasePath != "/custom/images" || got.AdminNote != "mine" || got.PriceNote != "local" {
		t.Fatalf("technical edit not stored: %+v", got.ModelConfig)
	}
	before := modelByID(t, conn, "legacy-image")
	if err := InitializeOpenConfiguration(conn); err != nil {
		t.Fatal(err)
	}
	if after := modelByID(t, conn, "legacy-image"); !reflect.DeepEqual(before, after) {
		t.Fatal("restart reset technical edits")
	}
	// 技术 model_id 是主键与上游路由的一部分，改名要等外键安全迁移，当前应明确拒绝。
	if _, err := svc.UpdateModel(context.Background(), "legacy-image", edits("model_id", `"my-image"`)); err == nil {
		t.Fatal("model_id rename unexpectedly accepted")
	}
	for _, field := range []string{"upstream_api_key", "upstream_base_url", "connection_id"} {
		if _, err := svc.UpdateModel(context.Background(), "legacy-image", edits(field, `"forbidden"`)); err == nil {
			t.Fatalf("secret/routing field %s bypassed dedicated API", field)
		}
	}
	for _, patch := range []map[string]json.RawMessage{edits("request_template", `[]`), edits("request_template", `{`), edits("base_path", `"https://example.invalid"`), edits("image_input_format", `"invalid"`)} {
		if _, err := svc.UpdateModel(context.Background(), "legacy-image", patch); err == nil {
			t.Fatalf("invalid technical patch accepted: %v", patch)
		}
	}
}

func TestOpenConfigurationBindingEditsWithEmptyCatalog(t *testing.T) {
	conn := dbtest.Open(t)
	if err := InitializeOpenConfiguration(conn); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(conn)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{SettingCanvasLightControl, SettingCanvasMultiAngle, SettingGenImagePresets} {
		if _, err := svc.UpdateSetting(context.Background(), k, edits("models", `[]`)); err != nil {
			t.Fatalf("empty %s binding: %v", k, err)
		}
		if _, err := svc.UpdateSetting(context.Background(), k, edits("models", `["missing"]`)); err == nil {
			t.Fatalf("unknown %s model accepted", k)
		}
	}
	simulateUserEdit(t, conn, `INSERT INTO model_configs(type,name,model_id,base_path,request_template,user_created) VALUES('image','mine','my-image','/v1/images/generations','{}',1)`)
	before := settingByKey(t, conn, SettingCanvasLightControl)
	if _, err := svc.UpdateSetting(context.Background(), SettingCanvasLightControl, edits("models", `["my-image"]`)); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateSetting(context.Background(), SettingCanvasLightControl, edits("template", `"do not replace"`)); err == nil {
		t.Fatal("non-model template unexpectedly editable")
	}
	if err := InitializeOpenConfiguration(conn); err != nil {
		t.Fatal(err)
	}
	after := settingByKey(t, conn, SettingCanvasLightControl)
	var oldDoc, newDoc map[string]any
	if err := json.Unmarshal([]byte(before.Value), &oldDoc); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(after.Value), &newDoc); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(newDoc["models"], []any{"my-image"}) || !reflect.DeepEqual(oldDoc["template"], newDoc["template"]) || !reflect.DeepEqual(oldDoc["presets"], newDoc["presets"]) {
		t.Fatal("bindings/templates not preserved")
	}
}
