package upstream

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
	"github.com/vmihailenco/msgpack/v5"
)

const maxFishAudioBytes = 32 << 20

// CallFishAudioTTS 走 Fish Audio 的原生 MessagePack 协议，而不是 OpenAI /audio/speech。
// 模板仍用 JSON 供画布插值；模型 ID 单独放在请求头，且不会回退到默认的付费模型。
func (c *Client) CallFishAudioTTS(ctx context.Context, apiKey, modelID string, payload json.RawMessage) (*CallResult, error) {
	if !models.IsFishAudioFreeModel(modelID) {
		return nil, errors.New("Fish Audio 免费协议仅支持 s3-pro-free 和 s2.1-pro-free")
	}
	base, err := models.FishAudioOrigin(c.baseURL)
	if err != nil {
		return nil, err
	}
	if apiKey == "" {
		return nil, errors.New("请为 Fish Audio 配置 API Key")
	}

	var body struct {
		Protocol    string `json:"$protocol" msgpack:"-"`
		Text        string `json:"text" msgpack:"text"`
		Format      string `json:"format" msgpack:"format"`
		ReferenceID string `json:"reference_id" msgpack:"reference_id,omitempty"`
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return nil, errors.New("Fish Audio 请求模板仅支持 text、format 和可选的 reference_id")
	}
	if strings.TrimSpace(body.Text) == "" || body.Format != "mp3" {
		return nil, errors.New("Fish Audio 需要非空文本，输出格式请使用 mp3")
	}
	body.ReferenceID = strings.TrimSpace(body.ReferenceID)
	packed, err := msgpack.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("编码 Fish Audio 请求: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+models.FishAudioTTSPath, bytes.NewReader(packed))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/msgpack")
	req.Header.Set("Accept", "audio/mpeg, application/octet-stream")
	req.Header.Set("Model", modelID)
	// 不跟随重定向：避免转发凭据或把一次合成变成第二次请求。
	client := *c.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, &CallError{Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 上游的原始报错可能回显凭据或文本，不写入日志和任务记录。
		message := "Fish Audio 未能完成语音合成"
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			message = "Fish Audio 拒绝了 API Key 或该模型权限"
		case http.StatusPaymentRequired:
			message = "Fish Audio 拒绝了本次请求，请检查账号的免费模型资格与额度"
		case http.StatusTooManyRequests:
			message = "Fish Audio 暂时限流或已达到免费用量限制，请稍后再试"
		}
		return nil, &CallError{StatusCode: resp.StatusCode, Body: message}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxFishAudioBytes+1))
	if err != nil {
		return nil, &CallError{Err: err}
	}
	if len(raw) > maxFishAudioBytes {
		return nil, errors.New("Fish Audio 返回的音频过大，请缩短文本后再试")
	}
	// SDK 直接读取音频字节；兼容 octet-stream，但不能把错误页/JSON 当 MP3 保存。
	if len(raw) < 3 || (!bytes.HasPrefix(raw, []byte("ID3")) && !(raw[0] == 0xff && raw[1]&0xe0 == 0xe0)) {
		return nil, errors.New("Fish Audio 没有返回有效的 MP3 音频")
	}
	return &CallResult{StatusCode: resp.StatusCode,
		OutputURLs: []string{"data:audio/mpeg;base64," + base64.StdEncoding.EncodeToString(raw)}}, nil
}
