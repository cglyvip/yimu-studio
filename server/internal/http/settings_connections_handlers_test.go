package http

import (
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

const catalogTestKey = "sk-fixture-catalog-1234"

func (e *scEnv) createConnection(baseURL, path string) apiConnectionView {
	e.t.Helper()
	body := map[string]string{"name": " Local ", "baseURL": baseURL, "apiKey": catalogTestKey}
	if path != "" {
		body["catalogPath"] = path
	}
	code, text := e.do("POST", "/connections", body)
	if code != 201 || strings.Contains(text, catalogTestKey) {
		e.t.Fatalf("创建连接返回 %d %s", code, text)
	}
	return decodeTo[apiConnectionView](e.t, text)
}

func TestAPIConnectionsCRUD(t *testing.T) {
	e := newSCEnv(t)
	if code, body := e.do("GET", "/connections", nil); code != 200 || strings.TrimSpace(body) != `{"data":[]}` {
		t.Fatalf("空列表返回 %d %s", code, body)
	}
	c := e.createConnection(" http://localhost:23333/v1/ ", "")
	if c.ID == "" || c.Name != "Local" || c.BaseURL != "http://localhost:23333" || c.CatalogPath != "/v1/models" || c.APIKeyMasked != "sk-••••••••1234" {
		t.Fatalf("连接回显不正确: %+v", c)
	}
	if len(c.Endpoints) != 1 || c.Endpoints[0].BaseURL != "http://localhost:23333" ||
		!slices.Equal(c.Endpoints[0].APIKeysMasked, []string{"sk-••••••••1234"}) {
		t.Fatalf("连接地址与 Key 分组不正确: %+v", c.Endpoints)
	}
	path := "/connections/" + c.ID
	code, body := e.do("PUT", path, map[string]string{"name": "Renamed", "baseURL": c.BaseURL, "catalogPath": "/api/models"})
	if code != 200 || strings.Contains(body, catalogTestKey) {
		t.Fatalf("更新连接返回 %d %s", code, body)
	}
	want := c
	want.Name, want.CatalogPath = "Renamed", "/api/models"
	want.Endpoints = []apiEndpointView{{BaseURL: "http://localhost:23333", CatalogPath: "/api/models", APIKeysMasked: []string{"sk-••••••••1234"}}}
	if got := decodeTo[apiConnectionView](t, body); !reflect.DeepEqual(got, want) {
		t.Fatalf("更新后回显 %+v，应为 %+v", got, want)
	}
	stored, err := e.models.GetAPIConnection(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := stored.Credentials(); len(got) != 1 || got[0].APIKey != catalogTestKey {
		t.Fatal("省略 API Key 的更新未保留原 Key")
	}
	code, body = e.do("GET", "/connections", nil)
	if code != 200 || strings.Contains(body, catalogTestKey) || !strings.Contains(body, `"baseURL"`) {
		t.Fatalf("列表返回 %d %s", code, body)
	}
	list := decodeTo[struct{ Data []apiConnectionView }](t, body)
	if !reflect.DeepEqual(list.Data, []apiConnectionView{want}) {
		t.Fatalf("列表回显不正确: %+v", list.Data)
	}
	changed := map[string]string{"name": "Renamed", "baseURL": "http://localhost:23334"}
	if code, body := e.do("PUT", path, changed); code != 400 || !strings.Contains(body, `"field":"apiKey"`) {
		t.Fatalf("修改上游地址时应要求重新填写 API Key，返回 %d %s", code, body)
	}
	changed["apiKey"] = "replacement"
	if code, body := e.do("PUT", path, changed); code != 200 || strings.Contains(body, "replacement") {
		t.Fatalf("修改地址和 Key 返回 %d %s", code, body)
	}
	if code, body := e.do("DELETE", path, nil); code != 204 || body != "" {
		t.Fatalf("删除返回 %d %s", code, body)
	}
	if code, body := e.do("DELETE", path, nil); code != 404 {
		t.Fatalf("再次删除返回 %d %s", code, body)
	}
	if code, body := e.do("GET", path+"/models", nil); code != 404 {
		t.Fatalf("读取已删除连接的目录返回 %d %s", code, body)
	}
}

func TestAPIConnectionCatalogEndpointAndKeySelection(t *testing.T) {
	// 每个地址各自校验 Bearer；同一个地址下挂两把 Key，目录 ID 里用短代号编码收到的 Key，
	// 以此断言 endpoint 与 key 组合确实选到了对应的（地址, Key）。
	catalog := func(allowedKeys ...string) *httptest.Server {
		return httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
			key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !slices.Contains(allowedKeys, key) {
				nethttp.Error(w, "wrong key", nethttp.StatusUnauthorized)
				return
			}
			// 目录 ID 不能带 Key 明文（会被防泄露过滤器剔除），用 A/B 代号标记。
			tag := string(rune('A' + slices.Index(allowedKeys, key)))
			_, _ = fmt.Fprintf(w, `{"data":[{"id":"%s-%s"}]}`, r.URL.Path, tag)
		}))
	}
	upstream1 := catalog("key-one-aaaaaaaaaaaa", "key-two-bbbbbbbbbbbb")
	defer upstream1.Close()
	upstream2 := catalog("key-three-cccccccccc", "key-four-dddddddddd")
	defer upstream2.Close()
	e := newSCEnv(t)
	code, body := e.do("POST", "/connections", map[string]any{
		"name": "Pool",
		"endpoints": []map[string]any{
			{"baseURL": upstream1.URL, "catalogPath": "/cn/models", "apiKeys": []string{"key-one-aaaaaaaaaaaa", "key-two-bbbbbbbbbbbb"}},
			{"baseURL": upstream2.URL, "catalogPath": "/intl/models", "apiKeys": []string{"key-three-cccccccccc", "key-four-dddddddddd"}},
		},
	})
	if code != 201 {
		t.Fatalf("创建多地址连接返回 %d %s", code, body)
	}
	c := decodeTo[apiConnectionView](t, body)
	cases := []struct {
		endpoint, key int
		wantID        string
	}{
		{0, 0, "/cn/models-A"},
		{0, 1, "/cn/models-B"},
		{1, 0, "/intl/models-A"},
		{1, 1, "/intl/models-B"},
	}
	for _, tc := range cases {
		code, body := e.do("GET", fmt.Sprintf("/connections/%s/models?endpoint=%d&key=%d", c.ID, tc.endpoint, tc.key), nil)
		if code != 200 {
			t.Fatalf("endpoint=%d key=%d 返回 %d %s", tc.endpoint, tc.key, code, body)
		}
		ids := decodeTo[struct{ Data []string }](t, body).Data
		if !slices.Equal(ids, []string{tc.wantID}) {
			t.Fatalf("endpoint=%d key=%d 返回 %v，应为 %v（地址或 Key 选错）", tc.endpoint, tc.key, ids, tc.wantID)
		}
	}
	// 越界的地址或 Key 应返回 400，而不是静默回退到第一个凭证。
	if code, _ := e.do("GET", fmt.Sprintf("/connections/%s/models?endpoint=2&key=0", c.ID), nil); code != 400 {
		t.Fatalf("越界地址应返回 400，得到 %d", code)
	}
	if code, _ := e.do("GET", fmt.Sprintf("/connections/%s/models?endpoint=0&key=9", c.ID), nil); code != 400 {
		t.Fatalf("越界 Key 应返回 400，得到 %d", code)
	}
}

func TestAPIConnectionsRejectUnsafeURLs(t *testing.T) {
	e := newSCEnv(t)
	cases := []struct{ field, value string }{
		{"baseURL", "file:///tmp/fixture"},
		{"baseURL", "https://account@localhost"},
		{"baseURL", "https://localhost?"},
		{"baseURL", "https://localhost#"},
		{"catalogPath", "https://localhost/models"},
		{"catalogPath", "//localhost/models"},
		{"catalogPath", "/%2flocalhost/models"},
		{"catalogPath", "/%5clocalhost/models"},
		{"catalogPath", "/models?format=json"},
		{"catalogPath", "/models#fragment"},
		{"catalogPath", "models"},
		{"apiKey", "invalid value"},
	}
	for _, tc := range cases {
		t.Run(tc.field+"/"+tc.value, func(t *testing.T) {
			body := map[string]string{"name": "Local", "baseURL": "http://localhost", "apiKey": catalogTestKey}
			body[tc.field] = tc.value
			code, text := e.do("POST", "/connections", body)
			if code != 400 || !strings.Contains(text, fmt.Sprintf(`"field":%q`, tc.field)) {
				t.Fatalf("无效字段返回 %d %s", code, text)
			}
		})
	}
}

func TestAPIConnectionCatalog(t *testing.T) {
	for _, path := range []string{"/v1/models", "/custom/models"} {
		t.Run(path, func(t *testing.T) {
			upstream := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
				if r.Method != nethttp.MethodGet || r.Header.Get("Authorization") != "Bearer "+catalogTestKey {
					t.Error("目录请求应为携带 Bearer 的 GET")
				}
				if r.URL.Path != path {
					t.Errorf("目录路径错误: %s，应为 %s", r.URL.Path, path)
				}
				_, _ = fmt.Fprintf(w, `{"data":[{"id":"model-a","unsupported":"ignored"},{"id":"model-a"},{"id":"model-b"},{"id":""},{"id":%q}]}`, "Bearer "+catalogTestKey)
			}))
			defer upstream.Close()
			e := newSCEnv(t)
			catalogPath := path
			if path == "/v1/models" {
				catalogPath = "" // 验证未指定路径时的实际请求。
			}
			c := e.createConnection(upstream.URL+"/generation/v1", catalogPath)
			code, body := e.do("GET", "/connections/"+c.ID+"/models", nil)
			if code != 200 || strings.Contains(body, catalogTestKey) || strings.Contains(body, "ignored") {
				t.Fatalf("模型目录返回 %d %s", code, body)
			}
			ids := decodeTo[struct{ Data []string }](t, body).Data
			if !slices.Equal(ids, []string{"model-a", "model-b"}) {
				t.Fatalf("返回模型 ID 不正确: %v", ids)
			}
		})
	}
}

func TestAPIConnectionCatalogHandlesUpstreamFailuresSafely(t *testing.T) {
	var redirected atomic.Bool
	target := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, _ *nethttp.Request) {
		redirected.Store(true)
		_, _ = io.WriteString(w, `{"data":[]}`)
	}))
	defer target.Close()
	const privateDetails = "private upstream details"
	upstream := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		switch r.URL.Path {
		case "/redirect-cross-origin":
			nethttp.Redirect(w, r, target.URL, nethttp.StatusFound)
		case "/redirect-same-origin":
			nethttp.Redirect(w, r, "/redirect-target", nethttp.StatusTemporaryRedirect)
		case "/redirect-target":
			redirected.Store(true)
			_, _ = io.WriteString(w, `{"data":[]}`)
		case "/failure":
			nethttp.Error(w, privateDetails+catalogTestKey, nethttp.StatusUnauthorized)
		case "/malformed":
			_, _ = io.WriteString(w, privateDetails+catalogTestKey)
		case "/missing-data":
			_, _ = io.WriteString(w, `{"error":"`+privateDetails+`"}`)
		case "/oversized":
			_, _ = io.WriteString(w, `{"data":[]}`+strings.Repeat(" ", maxConnectionCatalogBytes))
		}
	}))
	defer upstream.Close()
	e := newSCEnv(t)
	logs := captureLog(t)
	for _, catalogPath := range []string{"/redirect-cross-origin", "/redirect-same-origin", "/failure", "/malformed", "/missing-data", "/oversized"} {
		c := e.createConnection(upstream.URL, catalogPath)
		code, body := e.do("GET", "/connections/"+c.ID+"/models", nil)
		if code != 502 || strings.Contains(body, catalogTestKey) || strings.Contains(body, privateDetails) {
			t.Fatalf("%s 返回 %d %s", catalogPath, code, body)
		}
	}
	if redirected.Load() {
		t.Error("不应跟随目录重定向")
	}
	if strings.Contains(logs.String(), catalogTestKey) || strings.Contains(logs.String(), privateDetails) {
		t.Fatal("日志写入了目录错误细节")
	}
}

func TestAPIConnectionDeleteConflict(t *testing.T) {
	e := newSCEnv(t)
	c := e.createConnection("http://localhost:23333", "")
	if _, err := e.models.Create(models.ModelConfig{
		Type: "text", Name: "Bound fixture", ModelID: "bound-fixture", ConnectionID: c.ID,
	}); err != nil {
		t.Fatal(err)
	}
	if code, body := e.do("DELETE", "/connections/"+c.ID, nil); code != 409 {
		t.Fatalf("删除在用连接返回 %d %s", code, body)
	}
	if _, err := e.models.GetAPIConnection(c.ID); err != nil {
		t.Fatal("连接应保留", err)
	}
}

func TestAPIConnectionMultipleEndpointsAndKeys(t *testing.T) {
	e := newSCEnv(t)
	code, body := e.do("POST", "/connections", map[string]any{
		"name": "Pool",
		"endpoints": []map[string]any{
			{"baseURL": " http://localhost:23333/v1/ ", "apiKeys": []string{"key-one-aaaaaaaaaaaa", "key-two-bbbbbbbbbbbb"}},
			{"baseURL": "http://localhost:23334", "catalogPath": "/models", "apiKeys": []string{"key-three-cccccccccc"}},
		},
	})
	if code != 201 || strings.Contains(body, "key-one-aaaaaaaaaaaa") {
		t.Fatalf("创建多地址连接返回 %d %s", code, body)
	}
	c := decodeTo[apiConnectionView](t, body)
	if len(c.Endpoints) != 2 || len(c.Endpoints[0].APIKeysMasked) != 2 || len(c.Endpoints[1].APIKeysMasked) != 1 {
		t.Fatalf("地址与 Key 分组不正确: %+v", c.Endpoints)
	}
	if len(c.Endpoints[0].APIKeysMasked) > 0 && c.Endpoints[0].APIKeysMasked[0] == "key-one-aaaaaaaaaaaa" {
		t.Fatal("响应泄露 Key 明文")
	}
	stored, err := e.models.GetAPIConnection(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	creds := stored.Credentials()
	if len(creds) != 3 || creds[1].BaseURL != "http://localhost:23333" || creds[2].BaseURL != "http://localhost:23334" {
		t.Fatalf("解析出的凭证序列不正确: %+v", creds)
	}
	// 追加 Key：保留原 Key，只追加新的。
	code, body = e.do("PUT", "/connections/"+c.ID, map[string]any{
		"name": "Pool",
		"endpoints": []map[string]any{
			{"baseURL": "http://localhost:23333", "appendKeys": []string{"key-four-dddddddddddd"}},
		},
	})
	if code != 200 {
		t.Fatalf("追加 Key 返回 %d %s", code, body)
	}
	stored, err = e.models.GetAPIConnection(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Endpoints) != 1 || len(stored.Endpoints[0].APIKeys) != 3 {
		t.Fatalf("追加 Key 后地址或 Key 数量不正确: %+v", stored.Endpoints)
	}
	if code, body := e.do("POST", "/connections", map[string]any{
		"name": "Dup",
		"endpoints": []map[string]any{
			{"baseURL": "http://localhost:1", "apiKeys": []string{"a-111111111111"}},
			{"baseURL": "http://localhost:1/", "apiKeys": []string{"b-222222222222"}},
		},
	}); code != 400 || !strings.Contains(body, `"field":"baseURL"`) {
		t.Fatalf("重复地址应被拒绝，返回 %d %s", code, body)
	}
}
