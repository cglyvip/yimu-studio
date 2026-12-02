// @vitest-environment jsdom
import '../testing/domSetup';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { App as AntApp } from 'antd';
import type { AgnesRegion, ConnectionView } from '../api';

const mocks = vi.hoisted(() => ({ save: vi.fn() }));
vi.mock('../api', async (original) => ({
  ...(await original<typeof import('../api')>()),
  saveAgnesConnection: (input: unknown) => mocks.save(input),
}));

import { AgnesConnectionDrawer } from './AgnesConnectionDrawer';

function connection(region: AgnesRegion, confirmed = true): ConnectionView {
  return {
    id: `mock-${region}`, name: `Mock Agnes ${region}`, preset: `agnes-${region}`,
    baseURL: '', catalogPath: '/v1/models', apiKeyMasked: `mock-••••-${region}`,
    freeTrialConfirmed: confirmed,
  };
}

function renderDrawer(connections = [connection('cn')]) {
  const onSaved = vi.fn();
  const onClose = vi.fn();
  render(<AntApp><AgnesConnectionDrawer initialRegion="cn" connections={connections}
    onSaved={onSaved} onClose={onClose} /></AntApp>);
  return { onSaved, onClose };
}

const checkbox = () => screen.getByRole('checkbox') as HTMLInputElement;
const save = () => fireEvent.click(screen.getByRole('button', { name: '保存 Agnes 配置' }));
async function select(label: string, option: string) {
  fireEvent.mouseDown(screen.getByRole('combobox', { name: label }));
  fireEvent.click(await screen.findByText(option, { selector: '.ant-select-item-option-content' }));
}

beforeEach(() => {
  mocks.save.mockReset();
  mocks.save.mockResolvedValue(connection('cn'));
});
afterEach(cleanup);

describe('AgnesConnectionDrawer 免费资格确认', () => {
  it.each([true, false])('保留现有 Key 保存时显式发送已有确认值 %s', async (confirmed) => {
    const { onSaved, onClose } = renderDrawer([connection('cn', confirmed)]);
    expect(checkbox().checked).toBe(confirmed);
    save();
    await waitFor(() => expect(mocks.save).toHaveBeenCalledWith({ region: 'cn', freeTrialConfirmed: confirmed }));
    await waitFor(() => expect(onSaved).toHaveBeenCalledWith(connection('cn')));
    expect(onClose).toHaveBeenCalledOnce();
  });

  it('可显式撤销已保存资格', async () => {
    renderDrawer();
    fireEvent.click(checkbox());
    save();
    await waitFor(() => expect(mocks.save).toHaveBeenCalledWith({ region: 'cn', freeTrialConfirmed: false }));
  });

  it.each([
    ['追加 Key', false], ['替换全部 Key', true],
  ] as const)('%s 不沿用旧确认，未重新勾选时显式保存 false', async (option, replaceKeys) => {
    renderDrawer();
    await select('Agnes Key 更新方式', option);
    expect(checkbox().checked).toBe(false);
    fireEvent.change(screen.getByRole('textbox', { name: 'Agnes API Key' }), { target: { value: 'mock-new-key' } });
    save();
    await waitFor(() => expect(mocks.save).toHaveBeenCalledWith({
      region: 'cn', apiKeys: ['mock-new-key'], replaceKeys, freeTrialConfirmed: false,
    }));
  });

  it.each([
    ['追加 Key', false], ['替换全部 Key', true],
  ] as const)('%s 只对最终输入的 Key 重新确认', async (option, replaceKeys) => {
    renderDrawer();
    await select('Agnes Key 更新方式', option);
    const input = screen.getByRole('textbox', { name: 'Agnes API Key' });
    fireEvent.change(input, { target: { value: 'mock-first-key' } });
    fireEvent.click(checkbox());
    expect(checkbox().checked).toBe(true);
    fireEvent.change(input, { target: { value: 'mock-final-key\nmock-final-key\n mock-other-key ' } });
    expect(checkbox().checked).toBe(false);
    fireEvent.click(checkbox());
    save();
    await waitFor(() => expect(mocks.save).toHaveBeenCalledWith({
      region: 'cn', apiKeys: ['mock-final-key', 'mock-other-key'], replaceKeys, freeTrialConfirmed: true,
    }));
  });

  it('地区隔离：切换清除未保存确认，使用目标地区已有确认和 Key', async () => {
    renderDrawer([connection('cn'), connection('international', false)]);
    expect(checkbox().checked).toBe(true);
    await select('Agnes 地区', '国际站');
    expect(checkbox().checked).toBe(false);
    expect(screen.getByText(/mock-••••-international/)).toBeTruthy();
    fireEvent.click(checkbox());
    await select('Agnes 地区', '中国站');
    expect(checkbox().checked).toBe(true);
    await select('Agnes 地区', '国际站');
    expect(checkbox().checked).toBe(false);
    save();
    await waitFor(() => expect(mocks.save).toHaveBeenCalledWith({ region: 'international', freeTrialConfirmed: false }));
  });

  it('新地区不沿用其他地区 Key 或确认，切换还会清除待保存 Key', async () => {
    renderDrawer();
    await select('Agnes Key 更新方式', '追加 Key');
    fireEvent.change(screen.getByRole('textbox', { name: 'Agnes API Key' }), { target: { value: 'mock-cn-draft' } });
    fireEvent.click(checkbox());
    await select('Agnes 地区', '国际站');
    expect(checkbox().checked).toBe(false);
    const input = screen.getByRole('textbox', { name: 'Agnes API Key' }) as HTMLTextAreaElement;
    expect(input.value).toBe('');
    expect(screen.queryByText(/mock-••••-cn/)).toBeNull();
    save();
    expect(await screen.findByText('请至少填写一个 API Key')).toBeTruthy();
    expect(mocks.save).not.toHaveBeenCalled();
    fireEvent.change(input, { target: { value: 'mock-international-key' } });
    save();
    await waitFor(() => expect(mocks.save).toHaveBeenCalledWith({
      region: 'international', apiKeys: ['mock-international-key'], replaceKeys: false, freeTrialConfirmed: false,
    }));
  });

  it('保存期间禁止修改确认与地区，完成后恢复可编辑', async () => {
    let resolveSave!: (saved: ConnectionView) => void;
    mocks.save.mockImplementation(() => new Promise<ConnectionView>((resolve) => { resolveSave = resolve; }));
    renderDrawer();
    save();
    await waitFor(() => expect(mocks.save).toHaveBeenCalledOnce());
    expect(checkbox().disabled).toBe(true);
    expect((screen.getByRole('combobox', { name: 'Agnes 地区' }) as HTMLInputElement).disabled).toBe(true);
    expect(checkbox().checked).toBe(true);
    await act(async () => { resolveSave(connection('cn')); });
    await waitFor(() => expect(checkbox().disabled).toBe(false));
  });
});
