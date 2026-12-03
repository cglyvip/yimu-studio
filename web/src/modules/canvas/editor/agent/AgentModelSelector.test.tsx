import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { ModelView } from '@/modules/settings/api';
import { AgentModelSelector } from './AgentModelSelector';

const model = (over: Partial<ModelView> = {}): ModelView => ({
  id: 1, modelId: 'text-a', upstreamModelId: 'vendor/a', type: 'text', name: '文本模型A', enabled: true, hidden: false, sortOrder: 1,
  basePath: '/v1/chat/completions', imageInputFormat: 'none', imageRequestMode: 'json', requestTemplate: {}, pollingTemplate: null,
  uiSchema: null, genControl: null, modifiedFields: [], references: [], upstream: { configured: false, baseUrl: '', apiKeyMasked: '' }, ...over,
});

describe('AgentModelSelector', () => {
  it('仅列已启用的文本模型并选择主模型', () => {
    const onSelect = vi.fn();
    render(<AgentModelSelector models={[model(), model({ id: 2, type: 'image', modelId: 'image-a', name: '图片模型' }), model({ id: 3, enabled: false, modelId: 'off', name: '停用文本' })]} selectedModelId={null} loading={false} saving={false} error={null} onSelect={onSelect} onRetry={() => {}} />);
    fireEvent.click(screen.getByRole('button', { name: 'Agent 主模型' }));
    fireEvent.click(screen.getByRole('button', { name: '文本模型A' }));
    expect(onSelect).toHaveBeenCalledWith('text-a');
    expect(screen.queryByRole('button', { name: '图片模型' })).toBeNull();
    expect(screen.queryByRole('button', { name: '停用文本' })).toBeNull();
  });

  it('没有可用文本模型时显示去模型中心配置的提示', () => {
    render(<AgentModelSelector models={[model({ enabled: false })]} selectedModelId={null} loading={false} saving={false} error={null} onSelect={() => {}} onRetry={() => {}} />);
    fireEvent.click(screen.getByRole('button', { name: 'Agent 主模型' }));
    expect(screen.getByText(/请先到「设置 → 模型中心」添加并启用一个文本模型/)).toBeTruthy();
  });
});
