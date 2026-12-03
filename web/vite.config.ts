import { defineConfig } from 'vitest/config';
import type { Plugin } from 'vite';
import react from '@vitejs/plugin-react';
import { fileURLToPath } from 'node:url';
import { readFile } from 'node:fs/promises';

const STATE_FILE = fileURLToPath(new URL('../.ratchet/state/browser-mode.json', import.meta.url));

/** 读启动脚本写的状态文件；没起来时返回 null（页面照旧提示“本地服务未启动”）。 */
async function devSession(): Promise<{ sidecarPort: number; token: string } | null> {
  try {
    const raw = JSON.parse(await readFile(STATE_FILE, 'utf8')) as {
      sidecarPort?: number;
      port?: number;
      url?: string;
    };
    const sidecarPort = raw.sidecarPort ?? raw.port;
    const token = new URL(raw.url ?? '', 'http://127.0.0.1').searchParams.get('ratchet_token');
    if (!sidecarPort || !token) return null;
    return { sidecarPort, token };
  } catch {
    return null;
  }
}

// 开发调试便利：纯浏览器里连不上 sidecar，得把本次 sidecar 的端口和 token 传给前端
// （见 src/shared/server.ts 的浏览器验证模式）。这里直接在 dev 的 index.html 里把会话写进
// sessionStorage，任意地址（`/`、`/canvas/1`、刷新、新标签）都能连上；生产构建不会带上它
// （apply: 'serve'，且 HMR/构建走不到 configureServer）。
function devSidecarLaunch(): Plugin {
  return {
    name: 'yimu-dev-sidecar-launch',
    apply: 'serve',
    transformIndexHtml: {
      order: 'pre',
      async handler() {
        const s = await devSession();
        if (!s) return;
        return [
          {
            tag: 'script',
            injectTo: 'head-prepend',
            children: `try{sessionStorage.setItem('ratchet.browserSession',JSON.stringify({port:${s.sidecarPort},token:${JSON.stringify(s.token)}}))}catch(e){}`,
          },
        ];
      },
    },
    configureServer(server) {
      // /dev 与 /__dev 前缀会被 use() 去掉，这里按原始地址判断。
      server.middlewares.use(async (req, res, next) => {
        if (req.url !== '/__dev/session') return next();
        res.setHeader('Content-Type', 'application/json; charset=utf-8');
        res.setHeader('Cache-Control', 'no-store');
        const s = await devSession();
        if (!s) {
          res.statusCode = 503;
          res.end('没有连上本地开发服务：先在仓库根目录运行 node web/start-dev-session.mjs');
          return;
        }
        res.end(JSON.stringify({ sidecarPort: s.sidecarPort, token: s.token }));
      });
      if (server.config.command === 'serve') {
        server.config.logger.info(`开发服务已就绪：http://127.0.0.1:${server.config.server.port}/`);
      }
    },
  };
}

export default defineConfig({
  // 3D 导演台（modules/canvas/editor/nodes/director/desk）的模型库 import.meta.glob
  // 需要把 fbx/obj 当资源模块处理。
  assetsInclude: ['**/*.fbx', '**/*.obj'],
  plugins: [react(), devSidecarLaunch()],
  // 资源用站点根的绝对路径：画布路由是 /canvas/:id 这样的多级路径，相对路径 './'
  // 在深层路由下刷新时会把 ./assets、./models 解析成 /canvas/assets… 而 404。
  // Tauri 的 tauri://localhost 与 http://tauri.localhost 都以站点根提供 dist，
  // 找不到的路径回落到 index.html，所以绝对路径 + BrowserRouter 可用。
  base: '/',
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: { port: 5173, strictPort: true },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: './src/setupTests.ts',
  },
});
