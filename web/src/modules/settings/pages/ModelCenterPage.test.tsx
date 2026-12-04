// @vitest-environment jsdom
import '../testing/domSetup';
import { describe, expect, it, vi, beforeEach } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { App as AntApp, ConfigProvider } from 'antd';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';

const mocks = vi.hoisted(() => ({
  models: [] as any[], connections: [] as any[],
  create: vi.fn(), patch: vi.fn(), deleteModel: vi.fn(), testConn: vi.fn(),
  saveAgnes: vi.fn(), createConnection: vi.fn(), updateConnection: vi.fn(), deleteConnection: vi.fn(), catalog: vi.fn(),
  signupUrl: undefined as string | undefined, open: vi.fn(async (_u: string) => {}),
}));

beforeEach(() => { mocks.connections = []; });

vi.mock('@/shared/openExternal', () => ({ openExternal: (u: string) => mocks.open(u) }));

vi.mock('../api', async (orig) => ({
  ...(await orig<typeof import('../api')>()),
  getGeneral: async () => ({
    agnesPricingUrls: { cn: 'https://cn.example.test/pricing', international: 'https://intl.example.test/pricing' },
    version: '0.1.0', dataDir: '/data', baseDomain: 'http://gw:3000', baseDomainModified: false, apiKeySet: true, apiKeyMasked: 'sk-••••••••WXYZ', signupUrl: mocks.signupUrl,
  }),
  listModels: async () => mocks.models,
  getAgentModels: async () => ({ roles: [] }),
  listConnections: async () => mocks.connections,
  createConnection: (input: unknown) => mocks.createConnection(input),
  updateConnection: (id: string, input: unknown) => mocks.updateConnection(id, input),
  deleteConnection: (id: string) => mocks.deleteConnection(id),
  saveAgnesConnection: (input: unknown) => mocks.saveAgnes(input),
  listConnectionModels: (id: string, selection?: unknown) => selection ? mocks.catalog(id, selection) : mocks.catalog(id),
  createModel: (input: unknown) => mocks.create(input),
  patchModel: (id: number, p: unknown) => mocks.patch(id, p),
  deleteModel: (id: number) => mocks.deleteModel(id),
  testModelConnections: () => mocks.testConn(),
}));

import { SettingsApiError } from '../api';
import { ModelCenterPage } from './ModelCenterPage';

const model = (over: Record<string, unknown> = {}) => ({
  id: 1, type: 'image', name: 'GPT Image 2', modelId: 'gpt-image-2', enabled: true, hidden: false, sortOrder: 1,
  basePath: '/v1/images', imageInputFormat: 'url', imageRequestMode: 'json', requestTemplate: {}, pollingTemplate: null,
  uiSchema: null, genControl: null, modifiedFields: [], references: [],
  upstream: { configured: false, baseUrl: '', apiKeyMasked: '' },
  ...over,
});
const CONFIRM = '切回全局后，将清除该模型已保存的独立地址和 API Key，确定吗？';
const configured = { configured: true, baseUrl: 'https://u.example.com', apiKeyMasked: '••••abcd' };

function renderPage(qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })) {
  return render(
    <QueryClientProvider client={qc}>
      <ConfigProvider theme={{ token: { motion: false } }}>
        <AntApp>
          <ModelCenterPage />
        </AntApp>
      </ConfigProvider>
    </QueryClientProvider>,
  );
}
function editor() {
  return within(screen.getByRole('dialog'));
}
async function openEditor() {
  fireEvent.click(await screen.findByRole('button', { name: /编\s*辑/ }));
  await screen.findByText('上游服务', { selector: 'h5' });
}

describe('ModelCenterPage 独立上游', () => {
  beforeEach(() => {
    mocks.patch.mockReset();
    mocks.patch.mockImplementation(async (_id: number, _p: unknown) => model());
    mocks.models = [model()];
  });

  it('全局上游卡片出现在模型中心顶部', async () => {
    renderPage();
    expect(await screen.findByText(/上游服务（全局）/)).toBeTruthy();
    await waitFor(() => expect(screen.getByText(/sk-••••••••WXYZ/)).toBeTruthy());
  });

  it('配了独立上游的模型列表里有“独立上游”标签', async () => {
    mocks.models = [model({ upstream: configured })];
    renderPage();
    expect(await screen.findByText('独立上游', { selector: '.ant-tag' })).toBeTruthy();
  });

  it('没配的模型没有标签', async () => {
    renderPage();
    await screen.findByText('GPT Image 2');
    expect(screen.queryByText('独立上游', { selector: '.ant-tag' })).toBeNull();
  });

  it('单独配置、原本没有 Key 时只填地址：被拦下，不发请求', async () => {
    renderPage();
    await openEditor();
    fireEvent.click(screen.getByText('单独配置'));
    fireEvent.change(await editor().findByLabelText('上游地址'), { target: { value: 'https://u.example.com' } });
    fireEvent.click(editor().getByRole('button', { name: /保\s*存/ }));
    expect(await screen.findByText('单独配置上游时，地址和 API Key 都必须填写')).toBeTruthy();
    expect(mocks.patch).not.toHaveBeenCalled();
  });

  it('已有 Key 时只改地址：提交成功，补丁里没有 apiKey', async () => {
    mocks.models = [model({ upstream: configured })];
    renderPage();
    await openEditor();
    expect(screen.getByText(/••••abcd/)).toBeTruthy();
    const url = await screen.findByDisplayValue('https://u.example.com');
    fireEvent.change(url, { target: { value: 'https://new.example.com' } });
    fireEvent.click(editor().getByRole('button', { name: /保\s*存/ }));
    await waitFor(() => expect(mocks.patch).toHaveBeenCalledTimes(1));
    const [id, p] = mocks.patch.mock.calls[0];
    expect(id).toBe(1);
    expect(p).toEqual({ upstream: { baseUrl: 'https://new.example.com' } });
    expect(p.upstream).not.toHaveProperty('apiKey');
  });

  it('切回“使用全局”：弹二次确认，确定后发出 upstream: null', async () => {
    mocks.models = [model({ upstream: configured })];
    renderPage();
    await openEditor();
    fireEvent.click(screen.getByText('使用全局'));
    fireEvent.click(editor().getByRole('button', { name: /保\s*存/ }));
    expect((await screen.findAllByText(CONFIRM)).length).toBeGreaterThan(0);
    expect(mocks.patch).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: /确\s*定/ }));
    await waitFor(() => expect(mocks.patch).toHaveBeenCalledTimes(1));
    expect(mocks.patch.mock.calls[0][1]).toEqual({ upstream: null });
  });

  it('二次确认点取消：不保存', async () => {
    mocks.models = [model({ upstream: configured })];
    renderPage();
    await openEditor();
    fireEvent.click(screen.getByText('使用全局'));
    fireEvent.click(editor().getByRole('button', { name: /保\s*存/ }));
    await screen.findAllByText(CONFIRM);
    fireEvent.click(screen.getByRole('button', { name: /取\s*消/ }));
    await waitFor(() => expect(screen.queryByText(/确定吗/)).toBeNull());
    expect(mocks.patch).not.toHaveBeenCalled();
  });

  it('保存成功后 mutation 缓存里没有明文 Key，再次打开 Key 输入框为空', async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderPage(qc);
    await openEditor();
    fireEvent.click(screen.getByText('单独配置'));
    fireEvent.change(await editor().findByLabelText('上游地址'), { target: { value: 'https://u.example.com' } });
    fireEvent.change(screen.getByPlaceholderText('sk-...'), { target: { value: 'sk-secret-plain' } });
    fireEvent.click(editor().getByRole('button', { name: /保\s*存/ }));
    await waitFor(() => expect(mocks.patch).toHaveBeenCalledTimes(1));
    expect(mocks.patch.mock.calls[0][1]).toEqual({ upstream: { baseUrl: 'https://u.example.com', apiKey: 'sk-secret-plain' } });
    await waitFor(() => expect(JSON.stringify(qc.getMutationCache().getAll().map((m) => m.state))).not.toContain('sk-secret-plain'));
    await waitFor(() => expect(screen.queryByText('上游服务', { selector: 'h5' })).toBeNull());
    // 重新打开：Key 输入框为空
    mocks.models = [model()];
    fireEvent.click(await screen.findByRole('button', { name: /编\s*辑/ }));
    await screen.findByText('上游服务', { selector: 'h5' });
    fireEvent.click(screen.getByText('单独配置'));
    const pw = await screen.findByPlaceholderText('sk-...');
    expect((pw as HTMLInputElement).value).toBe('');
  }, 15_000);

  it('点 X 关闭编辑框：已输入的 Key 被清空', async () => {
    renderPage();
    await openEditor();
    fireEvent.click(screen.getByText('单独配置'));
    const pw = (await screen.findByPlaceholderText('sk-...')) as HTMLInputElement;
    fireEvent.change(pw, { target: { value: 'sk-typed' } });
    expect(pw.value).toBe('sk-typed');
    fireEvent.click(screen.getByRole('button', { name: /close/i }));
    await waitFor(() => expect(screen.queryByText('上游服务', { selector: 'h5' })).toBeNull());
    fireEvent.click(await screen.findByRole('button', { name: /编\s*辑/ }));
    await screen.findByText('上游服务', { selector: 'h5' });
    fireEvent.click(screen.getByText('单独配置'));
    expect(((await screen.findByPlaceholderText('sk-...')) as HTMLInputElement).value).toBe('');
  }, 15_000);

  it('全局卡片不再显示旧服务端返回的固定供应商推广链接', async () => {
    mocks.signupUrl = 'https://signup.example.com';
    try {
      renderPage();
      await screen.findByText(/上游服务（全局）/);
      expect(screen.queryByText('https://signup.example.com')).toBeNull();
    } finally {
      mocks.signupUrl = undefined;
    }
  });

  it('地址输入框提示自有 API 服务和独立的请求路径（全局卡片 + 独立上游）', async () => {
    renderPage();
    const hint = '填写你自己的 API 服务根地址，例如 https://example.com；请求路径在模型协议中配置。';
    expect(await screen.findByText(hint)).toBeTruthy();
    await openEditor();
    fireEvent.click(screen.getByText('单独配置'));
    await waitFor(() => expect(screen.getAllByText(hint).length).toBe(2));
  });

  it('Seedance 选单独配置时显示素材提示，其他模型不显示', async () => {
    const tip = /Seedance 已校验素材注册在全局上游账号下/;
    mocks.models = [model({ modelId: 'doubao-seedance-2-0' })];
    const r = renderPage();
    await openEditor();
    expect(screen.queryByText(tip)).toBeNull();
    fireEvent.click(screen.getByText('单独配置'));
    expect(await screen.findByText(tip)).toBeTruthy();
    r.unmount();
    mocks.models = [model()];
    renderPage();
    await openEditor();
    fireEvent.click(screen.getByText('单独配置'));
    await screen.findByPlaceholderText('sk-...');
    expect(screen.queryByText(tip)).toBeNull();
  }, 15_000);

  it('后端 400 的 Key 格式错误显示在 Key 框下，地址错误显示在地址框下', async () => {
    mocks.models = [model({ upstream: configured })];
    mocks.patch.mockRejectedValueOnce(new SettingsApiError(400, 'KEY_FORMAT_BAD', 'upstream.apiKey'));
    renderPage();
    await openEditor();
    fireEvent.change(screen.getByPlaceholderText('留空则保留已保存的 Key'), { target: { value: 'sk-abc' } });
    fireEvent.click(editor().getByRole('button', { name: /保\s*存/ }));
    const el = await screen.findByText('KEY_FORMAT_BAD', { selector: '.ant-form-item-explain-error' });
    expect(el.closest('.ant-form-item')?.querySelector('input[type=password]')).toBeTruthy();
  });
});

describe('ModelCenterPage 新增自定义模型', () => {
  beforeEach(() => {
    mocks.create.mockReset();
    mocks.models = [model()];
  });

  async function openCreateForm() {
    await screen.findByText('GPT Image 2');
    fireEvent.click(screen.getByRole('button', { name: /新增模型/ }));
    await screen.findByText('新增自定义模型');
  }

  async function selectTemplate() {
    fireEvent.mouseDown(screen.getByRole('combobox', { name: '接口协议' }));
    fireEvent.click(await screen.findByText('GPT Image 2 · gpt-image-2'));
  }

  it('模板、名称和 Model ID 必填，重复 Model ID 也不会发送创建请求', async () => {
    renderPage();
    await openCreateForm();
    fireEvent.click(screen.getByRole('button', { name: /创建模型/ }));
    expect(await screen.findByText('请选择兼容的接口协议或模板')).toBeTruthy();
    expect(await screen.findByText('请输入显示名称')).toBeTruthy();
    expect(await screen.findByText('请输入上游 Model ID')).toBeTruthy();
    expect(mocks.create).not.toHaveBeenCalled();

    await selectTemplate();
    fireEvent.change(screen.getByPlaceholderText('例如 我的图像模型'), { target: { value: '我的图像模型' } });
    fireEvent.change(screen.getByPlaceholderText('填写准确的上游模型名'), { target: { value: ' gpt-image-2 ' } });
    fireEvent.change(screen.getByLabelText('本地 Model ID'), { target: { value: 'gpt-image-2' } });
    fireEvent.click(screen.getByRole('button', { name: /创建模型/ }));
    expect(await screen.findByText('此本地 Model ID 已存在')).toBeTruthy();
    expect(mocks.create).not.toHaveBeenCalled();
  });

  it('成功创建时提交清理后的参数，将返回记录加入缓存和列表并打开编辑', async () => {
    const created = model({ id: 9, name: '我的图像模型', modelId: 'my-image-model', source: 'user', modifiedFields: ['name'] });
    mocks.create.mockResolvedValue(created);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    // 暂停失效后的重新拉取，确保新增记录来自创建响应写入缓存，而不是列表刷新。
    const invalidate = vi.spyOn(qc, 'invalidateQueries').mockResolvedValue();
    renderPage(qc);
    await openCreateForm();
    await selectTemplate();
    fireEvent.change(screen.getByPlaceholderText('例如 我的图像模型'), { target: { value: ' 我的图像模型 ' } });
    fireEvent.change(screen.getByPlaceholderText('填写准确的上游模型名'), { target: { value: ' my-image-model ' } });
    fireEvent.click(screen.getByRole('button', { name: /创建模型/ }));

    expect(await screen.findByText('编辑：我的图像模型')).toBeTruthy();
    expect(mocks.create).toHaveBeenCalledTimes(1);
    expect(mocks.create).toHaveBeenCalledWith({ templateId: 1, name: '我的图像模型', type: 'image', upstreamModelId: 'my-image-model' });
    expect(qc.getQueryData(['settings-models'])).toEqual([model(), created]);
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['settings-models'] });
    const row = screen.getByText('my-image-model').closest('tr')!;
    expect(within(row).getByText('我的图像模型')).toBeTruthy();
    expect(within(row).getByText('自定义', { selector: '.ant-tag' })).toBeTruthy();
    expect(within(row).queryByRole('button', { name: /恢复默认/ })).toBeNull();
    expect((screen.getByLabelText('显示名称') as HTMLInputElement).value).toBe('我的图像模型');
    expect(screen.getByText('上游服务', { selector: 'h5' })).toBeTruthy();
    await waitFor(() => expect(screen.queryByText('新增自定义模型')).toBeNull());
  });

  it('创建失败时显示接口错误并保留已填写的模板、名称和 Model ID', async () => {
    mocks.create.mockRejectedValue(new SettingsApiError(500, '模型创建失败，请稍后重试'));
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderPage(qc);
    await openCreateForm();
    await selectTemplate();
    fireEvent.change(screen.getByPlaceholderText('例如 我的图像模型'), { target: { value: '我的图像模型' } });
    fireEvent.change(screen.getByPlaceholderText('填写准确的上游模型名'), { target: { value: 'my-image-model' } });
    fireEvent.click(screen.getByRole('button', { name: /创建模型/ }));

    expect(await screen.findByText('模型创建失败，请稍后重试')).toBeTruthy();
    expect(mocks.create).toHaveBeenCalledTimes(1);
    expect(mocks.create).toHaveBeenCalledWith({ templateId: 1, name: '我的图像模型', type: 'image', upstreamModelId: 'my-image-model' });
    expect(screen.getByText('新增自定义模型')).toBeTruthy();
    expect(screen.getByText('GPT Image 2 · gpt-image-2', { selector: '.ant-select-selection-item' })).toBeTruthy();
    expect((screen.getByPlaceholderText('例如 我的图像模型') as HTMLInputElement).value).toBe('我的图像模型');
    expect((screen.getByPlaceholderText('填写准确的上游模型名') as HTMLInputElement).value).toBe('my-image-model');
    expect(screen.queryByText('编辑：我的图像模型')).toBeNull();
    expect(qc.getQueryData(['settings-models'])).toEqual([model()]);
  });
});

describe('ModelCenterPage 删除模型', () => {
  beforeEach(() => {
    mocks.models = [model()];
    mocks.deleteModel.mockReset();
  });

  it('模型仍被配置或 Agent 引用时禁用删除并显示解绑提示', async () => {
    mocks.models = [model({ references: ['画布 Agent 主模型', 'Agent · 视觉'] })];
    renderPage();
    const row = (await screen.findByText('gpt-image-2')).closest('tr')!;
    const remove = within(row).getByRole('button', { name: '删除模型' }) as HTMLButtonElement;
    expect(remove.disabled).toBe(true);
    fireEvent.mouseEnter(remove.parentElement!);
    expect(await screen.findByText(/请先在以下配置中解绑后再删除：画布 Agent 主模型、Agent · 视觉/)).toBeTruthy();
    expect(mocks.deleteModel).not.toHaveBeenCalled();
  });

  it('未被引用模型删除前二次确认，取消保留，确认后调用接口并刷新列表', async () => {
    mocks.deleteModel.mockResolvedValue(undefined);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const invalidate = vi.spyOn(qc, 'invalidateQueries').mockResolvedValue();
    renderPage(qc);
    await screen.findByText('gpt-image-2');
    const row = screen.getByText('gpt-image-2').closest('tr')!;
    fireEvent.click(within(row).getByRole('button', { name: '删除模型' }));
    expect(await screen.findByText('确定永久删除“GPT Image 2”？删除后无法通过恢复默认找回。')).toBeTruthy();
    expect(mocks.deleteModel).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: /取\s*消/ }));
    expect(qc.getQueryData(['settings-models'])).toEqual([model()]);
    fireEvent.click(within(row).getByRole('button', { name: '删除模型' }));
    fireEvent.click(await screen.findByRole('button', { name: /^删\s*除$/ }));
    await waitFor(() => expect(mocks.deleteModel).toHaveBeenCalledWith(1));
    await waitFor(() => expect(qc.getQueryData(['settings-models'])).toEqual([]));
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['settings-models'] });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['runtime-models'] });
    expect(await screen.findByText('模型已删除')).toBeTruthy();
  });

  it('删除请求被引用冲突拒绝时显示原因并保留模型', async () => {
    mocks.deleteModel.mockRejectedValue(new SettingsApiError(409, '该模型正被 Agent 引用'));
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    renderPage(qc);
    await screen.findByText('gpt-image-2');
    const row = screen.getByText('gpt-image-2').closest('tr')!;
    fireEvent.click(within(row).getByRole('button', { name: '删除模型' }));
    fireEvent.click(await screen.findByRole('button', { name: /^删\s*除$/ }));
    expect(await screen.findByText('该模型正被 Agent 引用')).toBeTruthy();
    expect(qc.getQueryData(['settings-models'])).toEqual([model()]);
  });
});

describe('ModelCenterPage API 连接', () => {
  const connection = { id: 'account-a', name: '测试连接 A', baseURL: 'https://u.example.com', apiKeyMasked: '••••1234', catalogPath: '/v1/models' };

  beforeEach(() => {
    mocks.models = [model()];
    mocks.connections = [connection];
    for (const fn of [mocks.catalog, mocks.create, mocks.createConnection, mocks.updateConnection, mocks.deleteConnection, mocks.patch]) fn.mockReset();
  });

  async function choose(label: string, value: string) {
    fireEvent.mouseDown(screen.getByRole('combobox', { name: label }));
    fireEvent.click(await screen.findByText(value, { selector: '.ant-select-item-option-content' }));
  }

  it('Agnes 预设连接有专用入口和免费试用状态，不走通用目录导入', async () => {
    mocks.connections = [{ ...connection, preset: 'agnes-cn', freeTrialConfirmed: false }];
    renderPage();
    await screen.findByText(connection.name);
    // Agnes 免费预设：有统一入口，且未确认时明确提示；不走通用「从目录导入」。
    expect(screen.getByRole('button', { name: '配置 Agnes' })).toBeTruthy();
    expect(screen.getByText('待确认免费试用')).toBeTruthy();
    expect(screen.queryByRole('button', { name: '从目录导入' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: '编辑 Agnes' }));
    expect(await screen.findByText('Agnes 地区')).toBeTruthy();
  });

  it('普通连接使用通用编辑与目录入口', async () => {
    mocks.connections = [connection];
    mocks.catalog.mockResolvedValue(['vendor/open-model']);
    renderPage();
    await screen.findByText(connection.name);
    expect(screen.queryByRole('button', { name: '编辑 Agnes' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: '编辑连接' }));
    expect(await screen.findByDisplayValue(connection.name)).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: /close/i }));
    await waitFor(() => expect(screen.queryByText(`编辑连接：${connection.name}`)).toBeNull());
    fireEvent.click(screen.getByRole('button', { name: '从目录导入' }));
    await screen.findByRole('combobox', { name: '目录模型' });
    expect(mocks.catalog).toHaveBeenCalledWith(connection.id);
  });

  it('新安装无任何模型时可选择标准协议手动添加任意模型，不依赖内置模板', async () => {
    mocks.models = [];
    renderPage();
    expect(await screen.findByText('尚未配置模型')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: '新增模型' }));
    await choose('接口协议', 'OpenAI 兼容 · 图片生成');
    fireEvent.change(screen.getByLabelText('显示名称'), { target: { value: '用户图像模型' } });
    fireEvent.change(screen.getByLabelText('上游 Model ID'), { target: { value: 'vendor/any-image-model' } });
    mocks.create.mockResolvedValue(model({ id: 8, name: '用户图像模型', source: 'user', upstreamModelId: 'vendor/any-image-model' }));
    fireEvent.click(screen.getByRole('button', { name: '创建模型' }));
    await waitFor(() => expect(mocks.create).toHaveBeenCalledWith({ name: '用户图像模型', type: 'image', upstreamModelId: 'vendor/any-image-model' }));
  });

  it('编辑旧连接只显示遮罩，保留 Key 时不发送密钥；删除被使用的连接给出解除绑定提示', async () => {
    mocks.updateConnection.mockImplementation(async (_id, data) => {
      const saved = { ...connection, ...data };
      mocks.connections = [saved];
      return saved;
    });
    mocks.deleteConnection.mockRejectedValue(new SettingsApiError(409, '此连接正在被模型使用'));
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: '编辑连接' }));
    expect(await screen.findByText('已保存 1 个 Key · ••••1234', { exact: false }).catch(() => screen.getByText(/已保存 1 个 Key/))).toBeTruthy();
    expect(screen.queryByLabelText('连接 API Key')).toBeNull();
    fireEvent.change(screen.getByLabelText('连接名称'), { target: { value: '改名后的连接' } });
    fireEvent.click(screen.getByRole('button', { name: '保存连接' }));
    await screen.findByText('改名后的连接');
    expect(mocks.updateConnection).toHaveBeenCalledWith(connection.id, {
      name: '改名后的连接', endpoints: [{ baseURL: connection.baseURL, catalogPath: connection.catalogPath }],
    });
    fireEvent.click(screen.getByRole('button', { name: '删除连接' }));
    fireEvent.click(await screen.findByRole('button', { name: /^删\s*除$/ }));
    expect(await screen.findByText('此连接正在被模型使用，请先在模型中更换或解除绑定。')).toBeTruthy();
    expect(mocks.deleteConnection).toHaveBeenCalledWith(connection.id);
  });

  it('目录读取失败后仍可使用预选连接手动添加模型', async () => {
    mocks.catalog.mockRejectedValue(new SettingsApiError(502, '目录不可用'));
    mocks.create.mockResolvedValue(model({ id: 2, source: 'user', name: '手动添加', connectionId: connection.id, upstreamModelId: 'vendor/manual' }));
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: '从目录导入' }));
    expect(await screen.findByText('读取模型目录失败')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: '手动添加模型' }));
    await choose('接口协议', 'OpenAI 兼容 · 图片生成');
    fireEvent.change(screen.getByLabelText('显示名称'), { target: { value: '手动添加' } });
    fireEvent.change(screen.getByLabelText('上游 Model ID'), { target: { value: 'vendor/manual' } });
    fireEvent.click(screen.getByRole('button', { name: '创建模型' }));
    await waitFor(() => expect(mocks.create).toHaveBeenCalledWith({
      name: '手动添加', type: 'image', connectionId: connection.id, upstreamModelId: 'vendor/manual',
    }));
    expect(mocks.catalog).toHaveBeenCalledWith(connection.id);
  });

  it('目录批量导入逐行选择类型和协议，失败时只重试失败项', async () => {
    mocks.catalog.mockResolvedValue(['vendor/image', 'vendor/video']);
    mocks.models.push(model({ id: 3, type: 'video', name: '视频模板', modelId: 'video-template' }));
    mocks.create
      .mockResolvedValueOnce(model({ id: 4, connectionId: connection.id, upstreamModelId: 'vendor/image' }))
      .mockRejectedValueOnce(new SettingsApiError(502, '模型导入失败'))
      .mockResolvedValueOnce(model({ id: 5, type: 'video', connectionId: connection.id, upstreamModelId: 'vendor/video' }));
    renderPage();
    fireEvent.click(await screen.findByRole('button', { name: '从目录导入' }));
    await screen.findByRole('combobox', { name: '目录模型' });
    await choose('目录模型', 'vendor/image');
    fireEvent.click(await screen.findByText('vendor/video', { selector: '.ant-select-item-option-content' }));
    fireEvent.click(screen.getByRole('button', { name: '导入所选模型' }));
    expect((await screen.findAllByText('请选择模型类型和兼容的接口协议')).length).toBe(2);
    expect(mocks.create).not.toHaveBeenCalled();

    const [image, video] = screen.getAllByRole('combobox', { name: '模型类型' });
    fireEvent.mouseDown(image);
    fireEvent.click(await screen.findByText('图片', { selector: '.ant-select-item-option-content' }));
    fireEvent.mouseDown(video);
    fireEvent.click(await screen.findByText('视频', { selector: '.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option-content' }));
    const [imageProtocol, videoProtocol] = screen.getAllByRole('combobox', { name: '接口协议' });
    fireEvent.mouseDown(imageProtocol);
    fireEvent.click(await screen.findByText('OpenAI 兼容 · 图片生成', { selector: '.ant-select-item-option-content' }));
    fireEvent.mouseDown(videoProtocol);
    fireEvent.click(await screen.findByText('视频模板 · video-template', { selector: '.ant-select-item-option-content' }));
    fireEvent.click(screen.getByRole('button', { name: '导入所选模型' }));
    expect(await screen.findByText('模型导入失败')).toBeTruthy();
    const imageInput = { name: 'vendor/image', upstreamModelId: 'vendor/image', type: 'image', connectionId: connection.id };
    const videoInput = { name: 'vendor/video', upstreamModelId: 'vendor/video', type: 'video', connectionId: connection.id, templateId: 3 };
    expect(mocks.create.mock.calls).toEqual([[imageInput], [videoInput]]);
    fireEvent.click(screen.getByRole('button', { name: '导入所选模型' }));
    expect(await screen.findByText('已导入 1 个模型')).toBeTruthy();
    expect(mocks.create.mock.calls).toEqual([[imageInput], [videoInput], [videoInput]]);
  }, 15_000);
});

describe('ModelCenterPage 编辑框换模型', () => {
  beforeEach(() => {
    mocks.patch.mockReset();
  });

  it('保存 A 后再编辑 B：A 的参数默认值不会串到 B 的表单和补丁里', async () => {
    const opts = [{ value: '16:9' }, { value: '1:1' }];
    const a = model({ id: 1, name: 'Model A', uiSchema: { ratio: { label: '比例', default: '16:9', options: opts } } });
    const b = model({ id: 2, name: 'Model B', modelId: 'model-b', uiSchema: { ratio: { label: '比例', options: opts } } });
    mocks.models = [a, b];
    mocks.patch.mockImplementation(async (id: number, p: { name?: string }) => ({ ...(id === 1 ? a : b), ...p }));
    renderPage();
    await screen.findByText('Model B');
    // 编辑 A：只改名，保存成功后编辑框自动关闭（不走 closeEditor）
    fireEvent.click(screen.getAllByRole('button', { name: /编\s*辑/ })[0]);
    await screen.findByText('上游服务', { selector: 'h5' });
    fireEvent.change(screen.getByDisplayValue('Model A'), { target: { value: 'Model A2' } });
    fireEvent.click(editor().getByRole('button', { name: /保\s*存/ }));
    await waitFor(() => expect(mocks.patch).toHaveBeenCalledTimes(1));
    expect(mocks.patch.mock.calls[0]).toEqual([1, { name: 'Model A2' }]);
    await waitFor(() => expect(screen.queryByText('上游服务', { selector: 'h5' })).toBeNull());
    // 编辑 B：B 的 ratio 没有默认值，不改任何东西直接保存 → 不应发补丁
    fireEvent.click(screen.getAllByRole('button', { name: /编\s*辑/ })[1]);
    await screen.findByText('编辑：Model B');
    expect(screen.queryByTitle('16:9')).toBeNull();
    fireEvent.click(editor().getByRole('button', { name: /保\s*存/ }));
    await waitFor(() => expect(screen.queryByText('上游服务', { selector: 'h5' })).toBeNull());
    expect(mocks.patch).toHaveBeenCalledTimes(1);
  }, 20_000);
});

describe('ModelCenterPage 测试连接', () => {
  beforeEach(() => {
    mocks.testConn.mockReset();
    mocks.models = [model(), model({ id: 2, type: 'video', name: 'Seedance', modelId: 'doubao-seedance' })];
  });

  it('点击测试连接只调用一次接口，成功行显示成功、失败行显示失败并可悬停看原因', async () => {
    mocks.testConn.mockResolvedValue({
      results: [
        { id: 1, modelId: 'gpt-image-2', ok: true, message: 'ok' },
        { id: 2, modelId: 'doubao-seedance', ok: false, message: '401 鉴权失败' },
      ],
    });
    renderPage();
    await screen.findByText('GPT Image 2');
    expect(screen.getAllByText('—').length).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole('button', { name: /测试连接/ }));
    expect(await screen.findByText('成功')).toBeTruthy();
    expect(mocks.testConn).toHaveBeenCalledTimes(1);
    // 切到视频页：失败行，悬停出现原因；图片页的结果切回后仍在
    fireEvent.click(screen.getByText('视频'));
    const fail = await screen.findByText('失败');
    fireEvent.mouseEnter(fail);
    expect(await screen.findByText('401 鉴权失败')).toBeTruthy();
    fireEvent.click(screen.getByText('图片'));
    expect(await screen.findByText('成功')).toBeTruthy();
  });

  it('请求失败时提示错误信息', async () => {
    mocks.testConn.mockRejectedValue(new SettingsApiError(500, '测试服务挂了'));
    renderPage();
    await screen.findByText('GPT Image 2');
    fireEvent.click(screen.getByRole('button', { name: /测试连接/ }));
    expect(await screen.findByText('测试服务挂了')).toBeTruthy();
  });
});
