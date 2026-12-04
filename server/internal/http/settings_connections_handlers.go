package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	nethttp "net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

const (
	defaultConnectionCatalogPath = "/v1/models"
	maxConnectionCatalogBytes    = 2 << 20
	// 一个连接的地址与 Key 上限：够用又避免把设置页变成批量 Key 导入器。
	maxConnectionEndpoints = 10
	maxConnectionKeys      = 50
)

// Agnes 两个区的 API 地址。国内站 Key 与国际站 Key 不通用，因此各自是独立的预设连接。
var agnesRegions = map[string]struct {
	name        string
	baseURL     string
	catalogPath string
	pricingURL  string
}{
	"cn": {
		name: "Agnes 国内站", baseURL: "https://api.agnes-ai.cn/v1", catalogPath: "/v1/models",
		pricingURL: "https://www.agnes-ai.cn/zh-Hans/docs/pricing",
	},
	"international": {
		name: "Agnes 国际站", baseURL: "https://apihub.agnes-ai.com/v1", catalogPath: "/v1/models",
		pricingURL: "https://www.agnes-ai.com/zh-Hans/docs/pricing",
	},
}

func agnesPresetForRegion(region string) (models.APIConnection, bool) {
	r, ok := agnesRegions[region]
	if !ok {
		return models.APIConnection{}, false
	}
	preset := models.PresetAgnesCN
	if region == "international" {
		preset = models.PresetAgnesInternational
	}
	return models.APIConnection{
		Name:   r.name,
		Preset: preset,
		Endpoints: []models.ConnectionEndpoint{{
			BaseURL: models.NormalizeUpstreamBaseURL(r.baseURL), CatalogPath: r.catalogPath,
		}},
	}, true
}

// agnesPricingURLs 供前端提示"三个免费模型的价格页"，避免前端写死公网地址。
func agnesPricingURLs() map[string]string {
	out := make(map[string]string, len(agnesRegions))
	for region, r := range agnesRegions {
		out[region] = r.pricingURL
	}
	return out
}

type apiConnectionStore interface {
	ListAPIConnections() ([]models.APIConnection, error)
	GetAPIConnection(id string) (models.APIConnection, error)
	CreateAPIConnection(c models.APIConnection) error
	UpdateAPIConnection(c models.APIConnection) error
	DeleteAPIConnection(id string) error
}

type connectionSettingsHandler struct{ store apiConnectionStore }

func registerConnectionRoutes(r chi.Router, h *modelSettingsHandler) {
	store, ok := h.d.ModelUpstream.(apiConnectionStore)
	if !ok {
		return
	}
	c := connectionSettingsHandler{store: store}
	r.Get("/connections", c.list)
	r.Post("/connections", c.create)
	// Agnes 免费预设走一次性写入（地区 + Key 集合），与通用连接的增删改语义不同。
	// chi 里静态段 /connections/agnes 优先于 /connections/{id}，不会被子路由吞掉。
	r.Post("/connections/agnes", h.agnes)
	r.Put("/connections/{id}", c.update)
	r.Delete("/connections/{id}", c.delete)
	r.Get("/connections/{id}/models", c.catalog)
}

// apiEndpointView 是一个地址及其下挂 Key 的掩码列表；Key 明文永不出 sidecar。
type apiEndpointView struct {
	BaseURL       string   `json:"baseURL"`
	CatalogPath   string   `json:"catalogPath"`
	APIKeysMasked []string `json:"apiKeysMasked"`
}

type apiConnectionView struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	BaseURL      string            `json:"baseURL"`
	APIKeyMasked string            `json:"apiKeyMasked"`
	CatalogPath  string            `json:"catalogPath"`
	Endpoints    []apiEndpointView `json:"endpoints"`
	Preset       string            `json:"preset,omitempty"`
	// FreeTrialConfirmed 只对预设免费连接有意义：未确认时 sidecar 拒绝调用，避免静默按刊例价扣费。
	FreeTrialConfirmed bool `json:"freeTrialConfirmed"`
}

func toAPIConnectionView(c models.APIConnection) apiConnectionView {
	v := apiConnectionView{ID: c.ID, Name: c.Name, Preset: c.Preset, FreeTrialConfirmed: c.FreeTrialConfirmed}
	if len(c.Endpoints) > 0 {
		v.BaseURL, v.CatalogPath = c.Endpoints[0].BaseURL, c.Endpoints[0].CatalogPath
		if len(c.Endpoints[0].APIKeys) > 0 {
			v.APIKeyMasked = maskAPIKey(c.Endpoints[0].APIKeys[0])
		}
	}
	v.Endpoints = make([]apiEndpointView, 0, len(c.Endpoints))
	for _, ep := range c.Endpoints {
		ev := apiEndpointView{BaseURL: ep.BaseURL, CatalogPath: ep.CatalogPath, APIKeysMasked: []string{}}
		for _, key := range ep.APIKeys {
			ev.APIKeysMasked = append(ev.APIKeysMasked, maskAPIKey(key))
		}
		v.Endpoints = append(v.Endpoints, ev)
	}
	return v
}

func (h connectionSettingsHandler) list(w nethttp.ResponseWriter, _ *nethttp.Request) {
	connections, err := h.store.ListAPIConnections()
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	out := make([]apiConnectionView, 0, len(connections))
	for _, c := range connections {
		out = append(out, toAPIConnectionView(c))
	}
	writeJSON(w, nethttp.StatusOK, map[string]any{"data": out})
}

func (h connectionSettingsHandler) create(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, _, err := readAPIConnection(w, r, "")
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	c.ID = uuid.NewString()
	if err := h.store.CreateAPIConnection(c); err != nil {
		writeConnectionError(w, err)
		return
	}
	c, err = h.store.GetAPIConnection(c.ID)
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	writeJSON(w, nethttp.StatusCreated, toAPIConnectionView(c))
}

func (h connectionSettingsHandler) update(w nethttp.ResponseWriter, r *nethttp.Request) {
	id := chi.URLParam(r, "id")
	current, err := h.store.GetAPIConnection(id)
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	c, input, err := readAPIConnection(w, r, id)
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	c.Preset = current.Preset
	c = mergeKeptKeys(c, current, input.appendedRows)
	if err := validateConnectionKeyCount(c); err != nil {
		writeConnectionError(w, err)
		return
	}
	if err := validateAgnesConnectionEndpoints(c); err != nil {
		writeConnectionError(w, err)
		return
	}
	for _, ep := range c.Endpoints {
		if len(ep.APIKeys) == 0 {
			// 换了地址却没有重填 Key：旧 Key 只对旧地址有效，必须让用户显式重新输入。
			writeConnectionError(w, scValidation("apiKey", "修改上游地址或删除全部 Key 时，请重新填写该地址的 API Key"))
			return
		}
	}
	// Key 变了就是另一批账户，只有本次显式确认才算确认。旧客户端未改 Key 且省略
	// 确认字段时沿用旧值；显式 false 则始终撤销，不能与旧值做 OR。
	if !connectionKeysChanged(current, c) && input.freeTrialConfirmed == nil {
		c.FreeTrialConfirmed = current.FreeTrialConfirmed
	}
	if err := h.store.UpdateAPIConnection(c); err != nil {
		writeConnectionError(w, err)
		return
	}
	c, err = h.store.GetAPIConnection(c.ID)
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	writeJSON(w, nethttp.StatusOK, toAPIConnectionView(c))
}

func (h connectionSettingsHandler) delete(w nethttp.ResponseWriter, r *nethttp.Request) {
	if err := h.store.DeleteAPIConnection(chi.URLParam(r, "id")); err != nil {
		writeConnectionError(w, err)
		return
	}
	w.WriteHeader(nethttp.StatusNoContent)
}

// agnes 是一次性写入一个地区的 Agnes Key 集合：国内站与国际站的 Key 不通用，必须分开保存。
func (h *modelSettingsHandler) agnes(w nethttp.ResponseWriter, r *nethttp.Request) {
	store, ok := h.d.ModelUpstream.(apiConnectionStore)
	if !ok {
		writeConnectionError(w, scValidation("", "当前版本不支持 API 连接"))
		return
	}
	var body struct {
		Region             string   `json:"region"`
		APIKeys            []string `json:"apiKeys"`
		ReplaceKeys        bool     `json:"replaceKeys"`
		FreeTrialConfirmed bool     `json:"freeTrialConfirmed"`
	}
	if err := scDecodeStrict(w, r, &body); err != nil {
		writeConnectionError(w, err)
		return
	}
	preset, ok := agnesPresetForRegion(strings.TrimSpace(body.Region))
	if !ok {
		writeConnectionError(w, scValidation("region", "地区只能是 cn 或 international"))
		return
	}
	keys, err := parseConnectionKeys(body.APIKeys)
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	existing, err := findByPreset(store, preset.Preset)
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	if existing == nil {
		preset.Endpoints[0].APIKeys = keys
		if err := validateConnectionKeyCount(preset); err != nil {
			writeConnectionError(w, err)
			return
		}
		preset.FreeTrialConfirmed = body.FreeTrialConfirmed && len(keys) > 0
		preset.ID = uuid.NewString()
		if err := store.CreateAPIConnection(preset); err != nil {
			writeConnectionError(w, err)
			return
		}
		existing = &preset
	} else {
		if err := validateAgnesConnectionEndpoints(*existing); err != nil {
			writeConnectionError(w, err)
			return
		}
		ep := existing.Endpoints[0]
		if body.ReplaceKeys || len(keys) > 0 {
			seen := map[string]bool{}
			next := make([]string, 0, len(ep.APIKeys)+len(keys))
			if !body.ReplaceKeys {
				for _, k := range ep.APIKeys {
					seen[k] = true
					next = append(next, k)
				}
			}
			for _, k := range keys {
				if !seen[k] {
					seen[k] = true
					next = append(next, k)
				}
			}
			ep.APIKeys = next
			existing.Endpoints[0] = ep
		}
		if err := validateConnectionKeyCount(*existing); err != nil {
			writeConnectionError(w, err)
			return
		}
		existing.FreeTrialConfirmed = body.FreeTrialConfirmed && len(ep.APIKeys) > 0
		if err := store.UpdateAPIConnection(*existing); err != nil {
			writeConnectionError(w, err)
			return
		}
	}
	got, err := store.GetAPIConnection(existing.ID)
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	if err := h.ensureAgnesModels(got); err != nil {
		writeConnectionError(w, err)
		return
	}
	writeJSON(w, nethttp.StatusOK, toAPIConnectionView(got))
}

func findByPreset(store apiConnectionStore, preset string) (*models.APIConnection, error) {
	list, err := store.ListAPIConnections()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Preset == preset {
			return &list[i], nil
		}
	}
	return nil, nil
}

// validateConnectionKeyCount 检查实际将落库的完整 Key 集合，不能只数本次新增的 Key。
func validateConnectionKeyCount(c models.APIConnection) error {
	total := 0
	for _, ep := range c.Endpoints {
		total += len(ep.APIKeys)
	}
	if total > maxConnectionKeys {
		return scValidation("apiKeys", "一个连接最多保存 50 个 API Key")
	}
	return nil
}

// 免费预设是地区专用凭据，通用连接更新接口也不能修改它的地址或目录。
func validateAgnesConnectionEndpoints(c models.APIConnection) error {
	region := ""
	switch c.Preset {
	case models.PresetAgnesCN:
		region = "cn"
	case models.PresetAgnesInternational:
		region = "international"
	default:
		return nil
	}
	preset, _ := agnesPresetForRegion(region)
	if len(c.Endpoints) != 1 || c.Endpoints[0].BaseURL != preset.Endpoints[0].BaseURL {
		return scValidation("baseURL", "Agnes 预设连接必须使用所选地区的官方地址")
	}
	if c.Endpoints[0].CatalogPath != preset.Endpoints[0].CatalogPath {
		return scValidation("catalogPath", "Agnes 预设连接必须使用官方模型目录")
	}
	return nil
}

func writeConnectionError(w nethttp.ResponseWriter, err error) {
	var validation *SettingsValidationError
	switch {
	case errors.As(err, &validation):
		scWriteError(w, err)
	case errors.Is(err, models.ErrNotFound):
		writeJSON(w, nethttp.StatusNotFound, map[string]any{"error": "连接不存在"})
	case errors.Is(err, models.ErrConnectionKeyRequired):
		scWriteError(w, scValidation("apiKey", "更改上游地址时请重新填写 API Key"))
	case errors.Is(err, models.ErrConnectionInUse):
		writeJSON(w, nethttp.StatusConflict, map[string]any{"error": "此连接正在被模型使用"})
	default:
		// 避免把存储层错误细节中的连接凭据写入响应或日志。
		writeJSON(w, nethttp.StatusInternalServerError, map[string]any{"error": "连接设置操作失败"})
	}
}

type connectionEndpointInput struct {
	BaseURL     string   `json:"baseURL"`
	CatalogPath string   `json:"catalogPath"`
	APIKeys     []string `json:"apiKeys"`
	AppendKeys  []string `json:"appendKeys"`
}

type apiConnectionInputState struct {
	appendedRows       []bool
	freeTrialConfirmed *bool
}

// readAPIConnection 解析请求体；保留追加 Key 与确认字段是否出现的信息供更新时合并。
func readAPIConnection(w nethttp.ResponseWriter, r *nethttp.Request, id string) (models.APIConnection, *apiConnectionInputState, error) {
	var body struct {
		Name               string                    `json:"name"`
		BaseURL            string                    `json:"baseURL"`
		APIKey             *string                   `json:"apiKey"`
		CatalogPath        string                    `json:"catalogPath"`
		Endpoints          []connectionEndpointInput `json:"endpoints"`
		FreeTrialConfirmed *bool                     `json:"freeTrialConfirmed"`
	}
	if err := scDecodeStrict(w, r, &body); err != nil {
		return models.APIConnection{}, nil, err
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return models.APIConnection{}, nil, scValidation("name", "连接名称须为 1 到 64 个字")
	}
	inputs := body.Endpoints
	if len(inputs) == 0 {
		// 兼容旧视图：单地址单 Key 平铺字段。前端新版应改用 endpoints。
		if strings.TrimSpace(body.BaseURL) == "" {
			return models.APIConnection{}, nil, scValidation("baseURL", "请填写上游地址")
		}
		ep := connectionEndpointInput{BaseURL: body.BaseURL, CatalogPath: body.CatalogPath}
		if body.APIKey != nil {
			ep.APIKeys = []string{*body.APIKey}
		}
		inputs = []connectionEndpointInput{ep}
	}
	if len(inputs) > maxConnectionEndpoints {
		return models.APIConnection{}, nil, scValidation("endpoints", "一个连接最多保存 10 个地址")
	}
	c := models.APIConnection{ID: id, Name: name, FreeTrialConfirmed: body.FreeTrialConfirmed != nil && *body.FreeTrialConfirmed}
	appended := make([]bool, 0, len(inputs))
	seenBase := map[string]bool{}
	totalKeys := 0
	for _, in := range inputs {
		base, err := parseConnectionBaseURL(in.BaseURL)
		if err != nil {
			return models.APIConnection{}, nil, err
		}
		baseURL := models.NormalizeUpstreamBaseURL(base.String())
		if seenBase[baseURL] {
			return models.APIConnection{}, nil, scValidation("baseURL", "同一个连接里不能重复填写相同地址")
		}
		seenBase[baseURL] = true
		catalog, err := parseConnectionCatalogPath(in.CatalogPath)
		if err != nil {
			return models.APIConnection{}, nil, err
		}
		keys, err := parseConnectionKeys(in.APIKeys)
		if err != nil {
			return models.APIConnection{}, nil, err
		}
		onlyAppending := len(in.AppendKeys) > 0 && len(in.APIKeys) == 0
		appendedRows, err := parseConnectionKeys(in.AppendKeys)
		if err != nil {
			return models.APIConnection{}, nil, err
		}
		keys = appendUnique(keys, appendedRows...)
		if len(keys) == 0 && id == "" {
			return models.APIConnection{}, nil, scValidation("apiKeys", "每个地址至少需要一个 API Key")
		}
		totalKeys += len(keys)
		appended = append(appended, onlyAppending)
		c.Endpoints = append(c.Endpoints, models.ConnectionEndpoint{
			BaseURL: baseURL, CatalogPath: catalog.EscapedPath(), APIKeys: keys,
		})
	}
	if totalKeys > maxConnectionKeys {
		return models.APIConnection{}, nil, scValidation("apiKeys", "一个连接最多保存 50 个 API Key")
	}
	return c, &apiConnectionInputState{appendedRows: appended, freeTrialConfirmed: body.FreeTrialConfirmed}, nil
}

// mergeKeptKeys 把更新请求里没重填 Key 的地址按同一个地址沿用旧 Key；只追加 Key 的地址把
// 旧 Key 接在前面。旧地址没有的地址必须自带 Key，否则 update 会拒绝。
func mergeKeptKeys(next, current models.APIConnection, appended []bool) models.APIConnection {
	old := map[string][]string{}
	for _, ep := range current.Endpoints {
		old[ep.BaseURL] = ep.APIKeys
	}
	for i, ep := range next.Endpoints {
		kept, ok := old[ep.BaseURL]
		if !ok {
			continue
		}
		if i < len(appended) && appended[i] {
			next.Endpoints[i].APIKeys = appendUnique(append([]string{}, kept...), ep.APIKeys...)
			continue
		}
		if len(ep.APIKeys) == 0 {
			next.Endpoints[i].APIKeys = kept
		}
	}
	return next
}

func connectionKeysChanged(current, next models.APIConnection) bool {
	if len(current.Endpoints) != len(next.Endpoints) {
		return true
	}
	for i := range current.Endpoints {
		if current.Endpoints[i].BaseURL != next.Endpoints[i].BaseURL ||
			strings.Join(current.Endpoints[i].APIKeys, "\x00") != strings.Join(next.Endpoints[i].APIKeys, "\x00") {
			return true
		}
	}
	return false
}

func parseConnectionKeys(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	for _, k := range raw {
		if strings.TrimSpace(k) == "" {
			continue
		}
		key, err := normalizeAPIKey(k)
		if err != nil {
			return nil, err
		}
		out = appendUnique(out, key)
	}
	return out, nil
}

func appendUnique(dst []string, values ...string) []string {
	seen := make(map[string]bool, len(dst)+len(values))
	for _, v := range dst {
		seen[v] = true
	}
	for _, v := range values {
		if v != "" && !seen[v] {
			dst = append(dst, v)
			seen[v] = true
		}
	}
	return dst
}

func parseConnectionBaseURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(raw, "?#\\") || hasInvalidConnectionPath(u.Path) {
		return nil, scValidation("baseURL", "上游地址必须是完整的 HTTP 或 HTTPS 地址，且不能包含账号、查询参数或片段")
	}
	return u, nil
}

func parseConnectionCatalogPath(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = defaultConnectionCatalogPath
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") ||
		strings.HasPrefix(u.Path, "//") || strings.ContainsAny(raw, "?#") || hasInvalidConnectionPath(u.Path) {
		return nil, scValidation("catalogPath", "模型目录须是以单个 / 开头的同源路径，且不能包含查询参数或片段")
	}
	return u, nil
}

func hasInvalidConnectionPath(path string) bool {
	return strings.ContainsRune(path, '\\') || strings.IndexFunc(path, unicode.IsControl) >= 0
}

var connectionCatalogClient = func() *nethttp.Client {
	transport := nethttp.DefaultTransport.(*nethttp.Transport).Clone()
	transport.Proxy = nil
	return &nethttp.Client{
		Transport: transport,
		Timeout:   15 * time.Second,
		CheckRedirect: func(_ *nethttp.Request, _ []*nethttp.Request) error {
			return nethttp.ErrUseLastResponse
		},
	}
}()

// connectionCredential 是读取模型目录用的一个（地址, Key）。
type connectionCredential struct {
	BaseURL     string
	CatalogPath string
	APIKey      string
}

func (h connectionSettingsHandler) catalog(w nethttp.ResponseWriter, r *nethttp.Request) {
	c, err := h.store.GetAPIConnection(chi.URLParam(r, "id"))
	if err != nil {
		writeConnectionError(w, err)
		return
	}
	creds := c.Credentials()
	if len(creds) == 0 {
		writeJSON(w, nethttp.StatusBadRequest, map[string]any{"error": "该连接还没有可用的 API Key"})
		return
	}
	cred, ok := pickCredential(creds, c.Endpoints, r.URL.Query())
	if !ok {
		writeJSON(w, nethttp.StatusBadRequest, map[string]any{"error": "指定的地址或 Key 不存在"})
		return
	}
	ids, ok := fetchConnectionCatalogForCredential(r.Context(), cred)
	if !ok {
		writeJSON(w, nethttp.StatusBadGateway, map[string]any{"error": "无法读取上游模型目录"})
		return
	}
	writeJSON(w, nethttp.StatusOK, map[string]any{"data": ids})
}

// pickCredential 支持 ?endpoint=N&key=N 指定读目录用的地址与该地址下的 Key（与前端目录抽屉一致）；
// 也兼容只传 ?key=N 的旧语义（跨地址顺序编号）。缺省用第一个地址的第一个 Key。
func pickCredential(creds []models.ConnectionCredential, endpoints []models.ConnectionEndpoint, q url.Values) (models.ConnectionCredential, bool) {
	if raw := strings.TrimSpace(q.Get("endpoint")); raw != "" {
		ep, err := strconv.Atoi(raw)
		if err != nil || ep < 0 || ep >= len(endpoints) {
			return models.ConnectionCredential{}, false
		}
		keys := endpoints[ep].APIKeys
		idx := 0
		if rawKey := strings.TrimSpace(q.Get("key")); rawKey != "" {
			n, err := strconv.Atoi(rawKey)
			if err != nil || n < 0 || n >= len(keys) {
				return models.ConnectionCredential{}, false
			}
			idx = n
		}
		if idx >= len(keys) {
			return models.ConnectionCredential{}, false
		}
		return models.ConnectionCredential{
			BaseURL:     models.NormalizeUpstreamBaseURL(endpoints[ep].BaseURL),
			APIKey:      keys[idx],
			CatalogPath: endpoints[ep].CatalogPath,
		}, true
	}
	idx := 0
	if raw := strings.TrimSpace(q.Get("key")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return models.ConnectionCredential{}, false
		}
		idx = n
	}
	if idx < 0 || idx >= len(creds) {
		return models.ConnectionCredential{}, false
	}
	return creds[idx], true
}

func fetchConnectionCatalogForCredential(ctx context.Context, c models.ConnectionCredential) ([]string, bool) {
	base, err := parseConnectionBaseURL(c.BaseURL)
	if err != nil {
		return nil, false
	}
	catalog, err := parseConnectionCatalogPath(c.CatalogPath)
	if err != nil || c.APIKey == "" {
		return nil, false
	}
	// 只取目录路径，保留连接的协议和主机。目录路径从上游站点根目录起算。
	base.Path, base.RawPath = catalog.Path, catalog.RawPath
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, base.String(), nil)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Accept", "application/json")
	resp, err := connectionCatalogClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxConnectionCatalogBytes+1))
	if err != nil || len(body) > maxConnectionCatalogBytes {
		return nil, false
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Data == nil {
		return nil, false
	}
	ids := make([]string, 0, len(payload.Data))
	seen := make(map[string]bool, len(payload.Data))
	for _, item := range payload.Data {
		id := item.ID
		if strings.TrimSpace(id) != "" && !seen[id] && !strings.Contains(id, c.APIKey) {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	return ids, true
}
