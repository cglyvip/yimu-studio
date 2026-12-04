package imagehost

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"
)

const SettingKey = "image_host"
const maxImageBytes = 25 << 20

var ErrNotConfigured = errors.New("图床未配置")
var ErrUnsupportedMedia = errors.New("Chevereto 图床只支持图片")

type SettingsStore interface {
	Get(string) (string, error)
	Set(string, string) error
}

type ObjectReader interface {
	GetObject(context.Context, string) (io.ReadCloser, error)
}

type Fallback interface {
	Configured() bool
	Publish(context.Context, string) (string, error)
}

type Config struct {
	Enabled    bool   `json:"enabled"`
	Endpoint   string `json:"endpoint"`
	APIKey     string `json:"apiKey,omitempty"`
	Expiration string `json:"expiration,omitempty"`
}

type FieldError struct{ Field, Msg string }

func (e *FieldError) Error() string { return e.Msg }

// Normalize 保留完整的 HTTPS /api/1/upload endpoint，不接受 query、fragment 或 userinfo。
func (c Config) Normalize() (Config, error) {
	c.Endpoint = strings.TrimSpace(c.Endpoint)
	c.APIKey = strings.TrimSpace(c.APIKey)
	c.Expiration = strings.TrimSpace(c.Expiration)
	if len(c.Endpoint) > 1024 {
		return c, &FieldError{"endpoint", "图床地址过长"}
	}
	if c.Endpoint != "" {
		u, err := url.Parse(c.Endpoint)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimRight(u.Path, "/") != "/api/1/upload" {
			return c, &FieldError{"endpoint", "必须是完整的 HTTPS Chevereto /api/1/upload 地址"}
		}
		c.Endpoint = "https://" + u.Host + "/api/1/upload"
	}
	if len(c.APIKey) > 4096 {
		return c, &FieldError{"apiKey", "API Key 过长"}
	}
	if strings.IndexFunc(c.APIKey, unicode.IsSpace) >= 0 {
		return c, &FieldError{"apiKey", "API Key 不能包含空格"}
	}
	if len(c.Expiration) > 128 || strings.IndexFunc(c.Expiration, unicode.IsControl) >= 0 {
		return c, &FieldError{"expiration", "过期时间格式无效"}
	}
	if c.Enabled {
		if c.Endpoint == "" {
			return c, &FieldError{"endpoint", "启用图床时地址不能为空"}
		}
		if c.APIKey == "" {
			return c, &FieldError{"apiKey", "启用图床时 API Key 不能为空"}
		}
	}
	return c, nil
}

func Load(s SettingsStore) (Config, bool, error) {
	raw, err := s.Get(SettingKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return Config{}, false, err
	}
	var c Config
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return Config{}, false, fmt.Errorf("图床配置损坏: %w", err)
	}
	return c, true, nil
}

func Save(s SettingsStore, c Config) error {
	n, err := c.Normalize()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return s.Set(SettingKey, string(raw))
}

func Clear(s SettingsStore) error { return s.Set(SettingKey, "") }

type ProbeResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	URL     string `json:"url,omitempty"`
}

type Publisher struct {
	settings SettingsStore
	objects  ObjectReader
	fallback Fallback
	client   *http.Client
}

func NewPublisher(s SettingsStore, objects ObjectReader, fallback Fallback, clients ...*http.Client) *Publisher {
	client := &http.Client{
		Timeout: 2 * time.Minute,
		// 上传接口不允许跳转：跨主机跳转会把 X-API-Key 和表单里的 Key 一起发给别的站点。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if len(clients) > 0 && clients[0] != nil {
		client.Transport = clients[0].Transport
	}
	return &Publisher{settings: s, objects: objects, fallback: fallback, client: client}
}

func (p *Publisher) Configured() bool {
	if c, ok, err := Load(p.settings); err == nil && ok && c.Enabled && c.Endpoint != "" && c.APIKey != "" {
		return true
	}
	return p.fallback != nil && p.fallback.Configured()
}

// Publish 将图片优先发布到已启用的 Chevereto；其它媒体保持既有对象存储路径。
func (p *Publisher) Publish(ctx context.Context, mediaKey string) (string, error) {
	c, ok, err := Load(p.settings)
	if err != nil {
		return "", err
	}
	if ok && c.Enabled {
		if p.objects == nil {
			return "", errors.New("图床本地文件存储不可用")
		}
		rc, err := p.objects.GetObject(ctx, mediaKey)
		if err != nil {
			return "", errors.New("读取本机媒体失败")
		}
		head := make([]byte, 512)
		n, readErr := io.ReadFull(rc, head)
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			rc.Close()
			return "", errors.New("读取本机媒体失败")
		}
		if err := rc.Close(); err != nil {
			return "", errors.New("读取本机媒体失败")
		}
		mediaType := http.DetectContentType(head[:n])
		if strings.HasPrefix(mediaType, "image/") {
			body, err := p.readImage(ctx, mediaKey)
			if err != nil {
				return "", err
			}
			url, err := p.upload(ctx, c, path.Base(mediaKey), body)
			if err != nil {
				return "", redactError(err, c.APIKey)
			}
			return url, nil
		}
	}
	if p.fallback != nil && p.fallback.Configured() {
		return p.fallback.Publish(ctx, mediaKey)
	}
	if ok && c.Enabled {
		return "", ErrUnsupportedMedia
	}
	return "", ErrNotConfigured
}

func (p *Publisher) readImage(ctx context.Context, key string) ([]byte, error) {
	rc, err := p.objects.GetObject(ctx, key)
	if err != nil {
		return nil, errors.New("读取本机图片失败")
	}
	defer rc.Close()
	body, err := io.ReadAll(io.LimitReader(rc, maxImageBytes+1))
	if err != nil || len(body) > maxImageBytes {
		return nil, fmt.Errorf("图片超过图床上传限制 (%d bytes)", maxImageBytes)
	}
	if !strings.HasPrefix(http.DetectContentType(body), "image/") {
		return nil, ErrUnsupportedMedia
	}
	return body, nil
}

// Probe 上传固定的本地内存 PNG 验证协议，不访问外部资源。
func (p *Publisher) Probe(ctx context.Context, c Config) ProbeResult {
	n, err := c.Normalize()
	if err != nil {
		return ProbeResult{Message: err.Error()}
	}
	if !n.Enabled {
		n.Enabled = true
	}
	if n.APIKey == "" {
		return ProbeResult{Message: "API Key 不能为空"}
	}
	const pngBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	decoded, err := base64.StdEncoding.DecodeString(pngBase64)
	if err != nil {
		return ProbeResult{Message: "测试图片不可用"}
	}
	imageURL, err := p.upload(ctx, n, "image-host-test.png", decoded)
	if err != nil {
		return ProbeResult{Message: redact(err.Error(), n.APIKey)}
	}
	return ProbeResult{OK: true, Message: "连接成功", URL: imageURL}
}

func (p *Publisher) upload(ctx context.Context, c Config, name string, data []byte) (string, error) {
	// implemented in upload.go
	return uploadImage(ctx, p.client, c, name, data)
}

// redactedError 把上游错误文案脱敏后再对外暴露，同时保留原始错误链：
// errors.Is/As 仍能匹配 context.Canceled、*url.Error 等，重试与超时语义不被破坏。
type redactedError struct {
	err     error
	message string
}

func (e *redactedError) Error() string { return e.message }
func (e *redactedError) Unwrap() error { return e.err }

// redact 遮蔽 Key 并压平换行。图床响应体由第三方控制，换行会让一条错误在日志里
// 伪造出多行条目，因此这里统一替换成空格。
func redact(message, key string) string {
	if key != "" {
		message = strings.ReplaceAll(message, key, "***")
	}
	return strings.Join(strings.Fields(message), " ")
}

// redactError 包装上游错误：文案脱敏，错误链保留。
func redactError(err error, key string) error {
	if err == nil {
		return nil
	}
	return &redactedError{err: err, message: redact(err.Error(), key)}
}
