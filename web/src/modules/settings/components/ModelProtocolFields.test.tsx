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
  it('视频类型能选择 Agnes 三模式协议与文生视频兼容协议', () => {
    const values = protocolOptions('video', []).map((option) => option.value);
    expect(values).toEqual(['agnes-video-text', 'agnes-video-keyframe', 'agnes-video-reference']);
    expect(VIDEO_PROTOCOL_PRESETS.map((preset) => preset.value)).toEqual(values);
  });

  it('其它类型不出现视频预设', () => {
    const values = protocolOptions('image', [model()]).map((option) => option.value);
    expect(values).toEqual(['openai', 7]);
  });

  it('视频模板带动态模式、字符串秒数和轮询，由执行层筛选媒体字段', () => {
    const built = videoProtocolPreset('agnes-video-text')?.build('agnes-video-2.5-flash');
    expect(built?.basePath).toBe('/v1/videos');
    expect(built?.requestTemplate).toMatchObject({
      model: 'agnes-video-2.5-flash', mode: '{{mode}}', n: 1,
      seconds: { $if: 'duration', $then: '{{duration}}', $else: '5' },
    });
    expect(built?.requestTemplate).toHaveProperty('images', '{{images}}');
    expect(built?.pollingTemplate).toMatchObject({ method: 'GET', taskIdField: 'video_id', statusField: 'status' });
    expect(String(built?.pollingTemplate?.path)).toBe('/agnesapi?video_id={{task_id}}&model_name=agnes-video-2.5-flash');
    expect(built?.uiSchema).toHaveProperty(['duration']);
  });

  it('keyframe 模板提供首尾帧与媒体候选映射', () => {
    const built = videoProtocolPreset('agnes-video-keyframe')?.build('agnes-video-2.5');
    expect(built?.requestTemplate).toMatchObject({ model: 'agnes-video-2.5', mode: '{{mode}}', first_frame: '{{images[0]}}', last_frame: '{{images[1]}}' });
    expect(String(built?.pollingTemplate?.path)).toContain('model_name=agnes-video-2.5');
  });

  it('reference 模板同时提供图片、视频、音频候选映射', () => {
    const built = videoProtocolPreset('agnes-video-reference')?.build('agnes-video-2.5');
    expect(built?.requestTemplate).toMatchObject({ model: 'agnes-video-2.5', mode: '{{mode}}', images: '{{images}}', videos: '{{videos}}', audios: '{{audios}}' });
    expect(String(built?.pollingTemplate?.path)).toContain('model_name=agnes-video-2.5');
  });

  it('轮询路径中的上游模型 ID 不得注入额外查询字段或片段', () => {
    const wireId = 'vendor/model?source=test&model_name=other#fragment';
    const built = videoProtocolPreset('agnes-video-reference')?.build(wireId);
    const query = new URL(String(built?.pollingTemplate?.path).replace('{{task_id}}', 'local-task'), 'https://mock.example');
    expect(query.searchParams.get('model_name')).toBe(wireId);
    expect(query.searchParams.getAll('model_name')).toHaveLength(1);
    expect(query.hash).toBe('');
    expect(built?.requestTemplate?.model).toBe(wireId);
  });

  it('非预设值返回 undefined', () => {
    expect(videoProtocolPreset('openai')).toBeUndefined();
    expect(videoProtocolPreset(undefined)).toBeUndefined();
    expect(videoProtocolPreset(12)).toBeUndefined();
  });
});
