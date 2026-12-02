import { describe, expect, it } from 'vitest';
import type { ModelView } from '../api';
import { filterModels, formToPatch, modelToForm, TYPE_OPTIONS, validateUpstream } from './modelForm';

const base: ModelView = {
  id: 1, type: 'image', name: 'GPT Image 2', modelId: 'gpt-image-2', enabled: true, hidden: false, sortOrder: 1,
  basePath: '/v1/images', imageInputFormat: 'url', imageRequestMode: 'json', requestTemplate: {}, pollingTemplate: null,
  uiSchema: { ratio: { label: '比例', default: '1:1', options: [{ value: '1:1' }, { value: '16:9' }] } },
  genControl: { concurrency: 3, modules: { canvas: { maxRetries: 1, retryIntervalSec: 5 }, drama: { maxRetries: 9 } } },
  modifiedFields: [], references: [],
  upstream: { configured: false, baseUrl: '', apiKeyMasked: '' },
};

describe('modelForm', () => {
  it('类型筛选不含「全部」，第一项是图片', () => {
    expect(TYPE_OPTIONS.map((o) => o.label)).toEqual(['图片', '视频', '音频', '文本']);
  });

  it('modelToForm 读出可改字段，缺省值补 0', () => {
    const v = modelToForm({ ...base, genControl: null });
    expect(v).toMatchObject({ name: 'GPT Image 2', concurrency: 0, canvasMaxRetries: 0, canvasRetryIntervalSec: 0, uiDefaults: { ratio: '1:1' } });
  });
  it('未改动时补丁为空', () => {
    expect(formToPatch(base, modelToForm(base))).toEqual({});
  });
  it('只包含改动的字段，不出现 drama 模块与技术字段', () => {
    const v = { ...modelToForm(base), name: ' 新名 ', concurrency: 2, uiDefaults: { ratio: '16:9' } };
    const p = formToPatch(base, v);
    expect(p).toEqual({ name: '新名', concurrency: 2, uiSchemaDefaults: { ratio: '16:9' } });
  });
  it('清空的数字框（null）视为未改动，不进补丁', () => {
    const v = { ...modelToForm(base), sortOrder: null, concurrency: null, canvasMaxRetries: null, canvasRetryIntervalSec: null } as unknown as ReturnType<typeof modelToForm>;
    expect(formToPatch(base, v)).toEqual({});
  });
  it('filterModels 按类型、名称、本地或上游 modelId 筛选', () => {
    const list: ModelView[] = [base, { ...base, id: 2, type: 'video', name: '转高清', modelId: 'task-up', upstreamModelId: 'vendor/upscale' }];
    expect(filterModels(list, 'video', '').map((m) => m.id)).toEqual([2]);
    expect(filterModels(list, 'all', 'TASK').map((m) => m.id)).toEqual([2]);
    expect(filterModels(list, 'video', 'VENDOR').map((m) => m.id)).toEqual([2]);
  });

  it('绑定、换绑及切回全局只发送改动的连接字段', () => {
    const bound = { ...base, connectionId: 'account-a' };
    const form = modelToForm(bound);
    expect(form).toMatchObject({ upstreamMode: 'connection', connectionId: 'account-a' });
    expect(formToPatch(bound, form)).toEqual({});
    expect(formToPatch(bound, { ...form, connectionId: 'account-b' })).toEqual({ connectionId: 'account-b' });
    expect(formToPatch(bound, { ...form, upstreamMode: 'global' })).toEqual({ connectionId: null });
    expect(formToPatch(base, form)).toEqual({ connectionId: 'account-a' });
  });

  it('从绑定切换到独立上游时同时解除绑定', () => {
    const bound = { ...base, connectionId: 'account-a' };
    const form = modelToForm(bound);
    expect(formToPatch(bound, {
      ...form, upstreamMode: 'custom', upstreamBaseUrl: 'https://u.example.com', upstreamApiKey: 'fixture-only',
    })).toEqual({ connectionId: null, upstream: { baseUrl: 'https://u.example.com', apiKey: 'fixture-only' } });
  });

  it('自定义模型改上游 ID 与协议时保留本地 ID，参数定义覆盖旧默认值', () => {
    const custom: ModelView = { ...base, source: 'user', upstreamModelId: 'vendor/old' };
    const form = modelToForm(custom);
    expect(formToPatch(custom, form)).toEqual({});
    expect(formToPatch(custom, {
      ...form, upstreamModelId: ' vendor/new ', basePath: '/v1/new-images',
      requestTemplate: '{"model":"vendor/new"}', pollingTemplate: 'null', uiSchema: 'null', uiDefaults: { ratio: '16:9' },
    })).toEqual({ upstreamModelId: 'vendor/new', basePath: '/v1/new-images', requestTemplate: { model: 'vendor/new' }, uiSchema: null });
  });

  it('旧 preset 标记不再锁定连接、上游 Model ID 与接口协议', () => {
    const legacy: ModelView = { ...base, source: 'builtin', preset: 'agnes-cn', connectionId: 'legacy', upstreamModelId: 'vendor/old' };
    const form = modelToForm(legacy);
    expect(formToPatch(legacy, {
      ...form, connectionId: 'my-account', upstreamModelId: 'vendor/new', basePath: '/v1/custom',
    })).toEqual({ connectionId: 'my-account', upstreamModelId: 'vendor/new', basePath: '/v1/custom' });
  });

  describe('独立上游', () => {
    const configured: ModelView = { ...base, upstream: { configured: true, baseUrl: 'https://u.example.com', apiKeyMasked: '••••abcd' } };
    it('未改动时不带 upstream', () => {
      expect(formToPatch(configured, modelToForm(configured))).toEqual({});
      expect(formToPatch(base, modelToForm(base))).toEqual({});
    });
    it('未配置过且只填地址：校验拦下', () => {
      const v = { ...modelToForm(base), upstreamMode: 'custom' as const, upstreamBaseUrl: 'https://u.example.com' };
      expect(validateUpstream(base, v)).toContain('都必须填写');
    });
    it('已有 Key 时只改地址：通过校验，补丁不含 apiKey', () => {
      const v = { ...modelToForm(configured), upstreamBaseUrl: 'https://new.example.com' };
      expect(validateUpstream(configured, v)).toBeNull();
      const p = formToPatch(configured, v);
      expect(p.upstream).toEqual({ baseUrl: 'https://new.example.com' });
      expect(p.upstream).not.toHaveProperty('apiKey');
    });
    it('切回使用全局发 null', () => {
      expect(formToPatch(configured, { ...modelToForm(configured), upstreamMode: 'global' })).toEqual({ upstream: null });
    });
    it('新配置：地址和 Key 都带上', () => {
      const v = { ...modelToForm(base), upstreamMode: 'custom' as const, upstreamBaseUrl: ' https://u.example.com ', upstreamApiKey: ' sk-1 ' };
      expect(formToPatch(base, v).upstream).toEqual({ baseUrl: 'https://u.example.com', apiKey: 'sk-1' });
    });
  });
});
