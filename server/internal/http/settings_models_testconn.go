package http

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	nethttp "net/http"
	"strings"
	"sync"
	"time"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// modelConnTestClient 是“测试连接”用的 HTTP 客户端；包级变量，测试可替换。
var modelConnTestClient = &nethttp.Client{Timeout: 15 * time.Second}

const (
	modelConnTestConcurrency = 4
	modelConnMaxBodyRunes    = 200
)

type modelConnResult struct {
	ID      int64  `json:"id"`
	ModelID string `json:"modelId"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	KeyOnly bool   `json:"keyOnly,omitempty"` // 账户接口只证明鉴权，不代表能合成或有额度。
}

type connGroupKey struct {
	baseURL, apiKey, catalogPath string
	fishAudio                    bool
}

// testConnection 按上游连接分组。通用模型只读目录，Fish Audio 只读账户接口；不发合成请求。
func (h *modelSettingsHandler) testConnection(w nethttp.ResponseWriter, r *nethttp.Request) {
	list, err := h.d.Models.List(false)
	if err != nil {
		scWriteError(w, err)
		return
	}
	results := make([]modelConnResult, len(list))
	names := make([]string, len(list)) // 实际发给上游的模型名，用于比对
	groups := map[connGroupKey][]int{}
	var order []connGroupKey
	for i := range list {
		m := &list[i]
		results[i] = modelConnResult{ID: m.ID, ModelID: m.ModelID}
		names[i] = upstreamModelName(m)
		base, key, err := models.ResolveUpstream(m, h.d.Settings)
		if err != nil {
			results[i].Message = "读取上游配置失败：" + redactKey(err.Error(), key)
			continue
		}
		base, key = strings.TrimSpace(base), strings.TrimSpace(key)
		if base == "" || key == "" {
			results[i].Message = "未配置上游地址或 API Key"
			continue
		}
		k := connGroupKey{baseURL: base, apiKey: key, catalogPath: m.ConnectionCatalogPath, fishAudio: m.UsesFishAudioTTS()}
		if k.fishAudio {
			k.catalogPath = "" // Fish 同一组凭据只查一次，不受目录栏设置影响。
		} else if m.ConnectionID != "" && k.catalogPath == "" {
			k.catalogPath = "/v1/models"
		}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], i)
	}

	sem := make(chan struct{}, modelConnTestConcurrency)
	var wg sync.WaitGroup
	for _, k := range order {
		wg.Add(1)
		sem <- struct{}{}
		go func(k connGroupKey, idxs []int) {
			defer wg.Done()
			defer func() { <-sem }()
			if k.fishAudio {
				msg, ok := checkFishAudioKey(r.Context(), k.baseURL, k.apiKey)
				for _, i := range idxs {
					results[i].OK, results[i].Message, results[i].KeyOnly = ok, msg, true
				}
				return
			}
			var ids map[string]bool
			var errMsg string
			if k.catalogPath == "" {
				ids, errMsg = fetchUpstreamModelIDs(r.Context(), k.baseURL, k.apiKey)
			} else if found, ok := fetchConnectionCatalogForCredential(r.Context(), models.ConnectionCredential{BaseURL: k.baseURL, APIKey: k.apiKey, CatalogPath: k.catalogPath}); ok {
				ids = make(map[string]bool, len(found))
				for _, id := range found {
					ids[id] = true
				}
			} else {
				errMsg = "获取模型目录失败，请检查 API 连接"
			}
			for _, i := range idxs {
				switch {
				case errMsg != "":
					results[i].Message = errMsg
				case ids[names[i]]:
					results[i].OK, results[i].Message = true, "成功"
				default:
					results[i].Message = fmt.Sprintf("网关上没有这个模型（%s）", names[i])
				}
			}
		}(k, groups[k])
	}
	wg.Wait()
	writeJSON(w, nethttp.StatusOK, map[string]any{"results": results})
}

// upstreamModelName 返回实际发给上游的模型名：请求模板顶层 model 是固定字符串时用它
// （如 seedance 2.5 编辑/延长的 model_id 不同，但模板里发的是同一个模型），否则用 model_id。
func upstreamModelName(m *models.ModelConfig) string {
	var tpl struct {
		Model any `json:"model"`
	}
	if json.Unmarshal(m.RequestTemplate, &tpl) == nil {
		if s, ok := tpl.Model.(string); ok && s != "" && !strings.Contains(s, "{{") {
			return s
		}
	}
	return m.ModelID
}

// fetchUpstreamModelIDs 请求 {base}/v1/models，成功返回模型 ID 集合；失败返回已脱敏的中文原因。
func fetchUpstreamModelIDs(ctx context.Context, baseURL, apiKey string) (map[string]bool, string) {
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, baseURL+"/v1/models", nil)
	if err != nil {
		return nil, "连接失败：" + redactKey(err.Error(), apiKey)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := modelConnTestClient.Do(req)
	if err != nil {
		return nil, "连接失败：" + redactKey(err.Error(), apiKey)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, "连接失败：" + redactKey(err.Error(), apiKey)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := strings.TrimSpace(string(body))
		if json.Unmarshal(body, &e) == nil && strings.TrimSpace(e.Error.Message) != "" {
			msg = strings.TrimSpace(e.Error.Message)
		}
		// 先脱敏再截断，避免 Key 被截成残片后漏过替换。
		msg = redactKey(msg, apiKey)
		if rs := []rune(msg); len(rs) > modelConnMaxBodyRunes {
			msg = string(rs[:modelConnMaxBodyRunes])
		}
		return nil, fmt.Sprintf("HTTP %d：%s", resp.StatusCode, msg)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, "连接失败：响应不是有效的模型列表"
	}
	ids := make(map[string]bool, len(payload.Data))
	for _, d := range payload.Data {
		ids[d.ID] = true
	}
	return ids, ""
}

// checkFishAudioKey 使用 SDK 的只读账户接口；不检查余额，也不提交合成任务。
func checkFishAudioKey(ctx context.Context, baseURL, apiKey string) (string, bool) {
	base, err := models.FishAudioOrigin(baseURL)
	if err != nil {
		return err.Error(), false
	}
	req, err := nethttp.NewRequestWithContext(ctx, nethttp.MethodGet, base+"/wallet/self/api-credit", nil)
	if err != nil {
		return "无法构造 Fish Audio 账户查询", false
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	client := *modelConnTestClient
	client.CheckRedirect = func(*nethttp.Request, []*nethttp.Request) error { return nethttp.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return "无法连接 Fish Audio 账户接口", false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Sprintf("Fish Audio 账户查询失败（HTTP %d），请检查服务地址和 API Key", resp.StatusCode), false
	}
	var account struct {
		Credit json.RawMessage `json:"credit"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&account); err != nil || len(account.Credit) == 0 || string(account.Credit) == "null" {
		return "Fish Audio 未返回有效的账户信息", false
	}
	return "Fish Audio API Key 鉴权通过；未合成音频，不代表免费额度可用", true
}

func redactKey(s, key string) string {
	if key == "" {
		return s
	}
	return strings.ReplaceAll(s, key, "***")
}
