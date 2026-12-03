// 前端与本地 sidecar 之间的唯一入口：端口和 token 只从这里取。
// sidecar 的端口每次启动都不同，所以**任何地方都不要把拼好的地址存起来**
// ——存进画布的话，重启后全部失效。（服务器模式例外：只把 token 存进 localStorage，
// 地址永远取当前页面的 origin，换域名/端口都不会失效。）
import { invoke as tauriInvoke } from '@tauri-apps/api/core';
import { listen as tauriListen, type UnlistenFn } from '@tauri-apps/api/event';

/** 不在 Tauri 壳里（纯浏览器调试）：没有 sidecar 可连。服务器模式下用它表示“还没登录/令牌不对”。 */
export class NotTauriError extends Error {
  constructor(message = '请在桌面应用中运行') {
    super(message);
    this.name = 'NotTauriError';
  }
}

function isTauri(): boolean {
  return typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window;
}

/*
 * 浏览器验证模式（只在开发构建生效，生产包里 import.meta.env.DEV 被静态替换成 false，整段被删掉）。
 *
 * macOS 的 Tauri 用 WKWebView，没有 DevTools 协议，自动化验证驱动不了桌面窗口。
 * 所以由 scripts/ratchet/browser-mode.mjs 单独起一个 sidecar（临时数据目录），再起 Vite，
 * 用 `http://localhost:5173/?ratchet_port=<端口>&ratchet_token=<token>` 打开。
 * 这里读到这两个参数后存进 sessionStorage 并从地址栏去掉，之后的路由跳转、刷新都沿用。
 * 只替代"取端口和 token"和"sidecar 状态"两件事；其余壳命令（数据目录、对话框等）照旧报“请在桌面应用中运行”。
 */
const BROWSER_SESSION_KEY = 'ratchet.browserSession';
const BROWSER_PARAMS = ['ratchet_port', 'ratchet_token'] as const;

function validSession(v: unknown): ServerInfo | null {
  if (!v || typeof v !== 'object') return null;
  const { port, token } = v as Partial<ServerInfo>;
  if (typeof port !== 'number' || !Number.isInteger(port) || port <= 0 || port >= 65536) return null;
  if (typeof token !== 'string' || token.length < 32) return null;
  return { port, token };
}

/** 浏览器验证模式的会话；不在该模式（或是生产构建）返回 null。 */
export function browserSession(): ServerInfo | null {
  if (!import.meta.env.DEV || typeof window === 'undefined' || isTauri()) return null;
  try {
    const url = new URL(window.location.href);
    if (url.searchParams.has('ratchet_port') || url.searchParams.has('ratchet_token')) {
      const info = validSession({
        port: Number(url.searchParams.get('ratchet_port')),
        token: url.searchParams.get('ratchet_token') ?? '',
      });
      for (const k of BROWSER_PARAMS) url.searchParams.delete(k);
      window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash);
      if (info) {
        window.sessionStorage.setItem(BROWSER_SESSION_KEY, JSON.stringify(info));
        return info;
      }
    }
    const saved = window.sessionStorage.getItem(BROWSER_SESSION_KEY);
    return saved ? validSession(JSON.parse(saved)) : null;
  } catch {
    return null;
  }
}

/*
 * 服务器模式（生产构建、浏览器直接打开部署在服务器上的站点）。
 *
 * sidecar 用 `--web-dir` 把 web/dist 一起发出去，用户只有一条访问路径：
 * 用 https://域名/?token=<令牌> 打开（令牌长度 ≥32，部署时由 --token-file 指定）。
 * 这里读到 token 后存进 localStorage 并从地址栏去掉；之后在任何标签页、任何路由都直接可用。
 * 只存 token 不存地址：地址永远取当前页面的 origin，换域名/端口不会失效。
 * 本地开发（import.meta.env.DEV）走上面的浏览器验证模式，不会进这里。
 */
const WEB_SESSION_KEY = 'yimu.serverSession';
const WEB_TOKEN_PARAM = 'token';

/** 当前页面是否可能处于服务器模式（生产构建的普通浏览器）。单测（MODE=test）按生产构建处理。 */
export function webModeAvailable(): boolean {
  const prod = !import.meta.env.DEV || import.meta.env.MODE === 'test';
  return prod && typeof window !== 'undefined' && !isTauri();
}

function webPort(): number {
  const port = Number(window.location.port);
  if (Number.isInteger(port) && port > 0 && port < 65536) return port;
  return window.location.protocol === 'https:' ? 443 : 80;
}

/** 读 URL 里的一次性 token（读到就存下来并从地址栏去掉），读不到再读 localStorage。 */
function readWebToken(): string | null {
  try {
    const url = new URL(window.location.href);
    if (url.searchParams.has(WEB_TOKEN_PARAM)) {
      const fromUrl = url.searchParams.get(WEB_TOKEN_PARAM) ?? '';
      // 无效参数也去掉，免得刷新时反复出现在地址栏。
      url.searchParams.delete(WEB_TOKEN_PARAM);
      window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash);
      if (fromUrl.length >= 32) {
        window.localStorage.setItem(WEB_SESSION_KEY, fromUrl);
        return fromUrl;
      }
    }
    const saved = window.localStorage.getItem(WEB_SESSION_KEY);
    return saved && saved.length >= 32 ? saved : null;
  } catch {
    return null;
  }
}

/** 服务器模式的会话；没有 token（还没登录）时返回 null，由 SidecarGate 显示登录页。 */
export function webSession(): ServerInfo | null {
  if (!webModeAvailable()) return null;
  const token = readWebToken();
  return token ? { port: webPort(), token, origin: window.location.origin } : null;
}

/** 登录页用：存下 token 并清缓存，调用方随后 reload 即可重新走 getServerInfo。 */
export function saveWebSessionToken(raw: string): void {
  const token = raw.trim();
  if (token.length < 32) throw new Error('访问令牌长度不足 32 位，请检查是否复制完整');
  window.localStorage.setItem(WEB_SESSION_KEY, token);
  cached = null;
}

export function clearWebSessionToken(): void {
  try {
    window.localStorage.removeItem(WEB_SESSION_KEY);
  } catch {
    // 非浏览器环境
  }
  cached = null;
}

// 服务器模式下验证过的 token：只验证一次，之后复用（token 换了就是新的会话）。
const verifiedWebTokens = new Set<string>();

/** 服务器模式：先确认 token 能通过鉴权，免得令牌写错后整页都是 401。网络问题交给后续请求报错。 */
async function assertWebToken(info: ServerInfo): Promise<void> {
  if (verifiedWebTokens.has(info.token)) return;
  try {
    const res = await fetch(`${sidecarOrigin(info)}/api/v1/ping`, { headers: authHeaders(info) });
    if (res.status === 401 || res.status === 403) {
      verifiedWebTokens.delete(info.token);
      throw new NotTauriError('访问令牌无效或已被更换，请重新登录');
    }
    if (res.ok) verifiedWebTokens.add(info.token);
  } catch (e) {
    if (e instanceof NotTauriError) throw e;
    // 网络不通（离线、服务刚重启）：让后续请求去报错，不在这里挡住启动。
  }
}

async function invoke<T>(...a: [cmd: string, args?: Record<string, unknown>]): Promise<T> {
  if (isTauri()) return tauriInvoke<T>(...a);
  const browser = browserSession();
  const web = browser ? null : webSession();
  const session = browser ?? web;
  if (session) {
    if (web) await assertWebToken(web);
    const [cmd] = a;
    // 服务器模式 / 浏览器验证模式下 sidecar 不归前端管：restart 直接返回当前会话
    if (cmd === 'server_info' || cmd === 'restart_sidecar') return session as T;
    if (cmd === 'sidecar_status') return { status: 'ready' } as T;
  }
  throw new NotTauriError();
}

function listen<T>(name: string, cb: (e: { payload: T }) => void): Promise<UnlistenFn> {
  // 纯浏览器没有事件通道：返回空的 unlisten，不 reject
  return isTauri() ? tauriListen<T>(name, cb) : Promise.resolve(() => undefined);
}

export interface ServerInfo {
  port: number;
  token: string;
  /** 服务器模式：站点的对外地址（如 https://yimu.example.com）。桌面端没有这个字段，按本机 127.0.0.1 拼。 */
  origin?: string;
}

/** sidecar 的对外基地址：桌面端是本机回环地址，服务器模式是站点 origin。 */
export function sidecarOrigin(info: ServerInfo): string {
  return info.origin ?? `http://127.0.0.1:${info.port}`;
}

let cached: Promise<ServerInfo> | null = null;
let invalidatorRegistered = false;

/**
 * 全局监听状态事件、清端口缓存，不依赖任何组件挂载：sidecar 自动重启后端口和 token 都会变，
 * Gate 之外（或 Gate 挂载之前）缓存过的调用方下次也能拿到新值。第一次写缓存时注册，只注册一次。
 */
function ensureCacheInvalidator(): void {
  if (invalidatorRegistered) return;
  invalidatorRegistered = true;
  try {
    listen(SIDECAR_STATE_EVENT, () => {
      cached = null;
    }).catch(() => {
      invalidatorRegistered = false;
    });
  } catch {
    // 非 Tauri 环境（纯浏览器调试）没有事件通道
    invalidatorRegistered = false;
  }
}

/** 记入缓存；失败时清掉，下次调用会重试。 */
function track(pending: Promise<ServerInfo>): Promise<ServerInfo> {
  ensureCacheInvalidator();
  cached = pending;
  pending.catch(() => {
    if (cached === pending) cached = null;
  });
  return pending;
}

/** 取 sidecar 的端口和 token。sidecar 启动中时会等到就绪或失败。成功后缓存；失败不缓存。 */
export function getServerInfo(): Promise<ServerInfo> {
  return cached ?? track(invoke<ServerInfo>('server_info'));
}

/** sidecar 状态，与 src-tauri/src/lifecycle.rs 的 SidecarStatus 一致（不含 token）。 */
export type SidecarStatus =
  | { status: 'starting' }
  /** 启动前正在迁移数据目录（设置页更改数据目录后重启的那一次）。waiting：在等上一次迁移结束。 */
  | { status: 'migrating'; waiting?: boolean }
  | { status: 'ready' }
  | { status: 'failed'; reason: string };

/** 壳广播 sidecar 状态变化的事件名，与 src-tauri/src/lib.rs 的 SIDECAR_STATE_EVENT 一致。 */
export const SIDECAR_STATE_EVENT = 'sidecar-state';

export function getSidecarStatus(): Promise<SidecarStatus> {
  return invoke<SidecarStatus>('sidecar_status');
}

/** 重启 sidecar（失败页“重试”、切换数据目录后）。端口和 token 都会变，缓存随之更新。 */
export function restartSidecar(): Promise<ServerInfo> {
  return track(invoke<ServerInfo>('restart_sidecar'));
}

/** 订阅 sidecar 状态变化。任何变化都清掉端口缓存：重启后端口和 token 都会变。 */
export function onSidecarStatus(cb: (s: SidecarStatus) => void): Promise<UnlistenFn> {
  return listen<SidecarStatus>(SIDECAR_STATE_EVENT, (e) => {
    cached = null;
    cb(e.payload);
  });
}

/** 与 src-tauri/src/data_dir.rs 的 DataDirInfo 一致。 */
export interface DataDirInfo {
  current: string;
  default: string;
  custom: boolean;
}

/** 当前数据目录。location.json 损坏时 reject（带原因）。 */
export function getDataDir(): Promise<DataDirInfo> {
  return invoke<DataDirInfo>('get_data_dir');
}

/**
 * 失败页“改用默认数据目录”：删掉自定义目录配置再重启 sidecar。
 * 只改用哪个目录，不搬、不删原目录里的数据。
 */
export async function switchToDefaultDataDir(): Promise<ServerInfo> {
  try {
    await invoke<DataDirInfo>('set_data_dir', { path: null });
  } catch (e) {
    throw new DataDirSwitchError(String(e));
  }
  return restartSidecar();
}

/** 切换配置这一步失败（此时没有重启）。重启失败则照常是 restart_sidecar 的原因字符串，由失败页显示。 */
export class DataDirSwitchError extends Error {
  constructor(reason: string) {
    super(`无法切换到默认数据目录：${reason}`);
    this.name = 'DataDirSwitchError';
  }
}

export function buildHttpUrl(info: ServerInfo, path: string): string {
  return `${sidecarOrigin(info)}${path}`;
}

function withToken(url: string, token: string): string {
  return `${url}${url.includes('?') ? '&' : '?'}token=${encodeURIComponent(token)}`;
}

/** <img>/<video> 和 mediabunny 用的地址：它们带不了 Authorization 头，token 放查询参数。 */
export function buildMediaUrl(info: ServerInfo, path: string): string {
  return withToken(buildHttpUrl(info, path), info.token);
}

/** EventSource 同样带不了请求头，token 放查询参数。 */
export function buildEventSourceUrl(info: ServerInfo, path: string): string {
  return withToken(buildHttpUrl(info, path), info.token);
}

/** http(s) 换成 ws(s)：服务器模式的站点走 https，WebSocket 也必须是 wss。 */
export function wsOrigin(origin: string): string {
  return origin.replace(/^http/, 'ws');
}

/** 浏览器没法给 WebSocket 握手设请求头，token 同样放查询参数。 */
export function buildWsUrl(info: ServerInfo, path: string): string {
  return withToken(`${wsOrigin(sidecarOrigin(info))}${path}`, info.token);
}

export function authHeaders(info: ServerInfo): { Authorization: string } {
  return { Authorization: `Bearer ${info.token}` };
}

/** 仅供测试清缓存。 */
export function resetServerInfoForTest(): void {
  cached = null;
  invalidatorRegistered = false;
  try {
    window.sessionStorage.removeItem(BROWSER_SESSION_KEY);
  } catch {
    // 非浏览器环境
  }
  clearWebSessionToken();
}
