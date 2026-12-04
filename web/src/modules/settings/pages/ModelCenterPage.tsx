import { useState } from 'react';
import {
  Alert, App as AntApp, Button, Card, Collapse, Descriptions, Drawer, Form, Input, InputNumber, Popconfirm, Segmented, Select, Space, Switch, Table, Tag, Tooltip, Typography,
} from 'antd';
import { useMutation, useQuery, useQueryClient, type UseMutationResult } from '@tanstack/react-query';
import { createModel, deleteModel, errorText, listConnections, listModels, patchModel, SettingsApiError, testModelConnections, type ModelConnectionResult, type ModelPatch, type ModelType, type ModelView } from '../api';
import { invalidateAfterSettingsChange } from '../invalidate';
import { ReadonlyJson } from '../components/ReadonlyJson';
import { UpstreamCard } from '../components/UpstreamCard';
import { AgentModelsCard } from '../components/AgentModelsCard';
import { BASE_URL_HINT } from '../components/hints';
import { CONNECTIONS_QUERY_KEY, ConnectionsCard } from '../components/ConnectionsCard';
import { CatalogImportDrawer } from '../components/CatalogImportDrawer';
import { ManualModelDrawer } from '../components/ManualModelDrawer';
import { ModelProtocolFields } from '../components/ModelProtocolFields';
import { filterModels, formToPatch, MODEL_FIELD_LABELS, modelToForm, TYPE_OPTIONS, upstreamFieldErrors, type ModelFormValues } from './modelForm';

const SEEDANCE_HINT = 'Seedance 已校验素材注册在全局上游账号下，单独配置上游后，引用已校验素材的生成会失败。';

export function ModelCenterPage() {
  const { message, modal } = AntApp.useApp();
  const qc = useQueryClient();
  const [type, setType] = useState<ModelType>('image');
  const [keyword, setKeyword] = useState('');
  // 连接测试结果：按模型 id 存在组件状态里，切类型页签保留，页面卸载即清空。
  const [connResults, setConnResults] = useState<Record<number, ModelConnectionResult>>({});
  const [editing, setEditing] = useState<ModelView | null>(null);
  const [form] = Form.useForm<ModelFormValues>();
  const [creating, setCreating] = useState<{ connectionId?: string } | null>(null);
  const [importing, setImporting] = useState<string | null>(null);
  const { data = [], isLoading } = useQuery({ queryKey: ['settings-models'], queryFn: listModels });
  const { data: connections = [], isLoading: connectionsLoading, error: connectionsError, refetch: refreshConnections } = useQuery({
    queryKey: CONNECTIONS_QUERY_KEY, queryFn: listConnections,
  });
  const catalogConnection = connections.find((connection) => connection.id === importing);
  const connectionNames = new Map(connections.map((connection) => [connection.id, connection.name]));

  const replace = (m: ModelView) => {
    qc.setQueryData<ModelView[]>(['settings-models'], (old) => (old ?? []).map((x) => (x.id === m.id ? m : x)));
    // 启用 / 隐藏 / 改名会影响画布节点的模型下拉、剧本候选、Agent 候选。
    invalidateAfterSettingsChange(qc);
  };
  // 补丁里可能带明文 Key：不在 mutation 缓存 / variables 里保留（gcTime 0 + 结束后 reset）。
  const patch: UseMutationResult<ModelView, Error, { id: number; p: ModelPatch }> = useMutation({
    gcTime: 0,
    mutationFn: ({ id, p }: { id: number; p: ModelPatch }) => patchModel(id, p),
    onSuccess: (m, { p }) => {
      replace(m);
      if (p.upstream !== undefined || p.connectionId !== undefined || p.upstreamModelId !== undefined) {
        setConnResults(({ [m.id]: _old, ...others }) => others);
      }
      message.success('已保存');
      form.setFieldValue('upstreamApiKey', '');
      setEditing((cur) => (cur && cur.id === m.id ? null : cur));
    },
    onError: (e) => {
      message.error(errorText(e));
      if (e instanceof SettingsApiError && e.status === 400) {
        const f = e.field ?? '';
        if (/apikey/i.test(f)) form.setFields([{ name: 'upstreamApiKey', errors: [e.message] }]);
        else if (/base|url/i.test(f) || e.message.includes('地址')) form.setFields([{ name: 'upstreamBaseUrl', errors: [e.message] }]);
      }
    },
    onSettled: () => patch.reset(),
  });
  const removeModel = useMutation({
    mutationFn: deleteModel,
    onSuccess: (_result, id) => {
      qc.setQueryData<ModelView[]>(['settings-models'], (old = []) => old.filter((model) => model.id !== id));
      invalidateAfterSettingsChange(qc);
      message.success('模型已删除');
    },
    onError: (e) => message.error(errorText(e)),
  });
  const testConn = useMutation({
    mutationFn: testModelConnections,
    onSuccess: (r) => setConnResults(Object.fromEntries(r.results.map((x) => [x.id, x]))),
    onError: (e) => message.error(errorText(e)),
  });

  const openEditor = (m: ModelView) => {
    setEditing(m);
    // 先清空：保存成功后编辑框是直接关掉的（没走 closeEditor），store 里还留着上一个
    // 模型的值；setFieldsValue 对 uiDefaults 是深合并，上一个模型有、这个模型没有默认值的参数
    // 会原样留下，显示在表单里并被当成改动写进这个模型的补丁。
    form.resetFields();
    form.setFieldsValue(modelToForm(m));
  };
  const addModels = (models: ModelView[]) => {
    const ids = new Set(models.map((model) => model.id));
    qc.setQueryData<ModelView[]>(['settings-models'], (old = []) => [...old.filter((model) => !ids.has(model.id)), ...models]);
    invalidateAfterSettingsChange(qc);
  };
  const showModelType = (model: ModelView) => {
    setType(model.type);
    setKeyword('');
  };
  const create = useMutation({
    mutationFn: createModel,
    onSuccess: (m) => {
      addModels([m]);
      setCreating(null);
      showModelType(m);
      openEditor(m);
      message.success('模型已新增');
    },
    onError: (e) => message.error(errorText(e)),
  });
  const closeEditor = () => {
    setEditing(null);
    form.resetFields();
    form.setFieldValue('upstreamApiKey', '');
  };
  const submit = (v: ModelFormValues) => {
    if (!editing) return;
    const p = formToPatch(editing, v);
    if (Object.keys(p).length === 0) {
      closeEditor();
      return;
    }
    const id = editing.id;
    if (p.upstream === null) {
      modal.confirm({
        title: v.upstreamMode === 'connection'
          ? '绑定 API 连接后，将清除该模型已保存的独立地址和 API Key，确定吗？'
          : '切回全局后，将清除该模型已保存的独立地址和 API Key，确定吗？',
        okText: '确定',
        cancelText: '取消',
        onOk: () => patch.mutate({ id, p }),
      });
      return;
    }
    patch.mutate({ id, p });
  };

  const rows = filterModels(data, type, keyword);
  const upstreamMode = Form.useWatch('upstreamMode', form);
  const selectableConnections = connections;
  const connectionOptions = selectableConnections.map(({ id, name }) => ({ value: id, label: name }));
  if (editing?.connectionId && !connectionNames.has(editing.connectionId)) {
    connectionOptions.push({ value: editing.connectionId, label: editing.connectionId });
  }
  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      <UpstreamCard />
      <ConnectionsCard connections={connections} loading={connectionsLoading} error={connectionsError}
        onRetry={() => void refreshConnections()} onImport={setImporting} onChanged={() => setConnResults({})} />
      <Card title="模型中心">
        <Typography.Paragraph type="secondary">
          启用且未隐藏的模型会出现在画布模型列表。新增或导入模型不会发起生成请求。
        </Typography.Paragraph>
        <Space style={{ marginBottom: 12 }} wrap>
          <Segmented options={TYPE_OPTIONS} value={type} onChange={setType} />
          <Button type="primary" onClick={() => setCreating({})}>新增模型</Button>
          <Button loading={testConn.isPending} onClick={() => testConn.mutate()}>
            测试连接
          </Button>
          <Input.Search allowClear placeholder="搜索名称或 Model ID" value={keyword} onChange={(e) => setKeyword(e.target.value)} style={{ width: 260 }} />
        </Space>
        <Table<ModelView>
          rowKey="id"
          loading={isLoading}
          dataSource={rows}
          pagination={false}
          locale={{ emptyText: '尚未配置模型' }}
          size="middle"
          columns={[
            {
              title: '名称',
              render: (_, m) => (
                <Space direction="vertical" size={0}>
                  <span>
                    {m.name} {m.source === 'user' && <Tag color="cyan">自定义</Tag>} {m.modifiedFields.length > 0 && <Tag color="blue">已修改</Tag>}
                    {m.connectionId
                      ? <Tag color="geekblue">{connectionNames.get(m.connectionId) ?? 'API 连接'}</Tag>
                      : m.upstream?.configured && <Tag color="purple">独立上游</Tag>}
                  </span>
                  <Typography.Text type="secondary" style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
                    {m.modelId}
                  </Typography.Text>
                  {m.upstreamModelId && m.upstreamModelId !== m.modelId && (
                    <Typography.Text type="secondary" style={{ fontSize: 12, overflowWrap: 'anywhere' }}>
                      上游：{m.upstreamModelId}
                    </Typography.Text>
                  )}
                </Space>
              ),
            },
            { title: '类型', dataIndex: 'type', width: 80 },
            {
              title: '启用',
              width: 80,
              render: (_, m) => {
                const blocked = m.enabled && m.references.length > 0;
                const sw = (
                  <Switch
                    size="small"
                    checked={m.enabled}
                    disabled={blocked}
                    loading={patch.isPending && patch.variables?.id === m.id}
                    onChange={(checked) => patch.mutate({ id: m.id, p: { enabled: checked } })}
                  />
                );
                return blocked ? <Tooltip title={`正被使用：${m.references.join('、')}`}>{sw}</Tooltip> : sw;
              },
            },
            {
              title: '隐藏',
              width: 80,
              render: (_, m) => <Switch size="small" checked={m.hidden} onChange={(checked) => patch.mutate({ id: m.id, p: { hidden: checked } })} />,
            },
            { title: '排序', dataIndex: 'sortOrder', width: 70 },
            {
              title: '被使用',
              render: (_, m) => m.references.map((r) => <Tag key={r}>{r}</Tag>),
            },
            {
              title: '连接',
              width: 80,
              render: (_, m) => {
                const r = connResults[m.id];
                if (!r) return '—';
                if (r.ok && r.keyOnly) return <Tooltip title={r.message}><Typography.Text type="success">Key 有效</Typography.Text></Tooltip>;
                if (r.ok) return <Typography.Text type="success">成功</Typography.Text>;
                return (
                  <Tooltip title={r.message}>
                    <Typography.Text type="danger">失败</Typography.Text>
                  </Tooltip>
                );
              },
            },
            {
              title: '操作',
              width: 220,
              render: (_, m) => {
                const removeButton = <Button size="small" danger loading={removeModel.isPending && removeModel.variables === m.id}
                  disabled={removeModel.isPending || m.references.length > 0}>删除模型</Button>;
                return (
                  <Space>
                    <Button size="small" onClick={() => openEditor(m)}>编辑</Button>
                    {m.references.length > 0 ? (
                      <Tooltip title={`请先在以下配置中解绑后再删除：${m.references.join('、')}`}>
                        <span>{removeButton}</span>
                      </Tooltip>
                    ) : (
                      <Popconfirm title={`确定永久删除“${m.name}”？删除后无法通过恢复默认找回。`} okText="删除" cancelText="取消"
                        onConfirm={() => removeModel.mutate(m.id)}>
                        {removeButton}
                      </Popconfirm>
                    )}
                  </Space>
                );
              },
            },
          ]}
        />

        {creating && <ManualModelDrawer initialType={type} initialConnectionId={creating.connectionId} connections={selectableConnections}
          models={data} saving={create.isPending} onCreate={(input) => create.mutate(input)} onClose={() => setCreating(null)} />}
        {catalogConnection && <CatalogImportDrawer key={catalogConnection.id} connection={catalogConnection} models={data}
          onClose={() => setImporting(null)} onManual={() => {
            setImporting(null);
            setCreating({ connectionId: catalogConnection.id });
          }} onImported={(models) => {
            addModels(models);
            showModelType(models[0]);
          }} />}

        <Drawer width={640} open={!!editing} onClose={closeEditor} maskClosable={false} keyboard={false} title={editing ? `编辑：${editing.name}` : ''} destroyOnHidden
          extra={<Button type="primary" onClick={() => form.submit()} loading={patch.isPending}>保存</Button>}>
          {editing && (
            <>
              {editing.modifiedFields.length > 0 && (
                <Typography.Paragraph type="secondary">
                  已修改：{editing.modifiedFields.map((f) => MODEL_FIELD_LABELS[f] ?? f).join('、')}
                </Typography.Paragraph>
              )}
              <Form form={form} layout="vertical" onFinish={submit}>
                <Form.Item label="显示名称" name="name" rules={[{ required: true, whitespace: true, message: '显示名不能为空' }, { max: 64 }]}>
                  <Input />
                </Form.Item>
                <Space size={24}>
                  <Form.Item label="启用" name="enabled" valuePropName="checked">
                    <Switch disabled={editing.enabled && editing.references.length > 0} />
                  </Form.Item>
                  <Form.Item label="隐藏（画布模型列表中不显示）" name="hidden" valuePropName="checked">
                    <Switch />
                  </Form.Item>
                  <Form.Item label="排序（小的在前）" name="sortOrder">
                    <InputNumber min={-1000000} max={1000000} />
                  </Form.Item>
                </Space>
                {Object.entries(editing.uiSchema ?? {}).map(([key, field]) => (
                  <Form.Item key={key} label={`默认${field.label ?? key}`} name={['uiDefaults', key]}>
                    <Select style={{ width: 240 }} options={(field.options ?? []).map((o) => ({ value: o.value, label: o.label ?? String(o.value) }))} />
                  </Form.Item>
                ))}
                <Form.Item label="并发上限" name="concurrency" extra="同一模型同时进行的生成任务数上限，0 = 使用默认值。">
                  <InputNumber min={0} max={200} />
                </Form.Item>
                <Space size={24}>
                  <Form.Item label="最大重试次数" name="canvasMaxRetries" extra="上游失败后自动重试的次数，0 = 不重试。">
                    <InputNumber min={0} max={10} />
                  </Form.Item>
                  <Form.Item label="重试间隔（秒）" name="canvasRetryIntervalSec" extra="0 = 使用内置间隔。">
                    <InputNumber min={0} max={600} />
                  </Form.Item>
                </Space>
                <Typography.Title level={5}>上游服务</Typography.Title>
                <Form.Item name="upstreamMode" extra="请选择这个模型调用的上游服务。">
                  <Segmented options={[
                    { value: 'global', label: '使用全局' },
                    { value: 'connection', label: '使用 API 连接' },
                    { value: 'custom', label: '单独配置' },
                  ]} />
                </Form.Item>
                {upstreamMode === 'connection' && (
                  <Form.Item name="connectionId" label="API 连接" rules={[{ required: true, message: '请选择 API 连接' }]}>
                    <Select showSearch optionFilterProp="label" options={connectionOptions} loading={connectionsLoading}
                      placeholder={connections.length ? '选择已有连接' : '请先在模型中心添加连接'} />
                  </Form.Item>
                )}
                {upstreamMode !== 'global' && upstreamMode && (editing.upstreamModelId || editing.modelId).startsWith('doubao-seedance') && (
                  <Alert type="warning" showIcon style={{ marginBottom: 16 }} message={SEEDANCE_HINT} />
                )}
                {upstreamMode === 'custom' && (
                  <>
                    <Form.Item
                      label="上游地址"
                      name="upstreamBaseUrl"
                      extra={BASE_URL_HINT}
                      dependencies={['upstreamMode', 'upstreamApiKey']}
                      rules={[{ validator: () => { const err = upstreamFieldErrors(editing, form.getFieldsValue()).baseUrl; return err ? Promise.reject(new Error(err)) : Promise.resolve(); } }]}
                    >
                      <Input placeholder="例如 https://your-gateway.example.com" autoComplete="off" />
                    </Form.Item>
                    <Form.Item
                      label="API Key"
                      name="upstreamApiKey"
                      dependencies={['upstreamMode', 'upstreamBaseUrl']}
                      rules={[{ validator: () => { const err = upstreamFieldErrors(editing, form.getFieldsValue()).apiKey; return err ? Promise.reject(new Error(err)) : Promise.resolve(); } }]}
                      extra={editing.upstream?.configured ? <span>当前：{editing.upstream.apiKeyMasked}</span> : '尚未设置。Key 加密保存在本机 data.db 中。'}
                    >
                      <Input.Password placeholder={editing.upstream?.configured ? '留空则保留已保存的 Key' : 'sk-...'} autoComplete="new-password" />
                    </Form.Item>
                  </>
                )}
                <Form.Item name="upstreamModelId" label="上游 Model ID" extra="修改时，本地 Model ID 和画布上的引用保持不变。"
                  rules={[{ required: true, whitespace: true, message: '请输入上游 Model ID' }]}>
                  <Input autoComplete="off" />
                </Form.Item>
                <Collapse style={{ marginTop: 8 }} items={[{
                  key: 'protocol', label: '编辑接口协议', children: <ModelProtocolFields />,
                }]} />
              </Form>
              <Collapse
                style={{ marginTop: 8 }}
                items={[
                  {
                    key: 'tech',
                    label: '技术参数（只读）',
                    children: (
                      <Space direction="vertical" style={{ width: '100%' }}>
                        <Descriptions column={1} size="small">
                          <Descriptions.Item label="Model ID">{editing.modelId}</Descriptions.Item>
                          <Descriptions.Item label="上游路径">{editing.basePath}</Descriptions.Item>
                          <Descriptions.Item label="图片输入格式">{editing.imageInputFormat}</Descriptions.Item>
                          <Descriptions.Item label="图片请求模式">{editing.imageRequestMode}</Descriptions.Item>
                        </Descriptions>
                        <Typography.Text type="secondary">请求模板</Typography.Text>
                        <ReadonlyJson value={editing.requestTemplate} />
                        <Typography.Text type="secondary">轮询模板</Typography.Text>
                        <ReadonlyJson value={editing.pollingTemplate} />
                        <Typography.Text type="secondary">参数定义（uiSchema）</Typography.Text>
                        <ReadonlyJson value={editing.uiSchema} />
                        <Typography.Text type="secondary">输入数量限制</Typography.Text>
                        <ReadonlyJson value={editing.genControl?.inputLimits ?? null} />
                      </Space>
                    ),
                  },
                ]}
              />
            </>
          )}
        </Drawer>
      </Card>
      <AgentModelsCard models={data} />
    </Space>
  );
}
