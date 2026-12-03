// 服务器模式的静态站点：sidecar 自己把 web/dist 发出去，前面只放一层 TLS 反向代理。
// /api/* 和 /media/* 是 sidecar 的接口，其余路径都是前端页面；未知路径回落 index.html
// （前端用 BrowserRouter，/canvas/1 这类地址直接刷新也要能打开）。
package main

import (
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type webServer struct {
	dir   string
	files http.Handler
}

func newWebServer(dir string) (*webServer, error) {
	if _, err := os.Stat(filepath.Join(dir, "index.html")); err != nil {
		return nil, fmt.Errorf("静态目录 %s 缺少 index.html: %w", dir, err)
	}
	return &webServer{dir: dir, files: http.FileServer(http.Dir(dir))}, nil
}

// isAPIPath 判断是不是 sidecar 自己的接口；其余路径都属于前端。
func isAPIPath(p string) bool {
	return p == "/media" || strings.HasPrefix(p, "/media/") || strings.HasPrefix(p, "/api/")
}

// serveWeb 先按路径分流，再交给各自的 handler：静态资源不走 token 校验（页面本身不含数据），
// 接口仍然由 localauth 中间件把关。
func serveWeb(web *webServer, api http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAPIPath(r.URL.Path) {
			api.ServeHTTP(w, r)
			return
		}
		web.ServeHTTP(w, r)
	})
}

func (s *webServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	// path.Clean 把 ../ 收掉，再拼到站点目录下，确保读不到目录外的文件。
	rel := path.Clean("/" + r.URL.Path)
	file := filepath.Join(s.dir, filepath.FromSlash(rel))
	if _, err := os.Stat(file); err == nil {
		// 文件交给 FileServer；目录也交给它，由它去找 index.html。
		s.files.ServeHTTP(w, r)
		return
	}
	// 前端路由：返回首页，由前端路由决定渲染什么。
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, filepath.Join(s.dir, "index.html"))
}
