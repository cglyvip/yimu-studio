// 网页端调试实例：把最新源码的 sidecar + Vite 一起拉起来，写一份状态文件给 /dev 入口用。
//
// 前置：先用缓存里的 Go 构建 sidecar（见 server/ 的 go.mod）：
//   D:\HW_data\Yimu-deploy-cache-20261202\toolchain\go\bin\go.exe build -o %TEMP%\miaoju-latest-sidecar.exe .\cmd\sidecar
//
// 用法（仓库根目录）：
//   node web/start-dev-session.mjs [--port 5179] [--sidecar <exe>] [--data-dir <目录>]
// 起来后浏览器直接打开 http://127.0.0.1:<port>/ 即可 —— vite.config.ts 的开发插件会把
// 本文件写下的 sidecar 端口和 token 注入 index.html 的 sessionStorage，任意路径都通。
// 不带 --data-dir 时用一次性临时目录，绝不碰日常数据。
import { spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdtempSync, mkdirSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';

const arg = (name, fallback) => {
  const i = process.argv.indexOf(name);
  return i > 0 && process.argv[i + 1] ? process.argv[i + 1] : fallback;
};
const repo = resolve(fileURLToPath(new URL('../', import.meta.url)));
const webPort = Number(arg('--port', 5179));
const dataDir = arg('--data-dir', null) ? resolve(arg('--data-dir')) : mkdtempSync(join(tmpdir(), 'yimu-web-dev-'));
const bin = resolve(arg('--sidecar', join(tmpdir(), 'miaoju-latest-sidecar.exe')));
const token = randomBytes(32).toString('hex');
const cliToken = randomBytes(32).toString('hex');

const sidecar = spawn(bin, ['--data-dir', dataDir, '--origins', `http://127.0.0.1:${webPort},http://localhost:${webPort}`], {
  stdio: ['pipe', 'pipe', 'inherit'],
});
sidecar.stdin.write(`${token}\n${cliToken}\n`);
const rl = createInterface({ input: sidecar.stdout });
const sidecarPort = await new Promise((resolvePort, reject) => {
  const timer = setTimeout(() => reject(new Error('sidecar 60 秒内没有就绪')), 60_000);
  rl.on('line', (line) => {
    const m = /^READY (\d+)$/.exec(line);
    if (m) {
      clearTimeout(timer);
      resolvePort(Number(m[1]));
    }
  });
  sidecar.once('exit', (code) => reject(new Error(`sidecar 提前退出（退出码 ${code}）`)));
});

const vite = spawn(process.execPath, [join(repo, 'web/node_modules/vite/bin/vite.js'), '--port', String(webPort), '--strictPort', '--host', '127.0.0.1'], {
  cwd: join(repo, 'web'),
  stdio: ['ignore', 'inherit', 'inherit'],
});
const statePath = join(repo, '.ratchet/state/browser-mode.json');
mkdirSync(join(repo, 'web/../.ratchet/state'), { recursive: true });
writeFileSync(
  statePath,
  JSON.stringify({ ready: true, url: `http://127.0.0.1:${webPort}/?ratchet_port=${sidecarPort}&ratchet_token=${token}`, sidecarPort, webPort, dataDir, ownDataDir: true, cliToken }, null, 2),
);
console.log(`网页端开发服务：http://127.0.0.1:${webPort}/（任意路径都能直接用，会话由 dev 服务器注入）`);
console.log(`isolated data dir: ${dataDir}, sidecar: 127.0.0.1:${sidecarPort}`);

const stop = () => {
  vite.kill();
  sidecar.stdin.end();
};
process.on('SIGINT', stop);
process.on('SIGTERM', stop);
await Promise.all([new Promise((r) => sidecar.once('exit', r)), new Promise((r) => vite.once('exit', r))]);
