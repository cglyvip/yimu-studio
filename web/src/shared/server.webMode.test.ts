// 服务器模式（生产构建、浏览器直接打开部署在服务器上的站点）的会话逻辑。
// 这段只在非 Tauri 的生产构建生效；这里用 MODE=test 走同一条分支。
import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@tauri-apps/api/core', () => ({ invoke: vi.fn() }));
vi.mock('@tauri-apps/api/event', () => ({ listen: vi.fn(async () => () => undefined) }));

import {
  buildHttpUrl,
  buildWsUrl,
  clearWebSessionToken,
  getServerInfo,
  resetServerInfoForTest,
  saveWebSessionToken,
  sidecarOrigin,
  webModeAvailable,
  webSession,
} from './server';

const TOKEN = 't'.repeat(64);

function navigate(search: string): void {
  window.history.replaceState({}, '', `/${search}`);
}

beforeEach(() => {
  // 非 Tauri 浏览器
  delete (window as unknown as Record<string, unknown>).__TAURI_INTERNALS__;
  resetServerInfoForTest();
  window.localStorage.clear();
  navigate('');
});

describe('webModeAvailable', () => {
  it('生产构建（测试环境）里普通浏览器可以走服务器模式', () => {
    expect(webModeAvailable()).toBe(true);
  });

  it('Tauri 桌面端不走服务器模式', () => {
    (window as unknown as Record<string, unknown>).__TAURI_INTERNALS__ = {};
    expect(webModeAvailable()).toBe(false);
    expect(webSession()).toBeNull();
  });
});

describe('webSession', () => {
  it('URL 里的 token 存进 localStorage 并从地址栏去掉', () => {
    navigate(`?token=${TOKEN}`);
    const session = webSession();
    expect(session?.token).toBe(TOKEN);
    expect(session?.origin).toBe(window.location.origin);
    expect(window.location.search).toBe('');
    expect(window.localStorage.getItem('yimu.serverSession')).toBe(TOKEN);
  });

  it('之后从 localStorage 恢复，不再需要 URL 参数', () => {
    saveWebSessionToken(TOKEN);
    expect(webSession()?.token).toBe(TOKEN);
    expect(window.location.search).toBe('');
  });

  it('过短的 token 不当成会话', () => {
    navigate('?token=short');
    expect(webSession()).toBeNull();
    // 无效参数也不留在地址栏
    expect(window.location.search).toBe('');
  });

  it('清掉 token 之后恢复正常', () => {
    saveWebSessionToken(TOKEN);
    expect(webSession()).not.toBeNull();
    clearWebSessionToken();
    expect(webSession()).toBeNull();
  });

  it('getServerInfo 直接返回当前站点上的会话', async () => {
    saveWebSessionToken(TOKEN);
    await expect(getServerInfo()).resolves.toEqual({
      port: Number(window.location.port) || (window.location.protocol === 'https:' ? 443 : 80),
      token: TOKEN,
      origin: window.location.origin,
    });
  });
});

describe('saveWebSessionToken', () => {
  it('长度不足 32 位时拒绝并提示', () => {
    expect(() => saveWebSessionToken('short')).toThrow(/不足 32 位/);
  });

  it('去掉首尾空白后保存', () => {
    saveWebSessionToken(`  ${TOKEN}\n`);
    expect(webSession()?.token).toBe(TOKEN);
  });
});

describe('带 origin 的地址构造', () => {
  const remote = { port: 443, token: TOKEN, origin: 'https://yimu.example.com' };

  it('HTTP 地址用 origin 前缀', () => {
    expect(buildHttpUrl(remote, '/api/v1/ping')).toBe('https://yimu.example.com/api/v1/ping');
  });

  it('WebSocket 地址跟着 origin 换成 wss', () => {
    expect(buildWsUrl(remote, '/api/v1/agent/ws')).toBe(
      `wss://yimu.example.com/api/v1/agent/ws?token=${TOKEN}`,
    );
  });

  it('没有 origin 时仍然指本机回环地址', () => {
    expect(sidecarOrigin({ port: 54321, token: 't' })).toBe('http://127.0.0.1:54321');
    expect(buildWsUrl({ port: 54321, token: 't' }, '/ws')).toBe('ws://127.0.0.1:54321/ws?token=t');
  });
});
