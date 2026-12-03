// sidecar 是桌面端的本地服务进程，由 Tauri 壳拉起。
//
// 启动协议（壳与 sidecar 的唯一契约，改动要两边一起改，壳侧见 src-tauri/src/lib.rs）：
//  1. 壳通过 stdin 写入两行：第 1 行网页 token，第 2 行 CLI token（只放行 /api/v1/cli/，见 localauth）；
//  2. sidecar 打开 <data-dir>/data.db 并迁移，监听 127.0.0.1 的随机端口，就绪后向 stdout 打印 "READY <port>"；
//  3. 之后 stdin 上读到一行 "SHUTDOWN"（壳正常退出）或 EOF（壳崩溃、被强杀），两者走同一条优雅退出路径：
//     取消 ctx、停止接收请求、等后台任务退出、关闭数据库后以 0 退出，整个过程不超过 shutdownTimeout。
//
// token 走 stdin 而不是参数或环境变量：后两者同机其他进程读得到。
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	nethttp "net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/aicharacters"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/assets"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/builtin"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/canvasstate"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/db"
	apphttp "github.com/qq788538-dotcom/tvmao-drama/server/internal/http"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/library"
	"github.com/qq788538-dotcom/tvmao-drama/server/internal/localauth"
)

// version 由构建脚本通过 -ldflags "-X main.version=…" 注入。
var version = "dev"

// defaultOrigins 只含打包后的两个来源。开发服务器 http://localhost:5173 由壳在 debug 构建里
// 经 --origins 传入（release 包不能放行它）。
const defaultOrigins = "tauri://localhost,http://tauri.localhost"

const (
	maxTokenLen = 256
	// shutdownTimeout 是优雅退出的总时长上限（HTTP 收尾 + 等 worker）。壳在 3 秒后强杀，
	// 留 0.5 秒给关库（含 WAL checkpoint）；到点后不再等待，直接关库退出。
	shutdownTimeout      = 2500 * time.Millisecond
	projectCleanInterval = 30 * time.Second
	orphanSweepInterval  = 24 * time.Hour
	// genDrainTimeout 关闭时等在途生成任务收尾的上限。壳只给 3 秒（src-tauri SHUTDOWN_GRACE），
	// 与 HTTP Shutdown 并行，留出余量；没跑完的由下次启动接管续跑。
	genDrainTimeout = 2 * time.Second
)

func main() {
	log.SetOutput(os.Stderr)
	if err := run(); err != nil {
		log.Printf("sidecar 启动失败: %v", err)
		os.Exit(exitCodeOf(err))
	}
}

func run() error {
	if handled, err := runSubcommand(os.Args[1:], os.Stdout); handled {
		return err
	}
	dataDir := flag.String("data-dir", "", "数据目录（必填）")
	origins := flag.String("origins", defaultOrigins, "允许的 Origin，逗号分隔")
	pythonHome := flag.String("python-home", "", "内置 Python 目录（缺省按 sidecar 位置查找）")
	// ── 服务器模式 ── 桌面端不传这些，行为与以前完全一致。
	listen := flag.String("listen", "127.0.0.1:0", "监听地址，服务器模式用 0.0.0.0:8787")
	tokenFile := flag.String("token-file", "", "从文件读网页 token（服务器模式；不传则仍从 stdin 读并等待壳退出）")
	cliTokenFile := flag.String("cli-token-file", "", "从文件读 CLI token（缺省随机生成）")
	publicURL := flag.String("public-url", "", "对外访问地址（如 https://yimu.example.com），用于媒体链接与 Host/Origin 白名单")
	webDir := flag.String("web-dir", "", "静态站点目录（web/dist）；为空时只提供接口")
	extraHosts := flag.String("hosts", "", "额外允许的 Host，逗号分隔；--public-url 的主机会自动加入")
	flag.Parse()
	if *dataDir == "" {
		return errors.New("缺少 --data-dir")
	}
	// 服务器模式：token 从文件读，不为 stdin 的 EOF 退出（容器里 stdin 通常是 /dev/null）。
	serverMode := *tokenFile != ""
	if err := ensurePrivateDir(*dataDir); err != nil {
		return fmt.Errorf("创建数据目录: %w", err)
	}

	var token, cliToken string
	var stdin *bufio.Reader
	var err error
	if serverMode {
		if token, err = readTokenFile(*tokenFile, "token"); err != nil {
			return err
		}
		if *cliTokenFile != "" {
			if cliToken, err = readTokenFile(*cliTokenFile, "CLI token"); err != nil {
				return err
			}
		} else if cliToken, err = randomHex(32); err != nil {
			return err
		}
	} else {
		stdin = bufio.NewReader(os.Stdin)
		if token, err = readToken(stdin, "token"); err != nil {
			return err
		}
		if cliToken, err = readToken(stdin, "CLI token"); err != nil {
			return err
		}
	}
	if cliToken == token {
		return errors.New("CLI token 不得与网页 token 相同")
	}

	// 打开 data.db 前锁住数据目录，同一目录不会有两个 sidecar（退出码 exitDataDirBusy，见 exit.go）。
	unlock, err := lockDataDir(*dataDir)
	if err != nil {
		return err
	}
	defer unlock()

	conn, err := db.Open(filepath.Join(*dataDir, "data.db"))
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := db.Migrate(conn); err != nil {
		return fmt.Errorf("数据库迁移: %w", err)
	}
	// 内置模型和画布配置：首次启动导入，升级后按 model_id 字段级合并。
	if err := builtin.Apply(conn); err != nil {
		return fmt.Errorf("导入内置数据: %w", err)
	}
	// AI 角色库内置数据：哈希没变则跳过；失败不阻止启动（面板为空，日志里有原因）。
	if res, err := aicharacters.Import(conn); err != nil {
		log.Printf("AI 角色库内置数据导入失败: %v", err)
	} else if !res.Skipped {
		log.Printf("AI 角色库内置数据: 共 %d、新增 %d、更新 %d、删除 %d", res.Total, res.Inserted, res.Updated, res.Deleted)
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("监听端口: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port

	// 对外地址：桌面端就是本机 127.0.0.1；服务器模式用 --public-url，媒体链接和 CORS 都按它来。
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	originsList := splitOrigins(*origins)
	hosts := localHosts(port)
	if *publicURL != "" {
		base, origin, host, err := parsePublicURL(*publicURL)
		if err != nil {
			ln.Close()
			return err
		}
		baseURL = base
		originsList = appendUnique(originsList, origin)
		hosts = appendUnique(hosts, host)
	}
	hosts = appendUnique(hosts, splitOrigins(*extraHosts)...)
	if serverMode && *publicURL == "" && *extraHosts == "" {
		// 不知道对外域名，Host 白名单只会把正常访问挡掉；记一条警告，部署文档要求配 --public-url。
		hosts = nil
		log.Print("警告：服务器模式未配置 --public-url/--hosts，已关闭 Host 头校验（请在前面放反向代理并配置对外域名）")
	}

	mediaToken, err := randomHex(32)
	if err != nil {
		ln.Close()
		return fmt.Errorf("生成媒体 token: %w", err)
	}
	if mediaToken == cliToken {
		ln.Close()
		return errors.New("媒体 token 与 CLI token 冲突")
	}
	storage, err := assets.NewLocalStorage(assets.LocalConfig{
		Root:    filepath.Join(*dataDir, "media"),
		BaseURL: baseURL,
		Token:   mediaToken,
	})
	if err != nil {
		ln.Close()
		return err
	}

	a, err := wire(conn, storage, localauth.Config{
		Token:          token,
		CLIToken:       cliToken,
		MediaToken:     mediaToken,
		AllowedOrigins: originsList,
		AllowedHosts:   hosts,
	}, *dataDir, version)
	if err != nil {
		ln.Close()
		return err
	}

	// ctx 是整个进程的关闭信号（stdin SHUTDOWN/EOF、系统信号都会 cancel 它）。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Agent：在 builtin.Apply 之后装配（agentseed 引用内置模型），ctx 用上面的关闭 ctx，
	// 进行中的 Run 随 sidecar 退出取消。Keys 必须是真正的 LocalStorage（ExtractKey），否则拒绝装配。
	agentW, err := wireAgent(ctx, agentWiringDeps{
		DB:        conn,
		Signer:    a.deps.MediaSigner,
		Keys:      storage,
		Objects:   storage,
		Assets:    a.assets,
		Gen:       a.gen.Gen,
		Publisher: a.publisher,
	})
	if err != nil {
		ln.Close()
		return fmt.Errorf("装配 Agent: %w", err)
	}
	a.deps.Agent, a.deps.Skills, a.deps.AdminAgent = agentW.Agent, agentW.Skills, agentW.AdminAgent

	// 脚本节点：找不到内置 Python 时只记警告（任务执行时报错），不阻断启动。
	canvasScript, scriptWorkers, err := wireCanvasScript(ctx, conn, *dataDir, *pythonHome)
	if err != nil {
		// Agent 的周期刷新已在跑：取消 ctx 并等它退出，再让 defer 关库。
		cancel()
		waitDone(shutdownTimeout, agentW.Workers...)
		ln.Close()
		return fmt.Errorf("装配脚本节点: %w", err)
	}
	a.deps.CanvasScript = canvasScript
	bgWorkers := append(append([]<-chan struct{}{}, agentW.Workers...), scriptWorkers...)
	// 生成结果回写画布后经 Agent Hub 推 canvas_changed。
	attachCanvasNotifier(a, agentW.Hub)

	// 服务器模式：静态站点由 sidecar 直接提供（token 走 URL 一次性登录，见 web/src/shared/server.ts）。
	var web *webServer
	if *webDir != "" {
		if web, err = newWebServer(*webDir); err != nil {
			ln.Close()
			return err
		}
	}

	apphttp.MustWire(a.deps)
	apphttp.MustWireCLI(a.deps)
	handler := apphttp.NewRouter(a.deps)
	if web != nil {
		handler = serveWeb(web, handler)
	}
	srv := &nethttp.Server{
		Handler: handler,
		// 防慢速请求头占满连接。
		ReadHeaderTimeout: 10 * time.Second,
	}

	workers := []<-chan struct{}{
		a.cleaner.Start(ctx, projectCleanInterval),
		a.sweeper.Start(ctx, orphanSweepInterval, library.DefaultGracePeriod),
	}
	// 生成后台：先把上个进程的租约判过期并续跑在途任务，再起队列/投递/巡检循环。
	// 在 READY 之前调用；退出时随 ctx 取消停下，没跑完的任务由下次启动续跑。
	workers = append(workers, a.gen.Gen.StartBackground(ctx))
	// 进行中的 Agent Run：ctx 取消后等它们退出（关库后不再写消息）。
	workers = append(workers, goDone(func() { <-ctx.Done(); <-a.deps.Agent.Done() }))
	workers = append(workers, bgWorkers...)

	// 服务器模式没有壳：不监听 stdin（容器里 stdin 是 /dev/null，读到 EOF 会立刻退出）。
	if stdin != nil {
		go func() {
			waitForShutdown(stdin)
			log.Print("收到退出信号（stdin），sidecar 正在关闭")
			cancel()
		}()
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-sigs:
			log.Print("收到系统信号，sidecar 正在关闭")
			cancel()
		case <-ctx.Done():
		}
	}()

	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	fmt.Printf("READY %d\n", port)

	drainGen := func() { a.gen.Gen.Drain(genDrainTimeout) }
	select {
	case err := <-serveErr:
		cancel()
		a.events.Close()
		shutdownAndWait(shutdownTimeout, nil, drainGen, workers...)
		return err
	case <-ctx.Done():
	}
	// 先断开所有 SSE：srv.Shutdown 不会取消在途请求，长连接不关会拖满 shutdownTimeout。
	a.events.Close()
	// 关闭顺序：ctx 已取消（worker 不再开始新一轮）→ 停 HTTP、生成管线 Drain（停止领取、等在途任务收口）、
	// 等后台 worker 退出，三者并行，共用一个 shutdownTimeout 截止时间 → 关数据库（defer）。
	// 必须等 worker 和 Drain 结束再关库：sql.DB.Close 不会等事务以外的后续语句，剩下的步骤只会拿到
	// "sql: database is closed"。
	if !shutdownAndWait(shutdownTimeout, srv.Shutdown, drainGen, workers...) {
		log.Print("等待后台任务/生成任务收口超时，直接关闭数据库（未完成的任务下次启动续跑）")
	}
	log.Print("sidecar 已关闭")
	return nil
}

// canvasNotifier 是 Agent Hub 对外的窄接口（与 generation / http 两处的 notifier 接口等价）。
type canvasNotifier interface {
	NotifyCanvasChanged(userID, projectID, version int64, sourceMark string, op *canvasstate.CanvasOpSummary)
}

// attachCanvasNotifier 把画布变更广播接到两条写路径：生成结果回写，以及手动编辑
// （/canvas/nodes 等）。Hub 晚于这两处 handler 构造，所以用 setter 补注入。
func attachCanvasNotifier(a *app, n canvasNotifier) {
	a.gen.CanvasGen.SetChangeNotifier(n)
	a.deps.CanvasMutation.SetChangeNotifier(n)
}

// shutdownAndWait 是唯一的关闭等待流程：停 HTTP（stopHTTP 可为 nil）、drain（可为 nil）与 workers
// 并行进行，全部共用 timeout 这一个截止时间。全部在期限内结束返回 true。
func shutdownAndWait(timeout time.Duration, stopHTTP func(context.Context) error, drain func(), workers ...<-chan struct{}) bool {
	deadline := time.Now().Add(timeout)
	sctx, scancel := context.WithDeadline(context.Background(), deadline)
	defer scancel()
	waits := append([]<-chan struct{}{}, workers...)
	if stopHTTP != nil {
		waits = append(waits, goDone(func() {
			if err := stopHTTP(sctx); err != nil {
				log.Printf("关闭 HTTP 服务: %v", err)
			}
		}))
	}
	if drain != nil {
		waits = append(waits, goDone(drain))
	}
	return waitDone(time.Until(deadline), waits...)
}

// goDone 在新 goroutine 里跑 f，返回 f 结束后关闭的通道，供 waitDone 等待。
func goDone(f func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	return done
}

// waitDone 等 chans 全部关闭，最多等 timeout；全部关闭返回 true。
func waitDone(timeout time.Duration, chans ...<-chan struct{}) bool {
	var wg sync.WaitGroup
	for _, c := range chans {
		wg.Add(1)
		go func(c <-chan struct{}) {
			defer wg.Done()
			<-c
		}(c)
	}
	all := make(chan struct{})
	go func() {
		wg.Wait()
		close(all)
	}()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-all:
		return true
	case <-t.C:
		return false
	}
}

// ensurePrivateDir 建数据目录并收紧成仅当前用户可访问（data.db 里有 API Key）。
// 早期版本用 0755 建过的老目录也在这里改掉。Windows 的 %APPDATA% 本身是用户私有目录，chmod 只管只读位。
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	return os.Chmod(dir, 0o700)
}

// readToken 读 stdin 的一行 token，label 用于报错指明是哪一个。ReadSlice 受 bufio 默认 4096 字节缓冲限制，
// 超长输入直接报错，不会把任意长的一行读进内存。TrimSpace 同时处理 Windows 的 \r\n。
func readToken(r *bufio.Reader, label string) (string, error) {
	line, err := r.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return "", fmt.Errorf("%s 长度超过 %d", label, maxTokenLen)
	}
	token := strings.TrimSpace(string(line))
	if token == "" && err != nil {
		return "", fmt.Errorf("读取 %s: %w", label, err)
	}
	if len(token) < 32 {
		return "", fmt.Errorf("%s 长度不足 32", label)
	}
	if len(token) > maxTokenLen {
		return "", fmt.Errorf("%s 长度超过 %d", label, maxTokenLen)
	}
	return token, nil
}

// readTokenFile 读服务器模式的 token 文件：一行文本，长度规则与 stdin 一致。
// 文件权限由部署方保证（容器里用 secret 或只读挂载）。
func readTokenFile(path, label string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取 %s 文件: %w", label, err)
	}
	token := strings.TrimSpace(string(b))
	if len(token) < 32 {
		return "", fmt.Errorf("%s 长度不足 32", label)
	}
	if len(token) > maxTokenLen {
		return "", fmt.Errorf("%s 长度超过 %d", label, maxTokenLen)
	}
	return token, nil
}

// parsePublicURL 把 --public-url 拆成三份：媒体基地址（可带路径前缀）、Origin（协议+主机）、Host 头。
// 只接受 http/https，避免把 javascript: 之类的东西拼进媒体地址。
func parsePublicURL(raw string) (base, origin, host string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", "", fmt.Errorf("--public-url 无效: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", "", fmt.Errorf("--public-url 只支持 http/https，收到 %q", u.Scheme)
	}
	if u.Host == "" {
		return "", "", "", errors.New("--public-url 缺少主机名")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", errors.New("--public-url 不能带查询参数或片段")
	}
	base = u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/")
	origin = u.Scheme + "://" + u.Host
	return base, origin, u.Host, nil
}

// appendUnique 追加非空且未出现过的值（保持顺序）。
func appendUnique(list []string, values ...string) []string {
	seen := make(map[string]bool, len(list))
	for _, v := range list {
		seen[v] = true
	}
	for _, v := range values {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		list = append(list, v)
	}
	return list
}

// waitForShutdown 阻塞到 stdin 上出现一行 SHUTDOWN 或 EOF（壳退出、崩溃、被强杀都会关管道）。
func waitForShutdown(r *bufio.Reader) {
	for {
		line, err := r.ReadString('\n')
		if strings.TrimSpace(line) == "SHUTDOWN" || err != nil {
			return
		}
	}
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// localHosts 是本机客户端访问 sidecar 时合法的 Host 头（网页、CLI、媒体 URL 都用 127.0.0.1:<端口>）。
func localHosts(port int) []string {
	return []string{fmt.Sprintf("127.0.0.1:%d", port), fmt.Sprintf("localhost:%d", port)}
}

func splitOrigins(s string) []string {
	var out []string
	for _, o := range strings.Split(s, ",") {
		if o = strings.TrimSpace(o); o != "" {
			out = append(out, o)
		}
	}
	return out
}
