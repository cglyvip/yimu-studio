// @vitest-environment jsdom
import '../testing/domSetup';
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { App as AntApp } from 'antd';
import { ManualModelDrawer } from './ManualModelDrawer';

function renderDrawer(onCreate = vi.fn()) {
  render(<AntApp><ManualModelDrawer initialType="video" connections={[]} models={[]} saving={false}
    onCreate={onCreate} onClose={() => {}} /></AntApp>);
  return onCreate;
}

describe('新增自定义模型', () => {
  it('视频类型能选到内置的 Agnes 视频协议，并按填写的上游 Model ID 生成模板', async () => {
    const onCreate = renderDrawer();
    fireEvent.mouseDown(screen.getByRole('combobox', { name: '接口协议' }));
    const text = await screen.findByText('Agnes Video · 文生视频（官方异步接口）');
    fireEvent.click(text);
    fireEvent.change(screen.getByLabelText('显示名称'), { target: { value: 'Agnes 视频' } });
    fireEvent.change(screen.getByLabelText('上游 Model ID'), { target: { value: 'agnes-video-2.5-flash' } });
    fireEvent.click(screen.getByRole('button', { name: /创\s*建\s*模\s*型/ }));

    await waitFor(() => expect(onCreate).toHaveBeenCalledTimes(1));
    const input = onCreate.mock.calls[0][0];
    expect(input).toMatchObject({ type: 'video', upstreamModelId: 'agnes-video-2.5-flash', basePath: '/v1/videos' });
    expect(input.requestTemplate).toMatchObject({ model: 'agnes-video-2.5-flash', mode: '{{mode}}', first_frame: '{{images[0]}}', videos: '{{videos}}' });
    expect(String(input.pollingTemplate.path)).toContain('model_name=agnes-video-2.5-flash');
  });

  it.each(['s3-pro-free', 's2.1-pro-free'])('音频模型可手动添加 Fish Audio 的 %s，不把模型写进请求体', async (id) => {
    const onCreate = vi.fn();
    render(<AntApp><ManualModelDrawer initialType="audio" initialConnectionId="fish-fixture"
      connections={[{ id: 'fish-fixture', name: 'Fish Audio', baseURL: 'https://api.fish.audio', catalogPath: '/v1/models', apiKeyMasked: '••••' }]}
      models={[]} saving={false} onCreate={onCreate} onClose={() => {}} /></AntApp>);
    fireEvent.mouseDown(screen.getByRole('combobox', { name: '接口协议' }));
    fireEvent.click(await screen.findByText('Fish Audio · 免费语音合成'));
    fireEvent.mouseDown(screen.getByRole('combobox', { name: '上游 Model ID' }));
    fireEvent.click(await screen.findByText(id, { selector: '.ant-select-item-option-content' }));
    fireEvent.change(screen.getByLabelText('显示名称'), { target: { value: `Fish ${id}` } });
    fireEvent.change(screen.getByLabelText('Fish Audio 音色 ID'), { target: { value: 'fixture-voice' } });
    fireEvent.click(screen.getByRole('button', { name: /创\s*建\s*模\s*型/ }));
    await waitFor(() => expect(onCreate).toHaveBeenCalledWith({
      name: `Fish ${id}`, type: 'audio', upstreamModelId: id, connectionId: 'fish-fixture', basePath: '/v1/tts',
      requestTemplate: { $protocol: 'fish-audio-tts', text: '{{prompt}}', format: 'mp3', reference_id: 'fixture-voice' },
    }));
  });

  it('视频类型下能选首尾帧 keyframe 模式', async () => {
    renderDrawer();
    fireEvent.mouseDown(screen.getByRole('combobox', { name: '接口协议' }));
    expect(await screen.findByText('Agnes Video · 首尾帧控制（keyframe 模式）')).toBeTruthy();
  });

  it('视频类型下也能选图片参考模式', async () => {
    renderDrawer();
    fireEvent.mouseDown(screen.getByRole('combobox', { name: '接口协议' }));
    expect(await screen.findByText('Agnes Video · 多模态参考（reference 模式）')).toBeTruthy();
  });
});
