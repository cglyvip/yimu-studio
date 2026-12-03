package main

import (
	"bufio"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeWebFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<main>app</main>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "app.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 站点目录外的文件：路径穿越不该读到它。
	if err := os.WriteFile(filepath.Join(filepath.Dir(dir), "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWebServerServesAssets(t *testing.T) {
	s, err := newWebServer(writeWebFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "console.log") {
		t.Fatalf("asset: %d %q", rec.Code, rec.Body.String())
	}
}

func TestWebServerFallsBackToIndexForRoutes(t *testing.T) {
	s, err := newWebServer(writeWebFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/", "/canvas/1", "/settings"} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "<main>app</main>") {
			t.Fatalf("%s: %d %q", p, rec.Code, rec.Body.String())
		}
	}
}

func TestWebServerDoesNotEscapeRoot(t *testing.T) {
	s, err := newWebServer(writeWebFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = "/../secret.txt"
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "secret") {
		t.Fatalf("路径穿越读到了站点目录外的文件: %q", rec.Body.String())
	}
}

func TestServeWebRoutesAPIElsewhere(t *testing.T) {
	s, err := newWebServer(writeWebFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	apiHit := false
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		apiHit = true
		w.WriteHeader(http.StatusTeapot)
	})
	h := serveWeb(s, api)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
	if !apiHit || rec.Code != http.StatusTeapot {
		t.Fatalf("API 请求没有交给接口 handler: hit=%v code=%d", apiHit, rec.Code)
	}

	apiHit = false
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/canvas/1", nil))
	if apiHit || rec.Code != http.StatusOK {
		t.Fatalf("页面请求不该进接口 handler: hit=%v code=%d", apiHit, rec.Code)
	}
}

func TestNewWebServerRequiresIndex(t *testing.T) {
	if _, err := newWebServer(t.TempDir()); err == nil {
		t.Fatal("缺少 index.html 应当报错")
	}
}

func TestReadTokenFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "token")
	if err := os.WriteFile(good, []byte("  "+testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readTokenFile(good, "token")
	if err != nil || got != testToken {
		t.Fatalf("got %q, %v", got, err)
	}

	bad := filepath.Join(dir, "short")
	if err := os.WriteFile(bad, []byte("short\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTokenFile(bad, "token"); err == nil {
		t.Fatal("过短的 token 应当报错")
	}
	if _, err := readTokenFile(filepath.Join(dir, "missing"), "token"); err == nil {
		t.Fatal("文件不存在应当报错")
	}
}

func TestParsePublicURL(t *testing.T) {
	base, origin, host, err := parsePublicURL("https://yimu.example.com/")
	if err != nil || base != "https://yimu.example.com" || origin != "https://yimu.example.com" || host != "yimu.example.com" {
		t.Fatalf("got %q %q %q %v", base, origin, host, err)
	}
	base, _, _, err = parsePublicURL("https://example.com/yimu")
	if err != nil || base != "https://example.com/yimu" {
		t.Fatalf("带路径前缀: %q %v", base, err)
	}
	for _, bad := range []string{"ftp://x", "https://", "https://x/?a=1"} {
		if _, _, _, err := parsePublicURL(bad); err == nil {
			t.Fatalf("%s 应当报错", bad)
		}
	}
}

func TestAppendUnique(t *testing.T) {
	got := appendUnique([]string{"a", "b"}, "b", "", "c", "a")
	if strings.Join(got, ",") != "a,b,c" {
		t.Fatalf("got %v", got)
	}
}

// 服务器模式：不读 stdin、用文件里的 token、直接发静态站点。容器里 stdin 是 /dev/null，
// 这一条同时守住"读到 EOF 立刻退出"的回归。
func TestServerModeWithoutStdin(t *testing.T) {
	bin := buildSidecar(t)
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(testToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	webDir := writeWebFixture(t)

	cmd := exec.Command(bin, "--data-dir", dataDir, "--listen", "127.0.0.1:0", "--token-file", tokenFile, "--web-dir", webDir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()

	sc := bufio.NewScanner(stdout)
	port := ""
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if !sc.Scan() {
			break
		}
		line := sc.Text()
		if strings.HasPrefix(line, "READY ") {
			port = strings.TrimPrefix(line, "READY ")
			break
		}
	}
	if port == "" {
		t.Fatal("没等到 READY，服务器模式可能被 stdin 的 EOF 提前关掉")
	}
	base := "http://127.0.0.1:" + port

	// 静态首页不需要 token。
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<main>app</main>") {
		t.Fatalf("首页: %d %q", resp.StatusCode, body)
	}

	// 接口要 token。
	resp, err = http.Get(base + "/api/v1/ping")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无 token 应当是 401，得到 %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, base+"/api/v1/ping", nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("带 token 应当是 200，得到 %d", resp.StatusCode)
	}
}
