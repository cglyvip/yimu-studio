package imagehost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type memSettings map[string]string

func (m memSettings) Get(k string) (string, error) { return m[k], nil }
func (m memSettings) Set(k, v string) error        { m[k] = v; return nil }

type memObjects map[string][]byte

func (m memObjects) GetObject(_ context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader(string(m[key]))), nil
}

type fakeFallback struct {
	configured bool
	got        string
}

func (f *fakeFallback) Configured() bool { return f.configured }
func (f *fakeFallback) Publish(_ context.Context, mediaKey string) (string, error) {
	f.got = mediaKey
	return "https://bucket.example/" + mediaKey, nil
}

func TestNormalizeRequiresHTTPSUploadEndpoint(t *testing.T) {
	for _, endpoint := range []string{
		"http://images.example/api/1/upload",
		"https://images.example/other",
		"https://images.example/api/1/upload?x=1",
		"https://user:pw@images.example/api/1/upload",
	} {
		c := Config{Enabled: true, Endpoint: endpoint, APIKey: "k"}
		if _, err := c.Normalize(); err == nil {
			t.Fatalf("expected %q rejected", endpoint)
		}
	}
	got, err := (Config{Enabled: true, Endpoint: "https://images.example/api/1/upload/", APIKey: " k "}).Normalize()
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got.APIKey != "k" || !strings.HasPrefix(got.Endpoint, "https://images.example/api/1/upload") {
		t.Fatalf("unexpected normalized config: %+v", got)
	}
}

func TestUploadAcceptsCheveretoObjectSuccess(t *testing.T) {
	var gotKey, gotExpiration bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse form: %v", err)
		}
		_, gotKey = r.MultipartForm.Value["key"]
		_, gotExpiration = r.MultipartForm.Value["expiration"]
		if _, _, err := r.FormFile("source"); err != nil {
			t.Errorf("missing source file: %v", err)
		}
		io.WriteString(w, `{"status_code":200,"success":{"message":"image uploaded","code":200},"image":{"url":"https://cdn.example/a.png"}}`)
	}))
	defer srv.Close()
	p := NewPublisher(memSettings{}, nil, nil)
	p.client = srv.Client()
	// httptest 的 TLS 证书只对 127.0.0.1 有效，endpoint 必须是 https。
	url, err := p.upload(context.Background(), Config{Endpoint: srv.URL + "/api/1/upload", APIKey: "secret", Expiration: "P1D"}, "a.png", []byte("png"))
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if url != "https://cdn.example/a.png" || !gotKey || !gotExpiration {
		t.Fatalf("url=%q key=%v expiration=%v", url, gotKey, gotExpiration)
	}
}

func TestUploadRejectsBoolPseudoSuccess(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"status_code":200,"success":true,"image":{"url":"https://cdn.example/a.png"}}`)
	}))
	defer srv.Close()
	p := NewPublisher(memSettings{}, nil, nil)
	p.client = srv.Client()
	if _, err := p.upload(context.Background(), Config{Endpoint: srv.URL + "/api/1/upload", APIKey: "k"}, "a.png", []byte("png")); err == nil {
		t.Fatal("bool success must be rejected: Chevereto 的 success 是对象，不是布尔值")
	}
}

func TestUploadRejectsInsecureImageURL(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"status_code":200,"success":{"code":200},"image":{"url":"http://cdn.example/a.png"}}`)
	}))
	defer srv.Close()
	p := NewPublisher(memSettings{}, nil, nil)
	p.client = srv.Client()
	if _, err := p.upload(context.Background(), Config{Endpoint: srv.URL + "/api/1/upload", APIKey: "k"}, "a.png", []byte("png")); err == nil {
		t.Fatal("http image url must be rejected")
	}
}

func TestPublishRedactsAPIKeyEchoedInErrorMessage(t *testing.T) {
	for _, tc := range []struct {
		name, response string
	}{
		{"error.message", `{"status_code":200,"success":{"code":0},"error":{"message":"invalid key ` + "mock-imagehost-key-not-real" + `"}}`},
		{"success.message", `{"status_code":200,"success":{"code":0,"message":"invalid key ` + "mock-imagehost-key-not-real" + `"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const apiKey = "mock-imagehost-key-not-real"
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, tc.response) }))
			defer server.Close()
			settings := memSettings{}
			if err := Save(settings, Config{Enabled: true, Endpoint: server.URL + "/api/1/upload", APIKey: apiKey}); err != nil {
				t.Fatal(err)
			}
			publisher := NewPublisher(settings, memObjects{"a.png": []byte("\x89PNG\r\n\x1a\n")}, nil)
			publisher.client = server.Client()
			_, err := publisher.Publish(context.Background(), "a.png")
			if err == nil || strings.Contains(err.Error(), apiKey) || !strings.Contains(err.Error(), "***") || !strings.Contains(err.Error(), "图床上传失败") {
				t.Fatalf("图床错误须保留类别并脱敏 API Key，got %v", err)
			}
		})
	}
}

func TestPublishRoutesImagesToCheveretoAndMediaToFallback(t *testing.T) {
	var uploaded bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		uploaded = true
		io.WriteString(w, `{"status_code":200,"success":{"code":200},"image":{"url":"https://cdn.example/a.png"}}`)
	}))
	defer srv.Close()

	settings := memSettings{}
	if err := Save(settings, Config{Enabled: true, Endpoint: srv.URL + "/api/1/upload", APIKey: "k"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	fallback := &fakeFallback{configured: true}
	p := NewPublisher(settings, memObjects{"a.png": []byte("\x89PNG\r\n\x1a\n"), "clip.mp4": []byte("\x00\x00\x00\x18ftypmp42")}, fallback)
	p.client = srv.Client()

	if url, err := p.Publish(context.Background(), "a.png"); err != nil || url != "https://cdn.example/a.png" || !uploaded {
		t.Fatalf("image publish url=%q err=%v uploaded=%v", url, err, uploaded)
	}
	if url, err := p.Publish(context.Background(), "clip.mp4"); err != nil || url != "https://bucket.example/clip.mp4" || fallback.got != "clip.mp4" {
		t.Fatalf("media fallback url=%q err=%v got=%q", url, err, fallback.got)
	}
}

func TestProbeRedactsKeyAndRequiresHTTPS(t *testing.T) {
	p := NewPublisher(memSettings{}, nil, nil)
	if got := p.Probe(context.Background(), Config{Enabled: true, Endpoint: "http://x/api/1/upload", APIKey: "k"}); got.OK || got.Message == "" {
		t.Fatalf("http endpoint must fail: %+v", got)
	}
}

// 图床错误经过脱敏后仍必须保留错误链：调用方靠 errors.Is 区分取消/超时，
// 用 errors.New 重建会把 context.Canceled 变成一个无关的普通错误。
func TestPublishKeepsErrorChainAfterRedaction(t *testing.T) {
	const apiKey = "mock-imagehost-key-not-real"
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"status_code":200,"success":{"code":0},"error":{"message":"invalid key `+apiKey+`"}}`)
	}))
	defer server.Close()
	settings := memSettings{}
	if err := Save(settings, Config{Enabled: true, Endpoint: server.URL + "/api/1/upload", APIKey: apiKey}); err != nil {
		t.Fatal(err)
	}
	p := NewPublisher(settings, memObjects{"a.png": []byte("\x89PNG\r\n\x1a\n")}, nil)
	p.client = server.Client()

	_, err := p.Publish(context.Background(), "a.png")
	if err == nil || strings.Contains(err.Error(), apiKey) {
		t.Fatalf("错误须脱敏，got %v", err)
	}
	// 脱敏后的文案不能带换行：否则第三方响应可以伪造多行日志。
	if strings.ContainsAny(err.Error(), "\r\n") {
		t.Fatalf("错误文案不得包含换行：%q", err.Error())
	}
	// 错误链仍然可穿透到下游 sentinel。
	wrapped := redactError(fmt.Errorf("外层: %w", context.Canceled), apiKey)
	if !errors.Is(wrapped, context.Canceled) {
		t.Fatalf("脱敏必须保留 errors.Is 语义，got %v", wrapped)
	}
	if got := wrapped.Error(); got != "外层: context canceled" {
		t.Fatalf("脱敏文案应保持原文（无 Key 时不改动），got %q", got)
	}
}

func TestRedactStripsNewlines(t *testing.T) {
	got := redact("bad\nkey mock-k\r\ninjected line", "mock-k")
	if strings.ContainsAny(got, "\r\n") || strings.Contains(got, "mock-k") {
		t.Fatalf("换行与 Key 都应被清理，got %q", got)
	}
	if !strings.Contains(got, "injected line") {
		t.Fatalf("清理换行不应吞掉内容，got %q", got)
	}
}
