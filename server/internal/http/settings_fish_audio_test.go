package http

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func fishModelInput(connID, wireID string) map[string]any {
	return map[string]any{
		"name": "Fish " + wireID, "modelId": wireID, "upstreamModelId": wireID,
		"type": "audio", "connectionId": connID, "basePath": "/v1/tts",
		"requestTemplate": map[string]any{"$protocol": "fish-audio-tts", "text": "{{prompt}}", "format": "mp3"},
	}
}

func TestFishAudioModelSettingsAndReadOnlyKeyCheck(t *testing.T) {
	e := newSCEnv(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/wallet/self/api-credit" || r.Header.Get("Authorization") != "Bearer "+catalogTestKey {
			t.Error("测试连接只能使用绑定的 API Key 查询 Fish Audio 的只读账户接口")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"credit":"0"}`)
	}))
	defer srv.Close()
	conn := e.createConnection(srv.URL, "")
	for _, id := range []string{"s3-pro-free", "s2.1-pro-free"} {
		code, body := e.do("POST", "/models", fishModelInput(conn.ID, id))
		if code != http.StatusCreated || strings.Contains(body, catalogTestKey) {
			t.Fatalf("创建模型：HTTP %d %s", code, body)
		}
		m := decodeTo[settingsModelView](t, body)
		if m.BasePath != "/v1/tts" || m.UpstreamModelID != id || m.ConnectionID != conn.ID {
			t.Fatalf("模型未按原生协议保存：%+v", m)
		}
	}
	if code, _ := e.do("POST", "/models", fishModelInput(conn.ID, "s3-pro")); code != http.StatusBadRequest {
		t.Fatalf("免费预设不应允许付费 ID：HTTP %d", code)
	}
	if code, _ := e.do("POST", "/models", fishModelInput("", "s3-pro-free")); code != http.StatusBadRequest {
		t.Fatalf("Fish Audio 不应使用全局凭据：HTTP %d", code)
	}
	if hits.Load() != 0 {
		t.Fatal("保存模型不应请求上游")
	}
	code, body := e.do("POST", "/models/test-connection", nil)
	if code != http.StatusOK || strings.Contains(body, catalogTestKey) {
		t.Fatalf("测试连接：HTTP %d %s", code, body)
	}
	results := decodeTo[struct{ Results []modelConnResult }](t, body).Results
	passed := 0
	for _, result := range results {
		if result.ModelID == "s3-pro-free" || result.ModelID == "s2.1-pro-free" {
			if !result.OK || !result.KeyOnly {
				t.Fatalf("账户探测只应报告鉴权结果：%+v", result)
			}
			passed++
		}
	}
	if passed != 2 || hits.Load() != 1 {
		t.Fatalf("同一连接的两个模型只应读取一次账户：passed=%d hits=%d", passed, hits.Load())
	}
}

func TestFishAudioRejectsRequestPathInServiceAddress(t *testing.T) {
	e := newSCEnv(t)
	conn := e.createConnection("https://api.fish.audio/v1/tts", "")
	code, body := e.do("POST", "/models", fishModelInput(conn.ID, "s3-pro-free"))
	if code != http.StatusBadRequest || !strings.Contains(body, "不要包含 /v1/tts") {
		t.Fatalf("模型应提示把请求路径和根地址分开：HTTP %d %s", code, body)
	}
}
