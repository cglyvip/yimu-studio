// @vitest-environment jsdom
import '../testing/domSetup';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { App as AntApp } from 'antd';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const api = vi.hoisted(() => ({ get: vi.fn(), save: vi.fn(), test: vi.fn() }));
vi.mock('../api', async (original) => ({
  ...(await original<typeof import('../api')>()),
  getImageHost: api.get,
  saveImageHost: api.save,
  testImageHost: api.test,
}));
import { ImageHostCard } from './ImageHostCard';

const saved = { enabled: true, endpoint: 'https://images.example/api/1/upload', hasApiKey: true, expiration: 'P1D' };
function setup() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(<QueryClientProvider client={qc}><AntApp><ImageHostCard /></AntApp></QueryClientProvider>);
  return qc;
}

beforeEach(() => {
  api.get.mockReset().mockResolvedValue({ ...saved });
  api.save.mockReset().mockResolvedValue({ ...saved });
  api.test.mockReset().mockResolvedValue({ ok: true, message: '上传成功', url: 'https://cdn.example/test.png' });
});

describe('ImageHostCard', () => {
  it('回显非敏感配置；已保存的 Key 只用占位提示，说明仅支持图片和公网风险', async () => {
    setup();
    await screen.findByDisplayValue(saved.endpoint);
    const key = screen.getByLabelText('API Key') as HTMLInputElement;
    expect(key.value).toBe('');
    expect(key.placeholder).toContain('留空保留');
    expect(screen.getByText(/不支持音频和视频/)).toBeTruthy();
    expect(screen.getByText(/图片将成为公网/)).toBeTruthy();
    expect(api.test).not.toHaveBeenCalled();
  });

  it('保存时可保留原 Key；新 Key 保存成功后清空且不进入查询缓存', async () => {
    const qc = setup();
    await screen.findByDisplayValue(saved.endpoint);
    fireEvent.click(screen.getByRole('button', { name: /保\s*存/ }));
    await waitFor(() => expect(api.save).toHaveBeenCalledTimes(1));
    expect(api.save.mock.calls[0][0]).toEqual({ enabled: true, endpoint: saved.endpoint, apiKey: '', expiration: 'P1D' });
    fireEvent.change(screen.getByLabelText('API Key'), { target: { value: 'test-only-new-secret' } });
    fireEvent.click(screen.getByRole('button', { name: /保\s*存/ }));
    await waitFor(() => expect(api.save).toHaveBeenCalledTimes(2));
    await waitFor(() => expect((screen.getByLabelText('API Key') as HTMLInputElement).value).toBe(''));
    expect(JSON.stringify(qc.getQueryData(['settings-image-host']))).not.toContain('test-only-new-secret');
    expect(qc.getMutationCache().getAll()).toHaveLength(0);
  });

  it('换上传地址必须显式填写新 Key，禁止误向新站发送旧凭据', async () => {
    setup();
    await screen.findByDisplayValue(saved.endpoint);
    fireEvent.change(screen.getByLabelText('上传接口'), { target: { value: 'https://other.example/api/1/upload' } });
    fireEvent.click(screen.getByRole('button', { name: /保\s*存/ }));
    expect(await screen.findByText(/更换上传接口后请重新填写 API Key/)).toBeTruthy();
    expect(api.save).not.toHaveBeenCalled();
  });

  it('未配置时可直接保持关闭，不强迫填写地址与 Key', async () => {
    api.get.mockResolvedValue({ enabled: false, endpoint: '', hasApiKey: false, expiration: '' });
    setup();
    await screen.findByText('未启用');
    fireEvent.click(screen.getByRole('button', { name: /保\s*存/ }));
    await waitFor(() => expect(api.save).toHaveBeenCalledWith({ enabled: false, endpoint: '', apiKey: '', expiration: '' }));
  });

  it('不允许 HTTP 地址', async () => {
    setup();
    await screen.findByDisplayValue(saved.endpoint);
    fireEvent.change(screen.getByLabelText('上传接口'), { target: { value: 'http://images.example/api/1/upload' } });
    fireEvent.click(screen.getByRole('button', { name: /保\s*存/ }));
    expect(await screen.findByText(/完整的 HTTPS/)).toBeTruthy();
    expect(api.save).not.toHaveBeenCalled();
  });

  it('测试连接必须确认实际上传，不隐式保存；失败原因可见', async () => {
    api.test.mockResolvedValue({ ok: false, message: '图床拒绝上传：HTTP 403' });
    setup();
    await screen.findByDisplayValue(saved.endpoint);
    fireEvent.click(screen.getByRole('button', { name: '测试上传' }));
    expect(await screen.findByText(/会向所填图床上传一张小测试图片/)).toBeTruthy();
    expect(api.test).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: '确认上传' }));
    expect(await screen.findByText(/HTTP 403/)).toBeTruthy();
    expect(api.test).toHaveBeenCalledTimes(1);
    expect(api.save).not.toHaveBeenCalled();
  });

  it('读取失败时显示错误和重试，禁止用空表单覆盖旧配置', async () => {
    api.get.mockRejectedValue(new Error('临时读取失败'));
    setup();
    expect(await screen.findByText('临时读取失败')).toBeTruthy();
    expect((screen.getByRole('button', { name: /保\s*存/ }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByRole('button', { name: '重试' })).toBeTruthy();
  });
});
