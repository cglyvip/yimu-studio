package generation

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/canvasinputs"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/db/dbtest"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/imagehost"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// 只构建执行材料，不调用上游；HTTPS 地址是不会访问的虚构返回值。
func agnesVideoTestModel() *models.ModelConfig {
	return &models.ModelConfig{ModelID: "local-video", UpstreamModelID: "agnes-video-2.5", Type: "video", Enabled: true, BasePath: "/v1/videos", ImageInputFormat: models.ImageInputFormatURL,
		RequestTemplate: models.AgnesVideoRequestTemplate("agnes-video-2.5"),
	}
}

type imageHostTestSettings map[string]string

func (s imageHostTestSettings) Get(key string) (string, error) { return s[key], nil }
func (s imageHostTestSettings) Set(key, value string) error    { s[key] = value; return nil }

func TestAgnesVideoQueuedLegacyResolutionSizeCanonicalizesBeforeSnapshot(t *testing.T) {
	for _, viaSubmit := range []bool{false, true} {
		t.Run(fmt.Sprintf("Submit=%v", viaSubmit), func(t *testing.T) {
			conn := dbtest.Open(t)
			model := agnesVideoTestModel()
			model.UISchema = json.RawMessage(`{"resolution":{"default":"720P","options":[{"value":"720P"}]},"ratio":{"default":"16:9","options":[{"value":"16:9"}]}}`)
			repo := NewSQLiteRepository(conn)
			billing := &billingSpy{}
			svc := NewService(repo, planModels{model}, okSettings(), planKeys{key: "mock-key"}, billing, nil, nil, nil, nil, nil, conn)
			inputs := canvasinputs.BuildVideoInputs("提示", "", map[string]any{"resolution": "720P", "ratio": "16:9"}, nil, nil, nil)
			in := SubmitInput{UserID: 1, ModelID: model.ModelID, Inputs: inputs, Sink: json.RawMessage(`{"kind":"test"}`)}
			var result *SubmitResult
			var err error
			if viaSubmit {
				result, err = svc.Submit(context.Background(), in)
			} else {
				tx, txErr := conn.BeginTx(context.Background(), nil)
				if txErr != nil {
					t.Fatal(txErr)
				}
				defer tx.Rollback()
				result, err = svc.SubmitTx(context.Background(), tx, in)
				if err == nil {
					err = tx.Commit()
				}
			}
			if err != nil {
				t.Fatalf("入队应成功：%v", err)
			}
			task, err := repo.Get(1, result.TaskID)
			if err != nil {
				t.Fatal(err)
			}
			var snapshot taskSnapshot
			if err := json.Unmarshal(task.Input, &snapshot); err != nil {
				t.Fatal(err)
			}
			if size, ok := snapshot.Inputs["size"].(string); !ok || size != "720P" {
				t.Fatalf("冻结前快照必须写官方档位，got %s", task.Input)
			}
			if len(billing.ops()) != 1 {
				t.Fatalf("测试冻结调用应为一次：%v", billing.ops())
			}
			// 新 service 模拟进程重启，仅回读 JSON；不发任何生成请求。
			restarted := planService(model, okSettings(), "mock-key")
			plan, err := restarted.prepareExecution(context.Background(), 1, snapshot.ModelID, snapshot.Inputs, "", "", nil)
			if err != nil {
				t.Fatalf("重启后应重建成功：%v", err)
			}
			var payload map[string]any
			if err := json.Unmarshal(plan.payload, &payload); err != nil {
				t.Fatal(err)
			}
			if payload["size"] != "720P" {
				t.Fatalf("size 应维持档位：%s", plan.payload)
			}
		})
	}
}

func TestAgnesVideoImagehostPublisherFinalPayload(t *testing.T) {
	const fakeAPIKey = "mock-imagehost-key-not-real"
	var uploaded bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploaded = true
		if r.Header.Get("X-API-Key") != fakeAPIKey {
			t.Errorf("图床请求应使用测试 key")
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("解析图床 multipart 失败：%v", err)
			return
		}
		file, _, err := r.FormFile("source")
		if err != nil {
			t.Errorf("图床请求缺少图片文件：%v", err)
			return
		}
		defer file.Close()
		body, err := io.ReadAll(file)
		if err != nil || string(body) != string(pngBytes) {
			t.Errorf("图床上传内容错误：len=%d err=%v", len(body), err)
		}
		_, _ = io.WriteString(w, `{"status_code":200,"success":{"code":200},"image":{"url":"https://cdn.example.com/agnes-reference.png"}}`)
	}))
	defer server.Close()

	settings := imageHostTestSettings{}
	if err := imagehost.Save(settings, imagehost.Config{Enabled: true, Endpoint: server.URL + "/api/1/upload", APIKey: fakeAPIKey}); err != nil {
		t.Fatal(err)
	}
	storage := &localMediaStorage{files: map[string][]byte{"u1/a": pngBytes}}
	publisher := imagehost.NewPublisher(settings, storage, nil, server.Client())
	model := agnesVideoTestModel()
	model.ImageInputFormat = models.ImageInputFormatURL
	svc := planService(model, okSettings(), "mock-upstream-key-not-real")
	svc.storage = storage
	svc.SetMediaPublisher(publisher)

	plan, err := svc.prepareExecution(context.Background(), 1, model.ModelID, map[string]any{
		"mode": "keyframe", "images": []string{"media://u1/a"}, "size": "1080P",
	}, "", "", nil)
	if err != nil {
		t.Fatalf("本机图床 mock 应构建 Agnes payload：%v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(plan.payload, &payload); err != nil {
		t.Fatal(err)
	}
	if !uploaded || payload["first_frame"] != "https://cdn.example.com/agnes-reference.png" {
		t.Fatalf("图床返回 HTTPS 地址应进入 Agnes 首帧：uploaded=%v payload=%s", uploaded, plan.payload)
	}
	if strings.Contains(string(plan.payload), "data:") || strings.Contains(string(plan.payload), "base64") {
		t.Fatalf("Agnes URL 协议不得把已上传图片再次转为 data URI/base64：%s", plan.payload)
	}
}

func TestAgnesVideoModesFinalPayload(t *testing.T) {
	for _, tc := range []struct {
		name   string
		inputs map[string]any
		mode   string
		media  map[string]any
	}{
		{"自动文生视频", map[string]any{}, "text", map[string]any{}},
		{"自动一图首帧", map[string]any{"images": []string{"media://u1/a"}}, "keyframe", map[string]any{"first_frame": "https://bucket.example.com/u1/a?sig"}},
		{"自动双图首尾帧", map[string]any{"images": []string{"media://u1/a", "media://u1/b"}}, "keyframe", map[string]any{"first_frame": "https://bucket.example.com/u1/a?sig", "last_frame": "https://bucket.example.com/u1/b?sig"}},
		{"音频自动reference", map[string]any{"audios": []string{"media://u1/s"}}, "reference", map[string]any{"audios": []any{"https://bucket.example.com/u1/s?sig"}}},
		{"自动reference", map[string]any{"images": []string{"media://u1/a"}, "videos": []string{"media://u1/v"}}, "reference", map[string]any{"images": []any{"https://bucket.example.com/u1/a?sig"}, "videos": []any{map[string]any{"url": "https://bucket.example.com/u1/v?sig", "start_seconds": float64(0), "require_audio": false}}}},
		{"显式单首帧", map[string]any{"mode": "keyframe", "images": []string{"media://u1/a"}}, "keyframe", map[string]any{"first_frame": "https://bucket.example.com/u1/a?sig"}},
		{"显式双帧", map[string]any{"mode": "keyframe", "images": []string{"media://u1/a", "media://u1/b"}}, "keyframe", map[string]any{"first_frame": "https://bucket.example.com/u1/a?sig", "last_frame": "https://bucket.example.com/u1/b?sig"}},
		{"单首帧", map[string]any{"images": []string{"media://u1/a"}}, "keyframe", map[string]any{"first_frame": "https://bucket.example.com/u1/a?sig"}},
		{"首尾帧保持顺序", map[string]any{"images": []string{"media://u1/a", "media://u1/b"}}, "keyframe", map[string]any{"first_frame": "https://bucket.example.com/u1/a?sig", "last_frame": "https://bucket.example.com/u1/b?sig"}},
		{"参考图视频音频", map[string]any{"mode": "reference", "images": []string{"media://u1/a"}, "videos": []string{"media://u1/v"}, "audios": []string{"media://u1/s"}}, "reference", map[string]any{"images": []any{"https://bucket.example.com/u1/a?sig"}, "videos": []any{map[string]any{"url": "https://bucket.example.com/u1/v?sig", "start_seconds": float64(0), "require_audio": false}}, "audios": []any{"https://bucket.example.com/u1/s?sig"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := planService(agnesVideoTestModel(), okSettings(), "mock-key")
			svc.SetMediaPublisher(&fakePublisher{configured: true})
			tc.inputs["size"] = "1080P"
			plan, err := svc.prepareExecution(context.Background(), 1, "local-video", tc.inputs, "", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(plan.payload, &got); err != nil {
				t.Fatal(err)
			}
			if got["mode"] != tc.mode || got["size"] != "1080P" {
				t.Fatalf("模式/清晰度错误：%s", plan.payload)
			}
			if _, ok := got["width"]; ok {
				t.Fatalf("Agnes payload 不得含 width: %s", plan.payload)
			}
			if _, ok := got["height"]; ok {
				t.Fatalf("Agnes payload 不得含 height: %s", plan.payload)
			}
			for _, key := range []string{"images", "videos", "audios", "first_frame", "last_frame"} {
				if value, ok := got[key]; ok && value == nil {
					t.Fatalf("不应保留 null 媒体字段 %s: %s", key, plan.payload)
				}
			}
			media := map[string]any{}
			for _, key := range []string{"first_frame", "last_frame", "images", "videos", "audios"} {
				if v, ok := got[key]; ok {
					media[key] = v
				}
			}
			if !reflect.DeepEqual(media, tc.media) {
				t.Fatalf("媒体映射错误：got=%v want=%v", media, tc.media)
			}
		})
	}
}
