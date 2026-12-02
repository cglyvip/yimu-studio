package builtin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
)

// Apply 把桌面端可保留的内置配置写入库。
//
// 开放版首次启动不再导入编译进二进制的模型：模型目录、上游连接和 Agent
// 角色绑定都由用户配置。已有库只把历史内置模型标记为用户模型，以便后续
// 种子升级绝不覆盖或删除它们；已有设置原样保留，仅补齐缺失的内置配置。
func InitializeOpenConfiguration(conn *sql.DB) error { return Apply(conn) }

func Apply(conn *sql.DB) error {
	s, err := Load()
	if err != nil {
		return fmt.Errorf("解析内置种子: %w", err)
	}
	return applyOpenSeed(context.Background(), conn, s)
}

func applyOpenSeed(ctx context.Context, conn *sql.DB, s *Seed) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 旧版本已把模型写进库：整行（含 ID、连接、独立上游和用户字段）
	// 都视为历史用户数据，只改变来源标记，阻断后续种子合并覆盖/删除。
	// 空库没有匹配行，因此不会创建任何固定模型。
	if _, err := tx.ExecContext(ctx, `UPDATE model_configs SET user_created = 1 WHERE user_created = 0`); err != nil {
		return fmt.Errorf("保留历史模型: %w", err)
	}
	// 旧版 Agnes 预设连接改成普通连接：地址、Key 和目录都不动，只去掉预设标记，
	// 让设置页可以按通用连接编辑。新库没有连接行，因此不会创建任何预设。
	if _, err := tx.ExecContext(ctx, `UPDATE api_connections SET preset = '' WHERE preset <> ''`); err != nil {
		return fmt.Errorf("解锁历史连接预设: %w", err)
	}
	if err := insertMissingSettings(ctx, tx, s); err != nil {
		return fmt.Errorf("补齐内置配置: %w", err)
	}
	if err := writeSeedHash(ctx, tx, DatasetModelCenter, s.Hash); err != nil {
		return err
	}
	return tx.Commit()
}

func pruneModelSetting(key, raw string) (string, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return "", err
	}
	if _, ok := doc["models"]; ok {
		doc["models"] = []any{}
	}
	b, err := json.Marshal(doc)
	return string(b), err
}

func clearModelSettingRefs(key, raw string) (string, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return "", err
	}
	if key == SettingCanvasPostprocess {
		if rows, ok := doc["subtitleRemovalModels"].([]any); ok {
			for _, row := range rows {
				if m, ok := row.(map[string]any); ok {
					m["modelId"] = ""
				}
			}
		}
		doc["upscaleModel"], doc["whiteModelModel"] = "", ""
	} else if rows, ok := doc["modelCandidates"].([]any); ok {
		for _, row := range rows {
			if m, ok := row.(map[string]any); ok {
				m["modelId"] = ""
				m["displayName"] = ""
			}
		}
	}
	b, err := json.Marshal(doc)
	return string(b), err
}

// insertMissingSettings 只补缺失项，不更新任何已有 setting。这样升级不会
// 覆盖 base_domain、画布配置或其它本机设置；新库仍得到完整的非模型默认配置。
func insertMissingSettings(ctx context.Context, q querier, s *Seed) error {
	for _, st := range s.Settings {
		value := st.Value
		if st.Key == SettingCanvasLightControl || st.Key == SettingCanvasMultiAngle || st.Key == SettingGenImagePresets {
			if v, err := pruneModelSetting(st.Key, value); err != nil {
				return err
			} else {
				value = v
			}
		}
		if st.Key == SettingCanvasPostprocess || st.Key == SettingCanvasScript {
			if v, err := clearModelSettingRefs(st.Key, value); err != nil {
				return err
			} else {
				value = v
			}
		}
		if _, err := q.ExecContext(ctx, `INSERT INTO settings ("key", value, user_overrides)
			VALUES (?, ?, '[]') ON CONFLICT ("key") DO NOTHING`, st.Key, value); err != nil {
			return err
		}
	}
	return nil
}

// applySeed 保留给内置数据合并单元测试及历史合并算法；桌面端启动入口使用
// 上面的 applyOpenSeed，避免重新引入固定模型目录。
func applySeed(ctx context.Context, conn *sql.DB, s *Seed) error {
	h, ok, err := readSeedHash(ctx, conn, DatasetModelCenter)
	if err != nil {
		return err
	}
	if ok && h == s.Hash {
		return resetLockedSettings(ctx, conn, s)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 拿到写锁后再确认一次：并发启动的另一个进程可能已经合并完了。
	if h, ok, err := readSeedHash(ctx, tx, DatasetModelCenter); err != nil {
		return err
	} else if ok && h == s.Hash {
		return nil
	}
	if err := applyModels(ctx, tx, s); err != nil {
		return fmt.Errorf("合并内置模型: %w", err)
	}
	// 配置在模型之后合并：配置里引用的模型要按合并后的模型集合校验。
	if err := applySettings(ctx, tx, s); err != nil {
		return fmt.Errorf("合并内置配置: %w", err)
	}
	if err := writeSeedHash(ctx, tx, DatasetModelCenter, s.Hash); err != nil {
		return err
	}
	return tx.Commit()
}

// applyModels 按 model_id 合并模型。
func applyModels(ctx context.Context, q querier, s *Seed) error {
	cur, err := loadModelRows(ctx, q)
	if err != nil {
		return err
	}
	// 用户模型保留；未来内置主键占用用户行时迁移用户主键（外键 ON UPDATE CASCADE）。
	var nextID int64
	if err := q.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM model_configs`).Scan(&nextID); err != nil {
		return err
	}
	for _, m := range s.Models {
		if m.ID > nextID {
			nextID = m.ID
		}
	}
	for id, r := range cur {
		if !r.UserCreated {
			continue
		}
		if _, exists := s.Model(id); exists {
			return fmt.Errorf("内置模型标识 %s 与用户模型冲突，已保留用户数据，请先处理标识冲突", id)
		}
		for _, m := range s.Models {
			if r.ID == m.ID {
				nextID++
				if err := moveModelID(ctx, q, r.ID, nextID); err != nil {
					return err
				}
				r.ID = nextID
				cur[id] = r
				break
			}
		}
	}
	// 仅删除新版已移除的内置模型。
	for id, r := range cur {
		if r.UserCreated {
			continue
		}
		if _, ok := s.Model(id); !ok {
			// 独立上游是本机用户数据，随行删除（契约）；打一条日志，升级后"独立上游"标签消失、
			// 请求改走全局时有据可查。只记地址，不记 Key。
			var upBase string
			if err := q.QueryRowContext(ctx, `SELECT upstream_base_url FROM model_configs WHERE model_id = ?`, id).Scan(&upBase); err == nil && upBase != "" {
				log.Printf("builtin: 新版种子移除了模型 %s，它单独配置的独立上游（%s）随之删除，之后改走全局上游", id, upBase)
			}
			if err := deleteModelRow(ctx, q, id); err != nil {
				return err
			}
			delete(cur, id)
		}
	}
	// 2. 主键与种子不一致的行先挪到负数临时主键，第 3 步再写成种子 id，避免逐行改主键时撞上别的行。
	//    种子保留生产 id 是因为 agent_tools.source_model_id 引用它。
	for _, m := range s.Models {
		if r, ok := cur[m.ModelID]; ok && r.ID != m.ID {
			if err := moveModelID(ctx, q, r.ID, -r.ID); err != nil {
				return err
			}
			r.ID = -r.ID
			cur[m.ModelID] = r
		}
	}
	cat := s.Catalog()
	// 3. 新模型插入；已有模型以新版种子为底，盖上用户改过的字段。
	for _, m := range s.Models {
		seedRow := rowFromSeed(m)
		r, ok := cur[m.ModelID]
		if !ok {
			if err := insertModelRow(ctx, q, seedRow); err != nil {
				return fmt.Errorf("插入 %s: %w", m.ModelID, err)
			}
			continue
		}
		merged, err := applyMergeModel(seedRow, r, cat)
		if err != nil {
			return fmt.Errorf("合并 %s: %w", m.ModelID, err)
		}
		if err := updateModelRow(ctx, q, merged); err != nil {
			return fmt.Errorf("更新 %s: %w", m.ModelID, err)
		}
	}
	return nil
}

func applyMergeModel(seedRow, cur modelRow, cat Catalog) (modelRow, error) {
	if cur.UserCreated {
		return cur, nil
	}
	if len(cur.Overrides) == 0 {
		return seedRow, nil
	}
	base, err := modelDoc(seedRow.Parts)
	if err != nil {
		return modelRow{}, err
	}
	user, err := modelDoc(cur.Parts)
	if err != nil {
		// 库里的值坏了就放弃用户修改，回到内置值，不能让启动失败。
		log.Printf("内置数据合并：模型 %s 的当前值无法解析（%v），丢弃用户修改 %v", cur.ModelID, err, cur.Overrides)
		return seedRow, nil
	}
	doc, kept, dropped := overlay(modelPolicy, base, user, cur.Overrides, cat)
	if len(dropped) > 0 {
		log.Printf("内置数据合并：模型 %s 的用户修改 %v 在新版中已失效，改为跟随内置值", cur.ModelID, dropped)
	}
	parts, err := partsFromDoc(doc, seedRow.Parts, kept)
	if err != nil {
		return modelRow{}, err
	}
	out := seedRow
	out.Parts = parts
	out.BasePath = parts.BasePath
	out.RequestTemplate = parts.RequestTemplate
	out.PollingTemplate, out.BillingConfig = parts.PollingTemplate, parts.BillingConfig
	out.ImageInputFormat, out.ImageRequestMode = parts.ImageInputFormat, parts.ImageRequestMode
	out.AdminNote, out.PriceNote = parts.AdminNote, parts.PriceNote
	out.Overrides = kept
	return out, nil
}

// applySettings 合并种子里的配置 key。不在种子里的 key（upstream_api_key 等）一概不碰；
// 旧版种子有、新版去掉的 key 也保留不删——无法区分它来自种子还是运行时写入，留着不生效也无害。
func applySettings(ctx context.Context, q querier, s *Seed) error {
	cat, err := loadCatalog(ctx, q)
	if err != nil {
		return err
	}
	for _, st := range s.Settings {
		pl, ok := settingPolicies[st.Key]
		if !ok {
			return fmt.Errorf("种子配置 %s 没有对应的可改字段策略", st.Key)
		}
		cur, found, err := loadSettingRow(ctx, q, st.Key)
		if err != nil {
			return err
		}
		row := settingRow{Key: st.Key, Value: st.Value}
		if found && len(cur.Overrides) > 0 {
			row, err = applyMergeSetting(pl, st, cur, cat)
			if err != nil {
				return fmt.Errorf("合并 %s: %w", st.Key, err)
			}
		}
		if err := upsertSettingRow(ctx, q, row); err != nil {
			return err
		}
	}
	return nil
}

func applyMergeSetting(pl policy, st SeedSetting, cur settingRow, cat Catalog) (settingRow, error) {
	base, err := settingDoc(pl.kind, st.Value)
	if err != nil {
		return settingRow{}, fmt.Errorf("种子值无法解析: %w", err)
	}
	user, err := settingDoc(pl.kind, cur.Value)
	if err != nil {
		log.Printf("内置数据合并：配置 %s 的当前值无法解析（%v），丢弃用户修改 %v", st.Key, err, cur.Overrides)
		return settingRow{Key: st.Key, Value: st.Value}, nil
	}
	doc, kept, dropped := overlay(pl, base, user, cur.Overrides, cat)
	if len(dropped) > 0 {
		log.Printf("内置数据合并：配置 %s 的用户修改 %v 在新版中已失效，改为跟随内置值", st.Key, dropped)
	}
	v, err := settingValueFromDoc(pl.kind, st.Value, doc, kept)
	if err != nil {
		return settingRow{}, err
	}
	return settingRow{Key: st.Key, Value: v, Overrides: kept}, nil
}

// resetLockedSettings 把仍然只读的配置（白名单为空，见 policy.go）恢复为种子值。
// 种子没变的启动也要跑：库可能是策略调整之前的版本留下的。只碰只读配置，不碰可绑定模型的设置、模型和 base_domain。
// 正常情况下只有几次只读查询；需要改时才写库。
func resetLockedSettings(ctx context.Context, conn *sql.DB, s *Seed) error {
	for _, st := range s.Settings {
		pl, ok := settingPolicies[st.Key]
		if !ok || !pl.locked() {
			continue
		}
		cur, found, err := loadSettingRow(ctx, conn, st.Key)
		if err != nil {
			return err
		}
		if !found || (len(cur.Overrides) == 0 && cur.Value == st.Value) {
			continue
		}
		log.Printf("内置数据：配置 %s 已写死为内置值，丢弃用户修改 %v", st.Key, cur.Overrides)
		if err := upsertSettingRow(ctx, conn, settingRow{Key: st.Key, Value: st.Value}); err != nil {
			return err
		}
	}
	return nil
}
