// @vitest-environment jsdom
import '../testing/domSetup';
import { describe, expect, it } from 'vitest';
import type { ModelView } from '../api';
import { protocolOptions, VIDEO_PROTOCOL_PRESETS, videoProtocolPreset } from './ModelProtocolFields';

const model = (over: Partial<ModelView> = {}): ModelView => ({
  id: 7, modelId: 'local-image', upstreamModelId: 'vendor/image', name: '自建图像模型', type: 'image',
  enabled: true, hidden: false, sortOrder: 1, basePath: '/v1/images/generations', imageInputFormat: 'none', imageRequestMode: 'json', requestTemplate: {},
  pollingTemplate: null, uiSchema: null, genControl: null, modifiedFields: [], references: [],
  upstream: { configured: false, baseUrl: '', apiKeyMasked: '' }, ...over,
});

describe('视频协议预设', () => {
  it('视频类型能选到两个 Agnes 协议', () => {
    const values = protocolOptions('video', []).map((option) => option.value);
    expect(values).toEqual(['agnes-video-text', 'agnes-video-reference']);
    expect(VIDEO_PROTOCOL_PRESETS.map((preset) => preset.value)).toEqual(values);
  });

  it('其它类型不出现视频预设', () => {
    const values = protocolOptions('image', [model()]).map((option) => option.value);
    expect(values).toEqual(['openai', 7]);
  });

  it('文生视频模板带 model、秒数和轮询，且不塞图片字段', () => {
    const built = videoProtocolPreset('agnes-video-text')?.build('agnes-video-2.5-flash');
    expect(built?.basePath).toBe('/v1/videos');
    expect(built?.requestTemplate).toMatchObject({ model: 'agnes-video-2.5-flash', mode: 'text', n: 1 });
    expect(built?.requestTemplate).not.toHaveProperty('images');
    expect(built?.pollingTemplate).toMatchObject({ method: 'GET', taskIdField: 'video_id', statusField: 'status' });
    expect(String(built?.pollingTemplate?.path)).toBe('/agnesapi?video_id={{task_id}}&model_name=agnes-video-2.5-flash');
    expect(built?.uiSchema).toHaveProperty(['duration']);
  });

  it('图片参考模板用 reference 模式并带上图片数组', () => {
    const built = videoProtocolPreset('agnes-video-reference')?.build('agnes-video-2.5');
    expect(built?.requestTemplate).toMatchObject({ model: 'agnes-video-2.5', mode: 'reference', images: '{{images}}' });
    expect(String(built?.pollingTemplate?.path)).toContain('model_name=agnes-video-2.5');
  });

  it('非预设值返回 undefined', () => {
    expect(videoProtocolPreset('openai')).toBeUndefined();
    expect(videoProtocolPreset(undefined)).toBeUndefined();
    expect(videoProtocolPreset(12)).toBeUndefined();
  });
});
