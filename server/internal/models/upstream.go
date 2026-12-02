package models

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
)

// 全局上游配置所在的 settings key。
const (
	SettingBaseDomain     = "base_domain"
	SettingUpstreamAPIKey = "upstream_api_key"
)

// UpstreamSettings 是 ResolveUpstream 读全局配置用的最小接口（settings.Repository 直接满足）。
type UpstreamSettings interface {
	Get(key string) (string, error)
}

// WireModelID 返回发送给上游的模型 ID。旧模型沿用本地标识。
func (m ModelConfig) WireModelID() string {
	if m.UpstreamModelID != "" {
		return m.UpstreamModelID
	}
	return m.ModelID
}

// HasOwnUpstream 报告模型是否单独配置了上游（地址和 Key 都非空才算）。
func (m *ModelConfig) HasOwnUpstream() bool {
	return m != nil && strings.TrimSpace(m.UpstreamBaseURL) != "" && strings.TrimSpace(m.UpstreamAPIKey) != ""
}

// ResolveUpstream 是调上游时取地址与 Key 的唯一入口（支持每模型独立上游与多地址多 Key 连接）。
//
// 模型绑定了 API 连接时，按连接里保存的（地址, Key）顺序轮询；只配了单地址单 Key 的旧数据
// 仍然可用。没有绑定时用模型自己的独立上游，否则（含 m == nil，即调用与具体模型无关）读全局
// settings.base_domain + settings.upstream_api_key。返回值可能为空串，由调用方按各自场景报
// “未配置”；err 只表示配置不可用（未配置、免费档未确认、读取全局配置失败）。
func ResolveUpstream(m *ModelConfig, global UpstreamSettings) (baseURL, apiKey string, err error) {
	return ResolveUpstreamForTask(m, global, "")
}

// ErrUpstreamRouteChanged：任务提交时记录的上游（地址 + Key 指纹）已不在当前连接里。
// 调用方应让任务失败并提示重新提交，绝不静默换一个账号继续，否则可能跨账户计费。
var ErrUpstreamRouteChanged = errors.New("任务记录的上游连接已变更，请重新提交")

// PeekUpstream 取连接的第一对（地址, Key），不推进轮询。用于需要“先注册、后生成”必须
// 落在同一账号的链路（如 Seedance 素材注册）。没有绑定连接时等同于 ResolveUpstream。
func PeekUpstream(m *ModelConfig, global UpstreamSettings) (baseURL, apiKey string, err error) {
	if m == nil || m.ConnectionID == "" {
		return ResolveUpstream(m, global)
	}
	if m.ConnectionPreset != "" && !m.ConnectionFreeTrialConfirmed {
		return "", "", ErrConnectionFreeTrialUnconfirmed
	}
	creds, err := connectionCredentials(m)
	if err != nil {
		return "", "", err
	}
	return creds[0].BaseURL, creds[0].APIKey, nil
}

// ResolveUpstreamForTask 按任务记录的上游指纹取同一对（地址, Key）。
// fingerprint 为空表示首次执行：在连接池里轮询选一对。指纹非空但已不在池里时返回
// ErrUpstreamRouteChanged，调用方不得改用别的账号重试。
func ResolveUpstreamForTask(m *ModelConfig, global UpstreamSettings, fingerprint string) (baseURL, apiKey string, err error) {
	if m != nil && m.ConnectionID != "" {
		unconfirmed := m.ConnectionPreset != "" && !m.ConnectionFreeTrialConfirmed
		if fingerprint == "" && unconfirmed {
			return "", "", ErrConnectionFreeTrialUnconfirmed
		}
		creds, err := connectionCredentials(m)
		if err != nil {
			if fingerprint != "" {
				return "", "", ErrUpstreamRouteChanged
			}
			return "", "", err
		}
		if fingerprint != "" {
			for _, c := range creds {
				if UpstreamFingerprint(c.BaseURL, c.APIKey) == fingerprint {
					if unconfirmed {
						return "", "", ErrConnectionFreeTrialUnconfirmed
					}
					return c.BaseURL, c.APIKey, nil
				}
			}
			return "", "", ErrUpstreamRouteChanged
		}
		c := nextConnectionCredential(m.ConnectionID, creds)
		return c.BaseURL, c.APIKey, nil
	}
	if m.HasOwnUpstream() {
		base, key := NormalizeUpstreamBaseURL(m.UpstreamBaseURL), strings.TrimSpace(m.UpstreamAPIKey)
		if fingerprint != "" && UpstreamFingerprint(base, key) != fingerprint {
			return "", "", ErrUpstreamRouteChanged
		}
		return base, key, nil
	}
	if global == nil {
		return "", "", errors.New("全局上游配置未接入")
	}
	if baseURL, err = global.Get(SettingBaseDomain); err != nil {
		return "", "", err
	}
	if apiKey, err = global.Get(SettingUpstreamAPIKey); err != nil {
		return "", "", err
	}
	baseURL = NormalizeUpstreamBaseURL(baseURL)
	if fingerprint != "" && UpstreamFingerprint(baseURL, apiKey) != fingerprint {
		return "", "", ErrUpstreamRouteChanged
	}
	return baseURL, apiKey, nil
}

// roundRobinCounters 按连接保存游标。多个模型共用同一个 API 连接时共享轮询，
// 但不同连接必须互不推进；否则无关连接上的请求会改变本连接下次选中的 Key。
var roundRobinCounters sync.Map // map[string]*atomic.Uint64

func nextConnectionCredential(connectionID string, creds []ConnectionCredential) ConnectionCredential {
	poolID := connectionID
	if poolID == "" {
		// 测试或旧调用方没有持久连接 ID 时，以有序凭据池的指纹构造稳定、不含 Key 明文的 ID。
		parts := make([]string, 0, len(creds))
		for _, c := range creds {
			parts = append(parts, UpstreamFingerprint(c.BaseURL, c.APIKey))
		}
		sum := sha256.Sum256([]byte(strings.Join(parts, "\\n")))
		poolID = "pool:" + hex.EncodeToString(sum[:])
	}
	value, _ := roundRobinCounters.LoadOrStore(poolID, &atomic.Uint64{})
	counter := value.(*atomic.Uint64)
	return creds[int(counter.Add(1)-1)%len(creds)]
}

// connectionCredentials 把模型绑定的连接展开成轮询序列；只剩单地址单 Key 的旧数据也能用。
func connectionCredentials(m *ModelConfig) ([]ConnectionCredential, error) {
	if creds := m.ConnectionEndpoints; len(creds) > 0 {
		out := make([]ConnectionCredential, 0, len(creds))
		for _, ep := range creds {
			base := NormalizeUpstreamBaseURL(ep.BaseURL)
			if base == "" {
				continue
			}
			for _, key := range ep.APIKeys {
				key = strings.TrimSpace(key)
				if key == "" {
					continue
				}
				out = append(out, ConnectionCredential{BaseURL: base, APIKey: key, CatalogPath: ep.CatalogPath})
			}
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	if m.ConnectionBaseURL != "" && m.ConnectionAPIKey != "" {
		return []ConnectionCredential{{
			BaseURL:     NormalizeUpstreamBaseURL(m.ConnectionBaseURL),
			APIKey:      strings.TrimSpace(m.ConnectionAPIKey),
			CatalogPath: m.ConnectionCatalogPath,
		}}, nil
	}
	return nil, errors.New("模型绑定的 API 连接未配置")
}

// NormalizeUpstreamBaseURL 去掉地址首尾空白、末尾的 "/" 和一段 "/v1"（不区分大小写）。
//
// 上游地址约定填 newapi 根地址：画布生成拼 base + base_path（种子里的 base_path 自带 /v1），
// Agent 与剧本生成在 base 后补 /v1。用户常直接粘贴 "https://x/v1"，不去掉就会在画布生成
// 路径拼出 /v1/v1。保存时规范化一次，解析出口（ResolveUpstream）再兜一次存量旧值。
func NormalizeUpstreamBaseURL(s string) string {
	s = strings.TrimRight(strings.TrimSpace(s), "/")
	if n := len(s); n >= 3 && strings.EqualFold(s[n-3:], "/v1") {
		s = strings.TrimRight(s[:n-3], "/")
	}
	return s
}

// UpstreamFingerprint 标识"哪个上游账号"：规范化地址 + "#" + Key 的 sha256 前 16 个十六进制字符。
// 不含 Key 明文，可以落库（生成任务记录提交时的上游，重启续轮询时比对）。
func UpstreamFingerprint(baseURL, apiKey string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(apiKey)))
	return NormalizeUpstreamBaseURL(baseURL) + "#" + hex.EncodeToString(sum[:])[:16]
}

// GlobalWithKey 包一层全局配置：upstream_api_key 改由 key() 提供，其余 key 照常读 s。
// 给沿用“按用户解析 Key”接口（UpstreamKeyLookup 等）的调用方接入 ResolveUpstream。
func GlobalWithKey(s UpstreamSettings, key func() (string, error)) UpstreamSettings {
	return globalWithKey{s: s, key: key}
}

type globalWithKey struct {
	s   UpstreamSettings
	key func() (string, error)
}

func (g globalWithKey) Get(k string) (string, error) {
	if k == SettingUpstreamAPIKey && g.key != nil {
		return g.key()
	}
	if g.s == nil {
		return "", errors.New("全局上游配置未接入")
	}
	return g.s.Get(k)
}

// ErrUpstreamUnpaired：独立上游的地址与 Key 只给了一项。
var ErrUpstreamUnpaired = errors.New("单独配置上游时，地址和 API Key 都必须填写")

// SetUpstream 写入（两项都非空）或清空（两项都为空）模型的独立上游。不经 builtin 的
// user_overrides 机制——这是本机字段，内置数据升级不会碰它。
func (r *SQLiteRepository) SetUpstream(id int64, baseURL, apiKey string) error {
	if (baseURL == "") != (apiKey == "") {
		return ErrUpstreamUnpaired
	}
	res, err := r.db.Exec(`UPDATE model_configs SET upstream_base_url = ?, upstream_api_key = ? WHERE id = ?`, baseURL, apiKey, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
