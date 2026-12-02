package agentseed

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/db/dbtest"
)

// 种子工具引用的生产模型 id（agent_tools.source_model_id）。
var toolModelIDs = []int64{1, 9, 19, 46}

func insertModels(t *testing.T, conn *sql.DB, ids ...int64) {
	t.Helper()
	for _, id := range ids {
		if _, err := conn.Exec(`INSERT INTO model_configs (id, type, name, model_id, base_path, request_template)
			VALUES (?, 'image', 'm', ?, '/x', '{}')`, id, "seed-model-"+strconv.FormatInt(id, 10)); err != nil {
			t.Fatal(err)
		}
	}
}

func count(t *testing.T, conn *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestImportLoadsOfficialSkillsWithoutFixedModelsToolsOrBackbones(t *testing.T) {
	conn := dbtest.Open(t)
	res, err := Import(conn)
	if err != nil {
		t.Fatal(err)
	}
	if res.Categories != 4 || res.Skills != 10 || res.Tools != 0 || res.Backbones != 0 || res.SkippedTools != 0 {
		t.Fatalf("导入计数不对: %+v", res)
	}
	for _, table := range []string{"model_configs", "agent_tools", "agent_backbone_models"} {
		if n := count(t, conn, `SELECT COUNT(*) FROM `+table); n != 0 {
			t.Fatalf("空库不应导入固定目录 %s，得到 %d 行", table, n)
		}
	}
	if n := count(t, conn, `SELECT COUNT(*) FROM skills WHERE typeof(force_tools)='text' AND typeof(workflow_steps)='text'`); n != 10 {
		t.Fatalf("skills JSON 列应为 text，命中 %d", n)
	}
	// trigger_keywords 在种子里有 null，要落成 NULL 而不是字符串 "null"
	if n := count(t, conn, `SELECT COUNT(*) FROM skills WHERE trigger_keywords = 'null'`); n != 0 {
		t.Fatalf("trigger_keywords 不应存字符串 null")
	}
}

// 第二次导入：计数不变，use_count 保留。
func TestImportIsIdempotentAndKeepsUseCount(t *testing.T) {
	conn := dbtest.Open(t)
	insertModels(t, conn, toolModelIDs...)
	if _, err := Import(conn); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE skills SET use_count=7 WHERE id='director_master'`); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(conn); err != nil {
		t.Fatal(err)
	}
	if n := count(t, conn, `SELECT COUNT(*) FROM skills`); n != 10 {
		t.Fatalf("重复导入后 skills=%d", n)
	}
	if n := count(t, conn, `SELECT use_count FROM skills WHERE id='director_master'`); n != 7 {
		t.Fatalf("use_count 被覆盖: %d", n)
	}
}

// 开放版保留旧版设置页切换的 model_name、覆盖标记和参数，不重置为固定种子。
func TestImportKeepsOverriddenModelName(t *testing.T) {
	conn := dbtest.Open(t)
	insertModels(t, conn, toolModelIDs...)
	if _, err := conn.Exec(`INSERT INTO agent_backbone_models
		(id,alias,provider,model_name,role,model_name_overridden,max_tokens)
		VALUES (1,'my role','openai','user-pick','planner',1,1)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := Import(conn); err != nil {
			t.Fatal(err)
		}
	}
	var name string
	var maxTokens, overridden int
	if err := conn.QueryRow(`SELECT model_name, max_tokens, model_name_overridden FROM agent_backbone_models WHERE id=1`).Scan(&name, &maxTokens, &overridden); err != nil {
		t.Fatal(err)
	}
	if name != "user-pick" || overridden != 1 || maxTokens != 1 {
		t.Fatalf("用户 Agent 选择被重置：model=%q overridden=%d max_tokens=%d", name, overridden, maxTokens)
	}
}

func TestImportNeverCreatesToolsWhenModelsAreAdded(t *testing.T) {
	conn := dbtest.Open(t)
	for i := 0; i < 2; i++ {
		if i == 1 {
			insertModels(t, conn, toolModelIDs...)
		}
		res, err := Import(conn)
		if err != nil {
			t.Fatal(err)
		}
		if res.Tools != 0 || res.Backbones != 0 || res.SkippedTools != 0 {
			t.Fatalf("模型目录变化不应导入固定 Agent 配置: %+v", res)
		}
		if n := count(t, conn, `SELECT COUNT(*) FROM agent_tools`); n != 0 {
			t.Fatalf("不应自动补入工具，得到 %d 行", n)
		}
	}
}

func TestImportKeepsUserToolBindingsAndMetadata(t *testing.T) {
	conn := dbtest.Open(t)
	insertModels(t, conn, toolModelIDs...)
	if _, err := conn.Exec(`INSERT INTO agent_tools
		(id,tool_name,display_name,category,source_model_id,tool_description,params_schema,default_params,is_published,sort_weight,use_count_30d)
		VALUES (1,'generate_image','my image tool','image',19,'custom description','{"size":{"type":"string"}}','{"size":"custom"}',0,23,7)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := Import(conn); err != nil {
			t.Fatal(err)
		}
	}
	var source, published, sortOrder, useCount int
	var display, description, schema, defaults string
	if err := conn.QueryRow(`SELECT source_model_id,display_name,tool_description,params_schema,default_params,is_published,sort_weight,use_count_30d
		FROM agent_tools WHERE id=1 AND tool_name='generate_image'`).Scan(&source, &display, &description, &schema, &defaults, &published, &sortOrder, &useCount); err != nil {
		t.Fatal(err)
	}
	if source != 19 || display != "my image tool" || description != "custom description" || schema != `{"size":{"type":"string"}}` || defaults != `{"size":"custom"}` || published != 0 || sortOrder != 23 || useCount != 7 {
		t.Fatalf("已有工具被覆盖: source=%d display=%q description=%q schema=%q defaults=%q published=%d sort=%d use=%d", source, display, description, schema, defaults, published, sortOrder, useCount)
	}
	if n := count(t, conn, `SELECT COUNT(*) FROM agent_tools`); n != 1 {
		t.Fatalf("不应补入额外固定工具，得到 %d 行", n)
	}
}

// 开放版保留历史 Skill，升级不因新版 seed 缺行而删除。
func TestImportKeepsRowsNotInSeed(t *testing.T) {
	conn := dbtest.Open(t)
	insertModels(t, conn, toolModelIDs...)
	if _, err := conn.Exec(`INSERT INTO skills (id, name, category, skill_type, system_prompt_addon, force_tools, param_defaults, workflow_steps)
		VALUES ('retired','r','x','force_tool','','[]','{}','[]')`); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(conn); err != nil {
		t.Fatal(err)
	}
	if n := count(t, conn, `SELECT COUNT(*) FROM skills WHERE id='retired'`); n != 1 {
		t.Fatal("历史 Skill 被删除")
	}
}

// 内嵌副本必须与仓库根 seed/ 一致：重新导出生产数据只改一处会被这里拦下。
func TestEmbeddedSeedMatchesRepoSeed(t *testing.T) {
	for _, name := range []string{"skills", "skill_categories", "agent_tools", "agent_backbone_models"} {
		root, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "seed", name+".jsonl"))
		if err != nil {
			t.Fatalf("读仓库根种子 %s: %v", name, err)
		}
		embedded, _ := dataFS.ReadFile("data/" + name + ".jsonl")
		if !bytes.Equal(root, embedded) {
			t.Fatalf("%s.jsonl 两处不一致：cp seed/%s.jsonl server/internal/agent/agentseed/data/", name, name)
		}
	}
}

// 分类没有官方归属标记；同 ID 的本地分类不因种子更新被覆盖。
func TestImportKeepsSwappedCategoryNames(t *testing.T) {
	conn := dbtest.Open(t)
	if _, err := Import(conn); err != nil {
		t.Fatal(err)
	}
	var n2, n3 string
	if err := conn.QueryRow(`SELECT name FROM skill_categories WHERE id=2`).Scan(&n2); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT name FROM skill_categories WHERE id=3`).Scan(&n3); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE skill_categories SET name='tmp' WHERE id=2`,
		`UPDATE skill_categories SET name='` + n2 + `' WHERE id=3`,
		`UPDATE skill_categories SET name='` + n3 + `' WHERE id=2`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Import(conn); err != nil {
		t.Fatalf("分类名互换后导入失败: %v", err)
	}
	var got2, got3 string
	if err := conn.QueryRow(`SELECT name FROM skill_categories WHERE id=2`).Scan(&got2); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT name FROM skill_categories WHERE id=3`).Scan(&got3); err != nil {
		t.Fatal(err)
	}
	if got2 != n3 || got3 != n2 {
		t.Fatalf("本地分类名应保留：id2=%q id3=%q，want %q / %q", got2, got3, n3, n2)
	}
}

// 即使旧行使用曾经的种子模型名，启动也不再重写用户的角色选择。
func TestImportKeepsLegacyGPTModelNames(t *testing.T) {
	conn := dbtest.Open(t)
	if _, err := conn.Exec(`INSERT INTO agent_backbone_models
		(id,alias,provider,model_name,role,model_name_overridden)
		VALUES (1,'old planner','openai','canvas-agent-gpt-5.5','planner',0),
		       (2,'my utility','openai','gpt-5.5','utility',1)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := Import(conn); err != nil {
			t.Fatal(err)
		}
	}
	var m1, m2 string
	if err := conn.QueryRow(`SELECT model_name FROM agent_backbone_models WHERE id=1`).Scan(&m1); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`SELECT model_name FROM agent_backbone_models WHERE id=2`).Scan(&m2); err != nil {
		t.Fatal(err)
	}
	if m1 != "canvas-agent-gpt-5.5" || m2 != "gpt-5.5" {
		t.Fatalf("历史骨干不应被迁移到固定模型：planner=%q utility=%q", m1, m2)
	}
	if n := count(t, conn, `SELECT COUNT(*) FROM agent_backbone_models`); n != 2 {
		t.Fatalf("不应补入额外固定骨干，得到 %d 行", n)
	}
}
