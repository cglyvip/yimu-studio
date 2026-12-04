package generation

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/upstream"
	"github.com/vmihailenco/msgpack/v5"
)

func fishAudioModel(id string) *models.ModelConfig {
	return &models.ModelConfig{
		ModelID: "local-fish", UpstreamModelID: id, Type: "audio", Enabled: true, BasePath: "/v1/tts",
		RequestTemplate: json.RawMessage(`{"$protocol":"fish-audio-tts","text":"{{prompt}}","format":"mp3"}`),
	}
}

func TestFishAudioTTSRoundTrip(t *testing.T) {
	mp3 := []byte("ID3\x04\x00\x00\x00\x00\x00\x00")
	for _, id := range []string{"s3-pro-free", "s2.1-pro-free"} {
		t.Run(id, func(t *testing.T) {
			const prompt = "你好，Fish Audio！"
			const fixtureKey = "fixture-fish-api-key"
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.Method != "POST" || r.URL.Path != "/v1/tts" || r.Header.Get("Content-Type") != "application/msgpack" ||
					r.Header.Get("Model") != id || r.Header.Get("Authorization") != "Bearer "+fixtureKey {
					t.Error("Fish Audio 应用正确的端点、原生格式、模型请求头和连接凭据")
					w.WriteHeader(400)
					return
				}
				var fields map[string]string
				if err := msgpack.NewDecoder(r.Body).Decode(&fields); err != nil || len(fields) != 3 || fields["text"] != prompt || fields["format"] != "mp3" || fields["reference_id"] != "fixture-voice" {
					t.Errorf("Fish Audio 请求体未按协议发送：%v, %v", fields, err)
					w.WriteHeader(400)
					return
				}
				// 两种常见 Content-Type 都要认；octet-stream 只在此协议里按音频签名识别。
				if id == "s3-pro-free" {
					w.Header().Set("Content-Type", "audio/mpeg")
				} else {
					w.Header().Set("Content-Type", "application/octet-stream")
				}
				_, _ = w.Write(mp3)
			}))
			defer srv.Close()

			model := fishAudioModel(id)
			model.RequestTemplate = json.RawMessage(`{"$protocol":"fish-audio-tts","text":"{{prompt}}","format":"mp3","reference_id":"fixture-voice"}`)
			s := planService(model, planSettings{"base_domain": srv.URL}, fixtureKey)
			st := &captureStorage{}
			s.storage = st
			ctx := context.Background()
			plan, err := s.prepareExecution(ctx, 1, model.ModelID, map[string]any{"prompt": prompt}, "", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			client := upstream.NewClient(upstream.ClientOptions{BaseURL: plan.baseDomain})
			res, err := s.callUpstream(ctx, client, plan.apiKey, plan.model, plan.payload, plan.preparedImages)
			if err != nil {
				t.Fatal(err)
			}
			urls, _, mimes, err := s.persistOutputs(ctx, 1, 1, nil, res.OutputURLs, 0)
			if err != nil || len(urls) != 1 || len(mimes) != 1 || mimes[0] != "audio/mpeg" || string(st.got["u/gen/task-1-0"]) != string(mp3) {
				t.Fatalf("MP3 产物未完整落盘: urls=%v mimes=%v err=%v", urls, mimes, err)
			}
			if hits.Load() != 1 || res.TaskID != "" {
				t.Fatalf("Fish Audio TTS 应只提交一次、不轮询：hits=%d task=%q", hits.Load(), res.TaskID)
			}
		})
	}
}

func TestFishAudioRejectsMediaBeforePreparingRequest(t *testing.T) {
	model := fishAudioModel("s3-pro-free")
	for _, inputs := range []map[string]any{
		{"prompt": "文本", "audios": []string{"media://fixture/audio"}},
		{"prompt": "文本", "audio": "media://fixture/audio"},
	} {
		var limit *InputLimitError
		_, err := planService(model, nil, "").prepareExecution(context.Background(), 1, model.ModelID, inputs, "", "", nil)
		if !errors.As(err, &limit) {
			t.Fatalf("参考音频应在准备上游连接前拒绝：%v", err)
		}
	}
}

func TestFishAudioTTSDoesNotFallBackToAnotherModel(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":"fixture-fish-api-key"}`)
	}))
	defer srv.Close()
	client := upstream.NewClient(upstream.ClientOptions{BaseURL: srv.URL})
	s := &Service{}
	payload := []byte(`{"$protocol":"fish-audio-tts","text":"测试","format":"mp3"}`)
	if _, err := s.callUpstream(context.Background(), client, "fixture-fish-api-key", fishAudioModel("s3-pro"), payload, nil); err == nil || hits.Load() != 0 {
		t.Fatalf("不允许 Fish 免费预设走付费模型：err=%v hits=%d", err, hits.Load())
	}
	_, err := s.callUpstream(context.Background(), client, "fixture-fish-api-key", fishAudioModel("s3-pro-free"), payload, nil)
	var callErr *upstream.CallError
	if !errors.As(err, &callErr) || callErr.StatusCode != 429 || strings.Contains(err.Error(), "fixture-fish-api-key") || hits.Load() != 1 {
		t.Fatalf("限流应原样分类、不重试、不泄漏上游原文：err=%v hits=%d", err, hits.Load())
	}
}
