import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('@/shared/server', () => ({
  getServerInfo: async () => ({ port: 4321, token: 't'.repeat(64) }),
  buildHttpUrl: (info: { port: number }, path: string) => `http://127.0.0.1:${info.port}${path}`,
  authHeaders: (info: { token: string }) => ({ Authorization: `Bearer ${info.token}` }),
  restartSidecar: (...a: unknown[]) => restartSidecar(...a),
}));
const restartSidecar = vi.fn();
vi.mock('@tauri-apps/api/core', () => ({ invoke: vi.fn() }));
vi.mock('@tauri-apps/api/app', () => ({ getVersion: async () => '0.1.0' }));

import { invoke } from '@tauri-apps/api/core';
import { applyDataDirChange, deleteModel, getGeneral, getImageHost, saveImageHost, testImageHost, patchModel, SettingsApiError, switchToExistingDataDir } from './api';

const fetchMock = vi.fn();
beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal('fetch', fetchMock);
});

describe('settings api', () => {
  it('带 token 请求 /api/v1/settings 下的路径', async () => {
    fetchMock.mockResolvedValue(new Response(JSON.stringify({ version: '1' }), { status: 200 }));
    await getGeneral();
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://127.0.0.1:4321/api/v1/settings/general');
    expect(init.headers.Authorization).toBe(`Bearer ${'t'.repeat(64)}`);
  });
  it('PATCH 发送 JSON 体', async () => {
    fetchMock.mockResolvedValue(new Response('{}', { status: 200 }));
    await patchModel(7, { name: 'x' });
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toMatch(/\/models\/7$/);
    expect(init.method).toBe('PATCH');
    expect(init.headers['Content-Type']).toBe('application/json');
    expect(JSON.parse(init.body)).toEqual({ name: 'x' });
  });
  it('DELETE 删除模型并接受 204 空响应', async () => {
    fetchMock.mockResolvedValue(new Response(null, { status: 204 }));
    await expect(deleteModel(7)).resolves.toBeUndefined();
    const [url, init] = fetchMock.mock.calls[0];
    expect(url).toBe('http://127.0.0.1:4321/api/v1/settings/models/7');
    expect(init.method).toBe('DELETE');
    expect(init.body).toBeUndefined();
  });
  it('DELETE 冲突响应使用服务端 message 文案', async () => {
    fetchMock.mockResolvedValue(new Response(JSON.stringify({ message: '该模型正被 Agent 引用' }), { status: 409 }));
    await expect(deleteModel(7)).rejects.toMatchObject({ status: 409, message: '该模型正被 Agent 引用' });
  });
  it('错误响应转成 SettingsApiError，带服务端文案和字段', async () => {
    fetchMock.mockResolvedValue(new Response(JSON.stringify({ error: '显示名不能为空', field: 'name' }), { status: 400 }));
    await expect(patchModel(1, { name: '' })).rejects.toMatchObject({ status: 400, message: '显示名不能为空', field: 'name' });
  });
  it('非 JSON 错误体给出通用文案', async () => {
    fetchMock.mockResolvedValue(new Response('oops', { status: 502 }));
    const err = await getGeneral().catch((e) => e);
    expect(err).toBeInstanceOf(SettingsApiError);
    expect(err.message).toContain('502');
  });
  it('网络层失败（fetch 抛错）给中文提示，不透出英文 Failed to fetch', async () => {
    fetchMock.mockRejectedValue(new TypeError('Failed to fetch'));
    await expect(getGeneral()).rejects.toThrow('连接本地服务失败，请稍后重试');
  });
  it('图床读取、保存和测试上传使用独立接口及请求方法', async () => {
    const view = { enabled: true, endpoint: 'https://images.example/api/1/upload', hasApiKey: true, expiration: 'P1D' };
    // 每次请求都要新的 Response：Body 只能读一次，mockResolvedValue 复用同一个对象会让后续请求失败。
    fetchMock.mockImplementation(async () => new Response(JSON.stringify(view), { status: 200 }));
    await expect(getImageHost()).resolves.toEqual(view);
    expect(fetchMock.mock.calls[0][0]).toBe('http://127.0.0.1:4321/api/v1/settings/image-host');
    expect(fetchMock.mock.calls[0][1].method).toBe('GET');
    const input = { enabled: true, endpoint: view.endpoint, apiKey: '', expiration: 'P1D' };
    await saveImageHost(input);
    expect(fetchMock.mock.calls[1][1].method).toBe('PUT');
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toEqual(input);
    fetchMock.mockResolvedValue(new Response(JSON.stringify({ ok: true, message: '上传成功' }), { status: 200 }));
    await testImageHost(input);
    expect(fetchMock.mock.calls[2][0]).toBe('http://127.0.0.1:4321/api/v1/settings/image-host/test');
    expect(fetchMock.mock.calls[2][1].method).toBe('POST');
    expect(JSON.parse(fetchMock.mock.calls[2][1].body)).toEqual(input);
  });
  it('applyDataDirChange 调用 Tauri 命令', async () => {
    await applyDataDirChange('/Volumes/X/data');
    expect(invoke).toHaveBeenCalledWith('apply_data_dir_change', { path: '/Volumes/X/data' });
  });
});

// 直接使用已有喵剧数据的目录：只写 location.json（set_data_dir），再重启 sidecar，不迁移
describe('switchToExistingDataDir', () => {
  it('先 set_data_dir 再重启 sidecar；重启失败交给失败页，不在这里抛', async () => {
    const inv = vi.mocked(invoke);
    inv.mockReset();
    inv.mockResolvedValue(undefined);
    restartSidecar.mockReset();
    restartSidecar.mockRejectedValue('本地服务启动失败：x');
    await switchToExistingDataDir('/Volumes/X/MiaojuData');
    expect(inv).toHaveBeenCalledWith('set_data_dir', { path: '/Volumes/X/MiaojuData' });
    expect(restartSidecar).toHaveBeenCalledTimes(1);
  });
  it('set_data_dir 被拒绝时抛出原因，不重启', async () => {
    const inv = vi.mocked(invoke);
    inv.mockReset();
    inv.mockRejectedValue('所选目录里没有有效的喵剧数据库（data.db）');
    restartSidecar.mockReset();
    await expect(switchToExistingDataDir('/x/MiaojuData')).rejects.toThrow('data.db');
    expect(restartSidecar).not.toHaveBeenCalled();
  });
});
