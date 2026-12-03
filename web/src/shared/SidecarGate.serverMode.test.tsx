// 服务器模式：没有 token 时 SidecarGate 显示登录页，而不是桌面端的“本地服务未启动”。
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const { saveWebSessionToken } = vi.hoisted(() => ({
  saveWebSessionToken: vi.fn((raw: string) => {
    if (typeof raw !== 'string' || raw.trim().length < 32) {
      throw new Error('访问令牌长度不足 32 位，请检查是否复制完整');
    }
  }),
}));

vi.mock('./server', async () => {
  const actual = await vi.importActual<typeof import('./server')>('./server');
  return {
    ...actual,
    getServerInfo: vi.fn(async () => {
      throw new actual.NotTauriError();
    }),
    getSidecarStatus: vi.fn(async () => ({ status: 'ready' as const })),
    onSidecarStatus: vi.fn(async () => () => undefined),
    getDataDir: vi.fn(async () => ({ current: '', default: '', custom: false })),
    webModeAvailable: () => true,
    saveWebSessionToken,
  };
});

import { SidecarGate } from './SidecarGate';

// 注意：beforeEach 的回调不能直接返回 mockClear()（它返回 spy 本身，Vitest 会当成清理函数调用）。
beforeEach(() => {
  saveWebSessionToken.mockClear();
});

describe('SidecarGate 服务器模式', () => {
  it('没有 token 时显示访问令牌登录页，不显示“本地服务未启动”', async () => {
    render(<SidecarGate>{() => <div>页面内容</div>}</SidecarGate>);
    expect(await screen.findByText(/服务器模式 · 需要访问令牌/)).toBeTruthy();
    expect(screen.queryByText(/本地服务未启动/)).toBeNull();
    expect(screen.queryByText('页面内容')).toBeNull();
  });

  it('令牌太短时提示，不保存', async () => {
    render(<SidecarGate>{() => <div>页面内容</div>}</SidecarGate>);
    await screen.findByText(/服务器模式 · 需要访问令牌/);
    await userEvent.type(screen.getByPlaceholderText(/访问令牌/), 'short');
    await userEvent.click(screen.getByRole('button', { name: '连接' }));
    expect(await screen.findByText(/不足 32 位/)).toBeTruthy();
    expect(saveWebSessionToken).toHaveBeenCalledWith('short');
  });
});
