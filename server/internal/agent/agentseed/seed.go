// Package agentseed 把内置的官方 Skill 和 Skill 分类写入 SQLite。
//
// 模型目录、Agent 工具与角色绑定由用户配置，启动时不从固定种子创建、覆盖或删除。
// 分类没有官方归属标记，仅补缺失行；Skill 只更新明确标记为官方且非用户创建的行。
package agentseed

import (
	"bufio"
	"bytes"
	"database/sql"
	"embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed data/*.jsonl
var dataFS embed.FS

type Result struct {
	Categories, Skills, Tools, Backbones, SkippedTools int
}

type categoryRow struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	SortOrder int    `json:"sort_order"`
}

type skillRow struct {
	ID                string          `json:"id"`
	Name              string          `json:"name"`
	Description       string          `json:"description"`
	Category          string          `json:"category"`
	Categories        json.RawMessage `json:"categories"`
	IconURL           string          `json:"icon_url"`
	SkillType         string          `json:"skill_type"`
	SystemPromptAddon string          `json:"system_prompt_addon"`
	ForceTools        json.RawMessage `json:"force_tools"`
	ParamDefaults     json.RawMessage `json:"param_defaults"`
	WorkflowSteps     json.RawMessage `json:"workflow_steps"`
	TriggerKeywords   json.RawMessage `json:"trigger_keywords"`
	IsOfficial        int             `json:"is_official"`
	IsPublished       int             `json:"is_published"`
	IsFeatured        int             `json:"is_featured"`
	SortWeight        int             `json:"sort_weight"`
}

func readJSONL[T any](name string) ([]T, error) {
	raw, err := dataFS.ReadFile("data/" + name + ".jsonl")
	if err != nil {
		return nil, err
	}
	var out []T
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20) // 单行 Skill 提示词可达数十 KB
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var v T
		if err := json.Unmarshal(line, &v); err != nil {
			return nil, fmt.Errorf("%s.jsonl: %w", name, err)
		}
		out = append(out, v)
	}
	return out, sc.Err()
}

// jsonText 把种子里的 JSON 值转成库里的 TEXT；null / 缺失返回 nil（落 NULL）或 fallback。
func jsonText(v json.RawMessage, fallback string) any {
	s := strings.TrimSpace(string(v))
	if s == "" || s == "null" {
		if fallback == "" {
			return nil
		}
		return fallback
	}
	return s
}

// Import 在单事务内补充官方 Skill 和分类。
// 不读取模型、Agent 工具或骨干种子，也不覆盖或删除已有工具与骨干。
// 分类仅补缺失行；已有 Skill 只有明确标记为官方且非用户创建时才同步。
func Import(conn *sql.DB) (Result, error) {
	var res Result
	cats, err := readJSONL[categoryRow]("skill_categories")
	if err != nil {
		return res, err
	}
	skills, err := readJSONL[skillRow]("skills")
	if err != nil {
		return res, err
	}

	tx, err := conn.Begin()
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback() }()

	// 分类没有官方归属标记，只补官方缺失 ID；同 ID 或同名的本地分类不覆盖。
	for _, c := range cats {
		if _, err := tx.Exec(`INSERT INTO skill_categories (id, name, color, sort_order) VALUES (?,?,?,?)
			ON CONFLICT DO NOTHING`, c.ID, c.Name, c.Color, c.SortOrder); err != nil {
			return res, fmt.Errorf("skill_categories %d: %w", c.ID, err)
		}
		res.Categories++
	}

	// 现存 Skill 可能来自用户扩展或旧版官方目录，开放版只同步当前官方且非用户创建的行。
	for _, s := range skills {
		if _, err := tx.Exec(`INSERT INTO skills
			(id, name, description, category, categories, icon_url, skill_type, system_prompt_addon,
			 force_tools, param_defaults, workflow_steps, trigger_keywords, is_official, creator_id, is_published, is_featured, sort_weight)
			VALUES (?,?,?,?,?,?,?,?, ?,?,?,?, ?,NULL,?,?,?)
			ON CONFLICT (id) DO UPDATE SET
			  name=excluded.name, description=excluded.description, category=excluded.category,
			  categories=excluded.categories, icon_url=excluded.icon_url, skill_type=excluded.skill_type,
			  system_prompt_addon=excluded.system_prompt_addon, force_tools=excluded.force_tools,
			  param_defaults=excluded.param_defaults, workflow_steps=excluded.workflow_steps,
			  trigger_keywords=excluded.trigger_keywords, is_official=excluded.is_official,
			  is_published=excluded.is_published, is_featured=excluded.is_featured, sort_weight=excluded.sort_weight
			WHERE skills.is_official=1 AND skills.creator_id IS NULL`,
			s.ID, s.Name, s.Description, s.Category, jsonText(s.Categories, ""), s.IconURL, s.SkillType, s.SystemPromptAddon,
			jsonText(s.ForceTools, "[]"), jsonText(s.ParamDefaults, "{}"), jsonText(s.WorkflowSteps, "[]"), jsonText(s.TriggerKeywords, ""),
			s.IsOfficial, s.IsPublished, s.IsFeatured, s.SortWeight); err != nil {
			return res, fmt.Errorf("skills %s: %w", s.ID, err)
		}
		res.Skills++
	}

	return res, tx.Commit()
}
