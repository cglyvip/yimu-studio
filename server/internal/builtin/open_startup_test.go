package builtin

import (
	"context"
	"reflect"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/db/dbtest"
)

func TestOpenModelStartupLeavesFreshModelCatalogEmpty(t *testing.T) {
	conn := dbtest.Open(t)
	for i := 0; i < 2; i++ {
		if err := Apply(conn); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM model_configs`).Scan(&n); err != nil || n != 0 {
			t.Fatalf("fresh startup imported fixed models: count=%d err=%v", n, err)
		}
	}
	if got := settingByKey(t, conn, SettingBaseDomain).Value; got != "" {
		t.Fatalf("default upstream=%q", got)
	}
}

func TestOpenModelStartupPreservesInstalledDataWithUnchangedLegacyHash(t *testing.T) {
	conn := dbtest.Open(t)
	// 历史夹具不能依赖当前分发目录：开放版不再分发固定模型。
	seed := mustSeed(t, []string{seedModelLine(t, 9, "gpt-image-2", "image", nil)}, []string{
		seedSettingLine(t, SettingBaseDomain, ""),
		seedSettingLine(t, SettingCanvasLightControl, `{"models":[],"template":"legacy","presets":[]}`),
	})
	mustApply(t, conn, seed) // 模拟已安装的旧版本库，包括已记录的种子哈希。
	simulateUserEdit(t, conn, `UPDATE model_configs SET name='my existing model', request_template='{"model":"private-wire","prompt":"{{prompt}}"}', upstream_base_url='https://my.example', upstream_api_key='test-local-key', user_overrides='["name"]' WHERE id=9`)
	simulateUserEdit(t, conn, `INSERT INTO model_configs(type,name,model_id,base_path,request_template,user_created) VALUES('text','custom','user-text','/v1/chat/completions','{}',1)`)
	simulateUserEdit(t, conn, `UPDATE settings SET value='https://my.example', user_overrides='[]' WHERE "key"='base_domain'`)
	simulateUserEdit(t, conn, `UPDATE settings SET value='{"models":[],"template":"my template","presets":[]}', user_overrides='["models"]' WHERE "key"='canvas_light_control'`)
	before := modelByID(t, conn, "gpt-image-2")
	setting := settingByKey(t, conn, SettingCanvasLightControl)
	for i := 0; i < 2; i++ {
		if err := Apply(conn); err != nil {
			t.Fatal(err)
		}
	}
	after := modelByID(t, conn, "gpt-image-2")
	if !after.UserCreated {
		t.Fatal("existing builtin model was not converted to user owned")
	}
	before.UserCreated = true
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("existing model changed: before=%+v after=%+v", before, after)
	}
	if got := settingByKey(t, conn, SettingCanvasLightControl); !reflect.DeepEqual(got, setting) {
		t.Fatalf("canvas setting reset: %+v", got)
	}
	if got := settingByKey(t, conn, SettingBaseDomain).Value; got != "https://my.example" {
		t.Fatalf("upstream overwritten: %q", got)
	}
	if !modelByID(t, conn, "user-text").UserCreated {
		t.Fatal("custom model lost")
	}
	svc, err := NewService(conn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateModel(context.Background(), "gpt-image-2", edits("name", `"freely edited"`)); err != nil {
		t.Fatalf("converted model not editable: %v", err)
	}
}
