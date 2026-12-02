package models

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
)

// 连接预设。目前只有 Agnes 两站：国内站与国际站的 Key 不通用，各自单独一套地址与 Key。
const (
	PresetAgnesCN            = "agnes-cn"
	PresetAgnesInternational = "agnes-international"
)

// ConnectionEndpoint 是一个服务地址及其下挂的多个 Key。同一地址的多个 Key 按顺序轮询。
type ConnectionEndpoint struct {
	ID          string   `json:"id"`
	BaseURL     string   `json:"baseURL"`
	CatalogPath string   `json:"catalogPath"`
	APIKeys     []string `json:"-"` // 明文只在 sidecar 内部使用，永不下发前端
}

// APIConnection 保存可供多个模型复用的一套上游连接：多个地址，每个地址多个 Key。
type APIConnection struct {
	ID                 string
	Name               string
	Endpoints          []ConnectionEndpoint
	Preset             string
	FreeTrialConfirmed bool
}

// ConnectionCredential 是轮询的最小单位：一个地址配一个 Key。
type ConnectionCredential struct {
	BaseURL     string
	APIKey      string
	CatalogPath string
}

var (
	ErrConnectionInUse       = errors.New("API 连接正在被模型使用")
	ErrConnectionKeyRequired = errors.New("修改 API 地址时请重新填写 API Key")
	// ErrConnectionFreeTrialUnconfirmed：Agnes 免费档必须先确认账户符合官方免费条件才允许调用，
	// 否则可能在用户不知情时按刊例价计费。
	ErrConnectionFreeTrialUnconfirmed = errors.New("该 Agnes 连接尚未确认账户符合免费条件")
)

func newConnectionID(prefix string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

// Credentials 把连接展开成可轮询的 (地址, Key) 序列，顺序即轮询顺序。
func (c APIConnection) Credentials() []ConnectionCredential {
	var out []ConnectionCredential
	for _, ep := range c.Endpoints {
		base := strings.TrimSpace(ep.BaseURL)
		if base == "" {
			continue
		}
		for _, key := range ep.APIKeys {
			if key = strings.TrimSpace(key); key != "" {
				out = append(out, ConnectionCredential{BaseURL: NormalizeUpstreamBaseURL(base), APIKey: key, CatalogPath: ep.CatalogPath})
			}
		}
	}
	return out
}

func (r *SQLiteRepository) loadEndpoints(connectionID string) ([]ConnectionEndpoint, error) {
	rows, err := r.db.Query(`SELECT id, base_url, catalog_path FROM api_connection_endpoints WHERE connection_id = ? ORDER BY position, id`, connectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConnectionEndpoint
	for rows.Next() {
		var ep ConnectionEndpoint
		if err := rows.Scan(&ep.ID, &ep.BaseURL, &ep.CatalogPath); err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		keys, err := r.loadEndpointKeys(out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].APIKeys = keys
	}
	return out, nil
}

func (r *SQLiteRepository) loadEndpointKeys(endpointID string) ([]string, error) {
	rows, err := r.db.Query(`SELECT api_key FROM api_connection_keys WHERE endpoint_id = ? ORDER BY position, id`, endpointID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

func scanConnection(row modelConfigScanner) (c APIConnection, err error) {
	err = row.Scan(&c.ID, &c.Name, &c.Preset, &c.FreeTrialConfirmed)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

func (r *SQLiteRepository) ListAPIConnections() ([]APIConnection, error) {
	rows, err := r.db.Query(`SELECT id, name, preset, free_trial_confirmed FROM api_connections ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIConnection{}
	for rows.Next() {
		c, err := scanConnection(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		eps, err := r.loadEndpoints(out[i].ID)
		if err != nil {
			return nil, err
		}
		out[i].Endpoints = eps
	}
	return out, nil
}

func (r *SQLiteRepository) GetAPIConnection(id string) (APIConnection, error) {
	c, err := scanConnection(r.db.QueryRow(`SELECT id, name, preset, free_trial_confirmed FROM api_connections WHERE id = ?`, id))
	if err != nil {
		return c, err
	}
	eps, err := r.loadEndpoints(id)
	if err != nil {
		return c, err
	}
	c.Endpoints = eps
	return c, nil
}

// insertEndpoints 在事务里写地址与 Key，并把首个地址首个 Key 回填到 api_connections 的旧列。
func insertEndpoints(tx *sql.Tx, c APIConnection) error {
	for i, ep := range c.Endpoints {
		ep.ID, _ = newConnectionID("ep-")
		if ep.CatalogPath == "" {
			ep.CatalogPath = "/v1/models"
		}
		if _, err := tx.Exec(`INSERT INTO api_connection_endpoints (id, connection_id, position, base_url, catalog_path) VALUES (?, ?, ?, ?, ?)`,
			ep.ID, c.ID, i, ep.BaseURL, ep.CatalogPath); err != nil {
			return err
		}
		for j, key := range ep.APIKeys {
			keyID, err := newConnectionID("key-")
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO api_connection_keys (id, endpoint_id, position, api_key) VALUES (?, ?, ?, ?)`,
				keyID, ep.ID, j, key); err != nil {
				return err
			}
		}
	}
	return nil
}

func mirrorConnection(tx *sql.Tx, c APIConnection) error {
	if len(c.Endpoints) == 0 {
		return nil
	}
	ep := c.Endpoints[0]
	key := ""
	if len(ep.APIKeys) > 0 {
		key = ep.APIKeys[0]
	}
	_, err := tx.Exec(`UPDATE api_connections SET name = ?, preset = ?, free_trial_confirmed = ?, base_url = ?, api_key = ?, catalog_path = ? WHERE id = ?`,
		c.Name, c.Preset, c.FreeTrialConfirmed, ep.BaseURL, key, ep.CatalogPath, c.ID)
	return err
}

func (r *SQLiteRepository) CreateAPIConnection(c APIConnection) error {
	if len(c.Endpoints) == 0 {
		return errors.New("API 连接至少需要一个地址")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	ep := c.Endpoints[0]
	key := ""
	if len(ep.APIKeys) > 0 {
		key = ep.APIKeys[0]
	}
	if _, err := tx.Exec(`INSERT INTO api_connections (id, name, base_url, api_key, catalog_path, preset, free_trial_confirmed) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.Name, ep.BaseURL, key, ep.CatalogPath, c.Preset, c.FreeTrialConfirmed); err != nil {
		return err
	}
	if err := insertEndpoints(tx, c); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *SQLiteRepository) UpdateAPIConnection(c APIConnection) error {
	if len(c.Endpoints) == 0 {
		return errors.New("API 连接至少需要一个地址")
	}
	tx, err := r.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM api_connection_keys WHERE endpoint_id IN (SELECT id FROM api_connection_endpoints WHERE connection_id = ?)`, c.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM api_connection_endpoints WHERE connection_id = ?`, c.ID); err != nil {
		return err
	}
	if err := mirrorConnection(tx, c); err != nil {
		return err
	}
	if err := insertEndpoints(tx, c); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateModelRouting 同时写入连接切换和独立凭据，避免中间状态。
func (r *SQLiteRepository) UpdateModelRouting(m ModelConfig, connection, legacy, protocol bool) error {
	res, err := r.db.Exec(`UPDATE model_configs SET
		connection_id = CASE WHEN ? THEN NULLIF(?, '') ELSE connection_id END,
		upstream_base_url = CASE WHEN ? THEN ? ELSE upstream_base_url END,
		upstream_api_key = CASE WHEN ? THEN ? ELSE upstream_api_key END,
		upstream_model_id = CASE WHEN ? THEN ? ELSE upstream_model_id END,
		base_path = CASE WHEN ? THEN ? ELSE base_path END,
		request_template = CASE WHEN ? THEN ? ELSE request_template END,
		polling_template = CASE WHEN ? THEN ? ELSE polling_template END,
		ui_schema = CASE WHEN ? THEN ? ELSE ui_schema END
		WHERE id = ?`, connection, m.ConnectionID, legacy, m.UpstreamBaseURL, legacy, m.UpstreamAPIKey,
		protocol, m.UpstreamModelID, protocol, m.BasePath, protocol, string(m.RequestTemplate),
		protocol, nullableJSON(m.PollingTemplate), protocol, nullableJSON(m.UISchema), m.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// applyConnection 把连接池挂到模型上（读路径）。
func (m *ModelConfig) applyConnection(c APIConnection) {
	m.ConnectionEndpoints = c.Endpoints
	m.ConnectionPreset = c.Preset
	m.ConnectionFreeTrialConfirmed = c.FreeTrialConfirmed
	if len(c.Endpoints) == 0 {
		return
	}
	m.ConnectionBaseURL = c.Endpoints[0].BaseURL
	m.ConnectionCatalogPath = c.Endpoints[0].CatalogPath
	if len(c.Endpoints[0].APIKeys) > 0 {
		m.ConnectionAPIKey = c.Endpoints[0].APIKeys[0]
	}
}

func (r *SQLiteRepository) attachConnection(m *ModelConfig) error {
	if m.ConnectionID == "" {
		return nil
	}
	c, err := r.GetAPIConnection(m.ConnectionID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	m.applyConnection(c)
	return nil
}

func (r *SQLiteRepository) DeleteAPIConnection(id string) error {
	res, err := r.db.Exec(`DELETE FROM api_connections WHERE id = ? AND NOT EXISTS (SELECT 1 FROM model_configs WHERE connection_id = ?)`, id, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	if _, err := r.GetAPIConnection(id); err != nil {
		return err
	}
	return ErrConnectionInUse
}
