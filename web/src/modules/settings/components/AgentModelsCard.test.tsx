// @vitest-environment jsdom
import '../testing/domSetup';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { App as AntApp } from 'antd';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { AgentModelsView, ModelView } from '../api';

const mocks = vi.hoisted(() => ({ get: vi.fn(), update: vi.fn() }));
vi.mock('../api', async (orig) => ({
  ...(await orig<typeof import('../api')>()),
  getAgentModels: () => mocks.get(),
  updateAgentModels: (input: unknown) => mocks.update(input),
}));
import { AgentModelsCard } from './AgentModelsCard';

const model = (over: Partial<ModelView> = {}): ModelView => ({
  id: 1, modelId: 'local-chat', upstreamModelId: 'vendor/chat', name: '自有文本模型', type: 'text',
  enabled: true, hidden: false, sortOrder: 1, basePath: '/v1/chat/completions', imageInputFormat: 'none', imageRequestMode: 'json', requestTemplate: {},
  pollingTemplate: null, uiSchema: null, genControl: null, modifiedFields: [], references: [],
  upstream: { configured: false, baseUrl: '', apiKeyMasked: '' }, ...over,
});
const initial: AgentModelsView = { roles: [
  { role: 'planner', modelId: 'local-chat', temperature: 0.3, maxOutputTokens: 1024 },
  { role: 'utility', modelId: null },
] };

function renderCard(models = [model()]) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const result = render(<QueryClientProvider client={qc}><AntApp><AgentModelsCard models={models} /></AntApp></QueryClientProvider>);
  return { ...result, qc };
}
async function loaded() {
  await waitFor(() => expect((screen.getByLabelText('画布 Agent 主模型温度') as HTMLInputElement).value).toBe('0.3'));
}
async function choose(label: string, option: string) {
  fireEvent.mouseDown(screen.getByRole('combobox', { name: label }));
  fireEvent.click(await screen.findByText(option, { selector: '.ant-select-item-option-content' }));
}
beforeEach(() => {
  mocks.get.mockReset().mockResolvedValue(initial);
  mocks.update.mockReset().mockImplementation(async () => initial);
});

describe('AgentModelsCard', () => {
  it('读取五个角色，只列出已启用的文本模型并提交本地 modelId', async () => {
    mocks.update.mockResolvedValue({ roles: [...initial.roles, { role: 'utility', modelId: 'local-chat', temperature: 0.8, maxOutputTokens: 2048 }] });
    renderCard([model(), model({ id: 2, modelId: 'image', type: 'image', name: '图片模型' }), model({ id: 3, modelId: 'disabled', enabled: false, name: '停用模型' })]);
    await loaded();
    expect(screen.getAllByRole('combobox')).toHaveLength(5);
    fireEvent.mouseDown(screen.getByRole('combobox', { name: '轻量工具 Agent模型' }));
    expect(screen.queryByText('图片模型 · image', { selector: '.ant-select-item-option-content' })).toBeNull();
    expect(screen.queryByText('停用模型 · disabled', { selector: '.ant-select-item-option-content' })).toBeNull();
    fireEvent.click(await screen.findByText('自有文本模型 · local-chat', { selector: '.ant-select-item-option-content' }));
    fireEvent.change(screen.getByLabelText('轻量工具 Agent温度'), { target: { value: '0.8' } });
    fireEvent.change(screen.getByLabelText('轻量工具 Agent最大输出 token'), { target: { value: '2048' } });
    fireEvent.click(screen.getAllByRole('button', { name: '保 存' })[4]);
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith({ roles: [{ role: 'utility', modelId: 'local-chat', temperature: 0.8, maxOutputTokens: 2048 }] }));
  });

  it('清空角色绑定发送 null 并隐藏参数；重新绑定时服务端沿用保存的参数', async () => {
    mocks.update
      .mockResolvedValueOnce({ roles: [{ role: 'planner', modelId: null, temperature: null, maxOutputTokens: null }, initial.roles[1]] })
      .mockResolvedValueOnce(initial);
    renderCard();
    await loaded();
    expect(screen.getByText(/参数按角色保存，清空绑定后暂不显示，重新绑定该角色会沿用上次设置/)).toBeTruthy();
    await choose('画布 Agent 主模型模型', '未配置');
    fireEvent.change(screen.getByLabelText('画布 Agent 主模型温度'), { target: { value: '' } });
    fireEvent.change(screen.getByLabelText('画布 Agent 主模型最大输出 token'), { target: { value: '' } });
    fireEvent.click(screen.getAllByRole('button', { name: '保 存' })[0]);
    await waitFor(() => expect(mocks.update).toHaveBeenNthCalledWith(1, { roles: [{ role: 'planner', modelId: null }] }));
    await waitFor(() => expect((screen.getByLabelText('画布 Agent 主模型温度') as HTMLInputElement).value).toBe(''));
    await choose('画布 Agent 主模型模型', '自有文本模型 · local-chat');
    fireEvent.click(screen.getAllByRole('button', { name: '保 存' })[0]);
    await waitFor(() => expect(mocks.update).toHaveBeenNthCalledWith(2, { roles: [{ role: 'planner', modelId: 'local-chat' }] }));
    await waitFor(() => expect((screen.getByLabelText('画布 Agent 主模型温度') as HTMLInputElement).value).toBe('0.3'));
  });

  it('保存一个角色不会覆盖其他角色未保存的草稿，并刷新模型引用缓存', async () => {
    mocks.update.mockResolvedValue({ roles: [{ ...initial.roles[0], temperature: 0.6 }, initial.roles[1]] });
    const { qc } = renderCard();
    const invalidate = vi.spyOn(qc, 'invalidateQueries');
    await loaded();
    fireEvent.change(screen.getByLabelText('轻量工具 Agent温度'), { target: { value: '0.9' } });
    fireEvent.change(screen.getByLabelText('画布 Agent 主模型温度'), { target: { value: '0.6' } });
    fireEvent.click(screen.getAllByRole('button', { name: '保 存' })[0]);
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith({ roles: [{ role: 'planner', modelId: 'local-chat', temperature: 0.6 }] }));
    await waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: ['settings-models'] }));
    expect((screen.getByLabelText('轻量工具 Agent温度') as HTMLInputElement).value).toBe('0.9');
  });

  it('加载失败不允许覆盖服务端配置，并显示错误', async () => {
    mocks.get.mockRejectedValue(new Error('roles unavailable'));
    renderCard();
    expect(await screen.findByText(/读取 Agent 配置失败/)).toBeTruthy();
    expect((screen.getAllByRole('button', { name: '保 存' })[0] as HTMLButtonElement).disabled).toBe(true);
    expect(mocks.update).not.toHaveBeenCalled();
  });
});
