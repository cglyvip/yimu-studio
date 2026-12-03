import { useState } from 'react';
import { Alert, Button, Card, Drawer, Select, Space, Spin, Typography } from 'antd';
import { useQuery } from '@tanstack/react-query';
import { connectionEndpoints, createModel, errorText, listConnectionModels, type ConnectionView, type ModelCreate, type ModelType, type ModelView } from '../api';
import { TYPE_OPTIONS } from '../pages/modelForm';
import { protocolOptions, videoProtocolPreset, type ModelProtocolChoice } from './ModelProtocolFields';

interface CatalogRow {
  id: string;
  type?: ModelType;
  protocol?: Exclude<ModelProtocolChoice, 'custom'>;
  error?: string;
}

interface Props {
  connection: ConnectionView;
  models: ModelView[];
  onClose: () => void;
  onManual: () => void;
  onImported: (models: ModelView[]) => void;
}

export function CatalogImportDrawer({ connection, models, onClose, onManual, onImported }: Props) {
  const endpoints = connectionEndpoints(connection);
  const [endpoint, setEndpoint] = useState(0);
  const [key, setKey] = useState(0);
  const keys = endpoints[endpoint]?.apiKeysMasked ?? [];
  const catalog = useQuery({
    queryKey: ['settings-connection-models', connection.id, endpoint, key],
    queryFn: () => listConnectionModels(connection.id, connection.endpoints ? { endpoint, key } : undefined),
    retry: false, refetchOnWindowFocus: false,
  });
  const [rows, setRows] = useState<CatalogRow[]>([]);
  const [saving, setSaving] = useState(false);
  const [imported, setImported] = useState(0);
  const importedType = (id: string, type: ModelType) => models.some((m) => m.connectionId === connection.id &&
    (m.upstreamModelId || m.modelId) === id && m.type === type);

  const select = (ids: string[]) => setRows((previous) => ids.map((id) => previous.find((row) => row.id === id) ?? { id }));
  const changeRow = (id: string, patch: Partial<CatalogRow>) => {
    setRows((previous) => previous.map((row) => row.id === id ? { ...row, ...patch, error: undefined } : row));
  };
  const importSelected = async () => {
    const inputs: Array<{ id: string; model: ModelCreate }> = [];
    const checked = rows.map((row) => {
      const { id, type, protocol } = row;
      if (!type || protocol === undefined || !protocolOptions(type, models).some((option) => option.value === protocol)) {
        return { ...row, error: '请选择模型类型和兼容的接口协议' };
      }
      if (importedType(id, type)) return { ...row, error: '此连接已添加该类型的同名模型' };
      // 视频协议预设：请求模板里的 model / 查询里的 model_name 必须换成导入的上游 ID。
      const preset = videoProtocolPreset(protocol);
      inputs.push({ id, model: {
        name: Array.from(id).slice(0, 64).join(''), type, upstreamModelId: id, connectionId: connection.id,
        ...(preset ? preset.build(id) : {}),
        ...(typeof protocol === 'number' && { templateId: protocol }),
      } });
      return { ...row, error: undefined };
    });
    setRows(checked);
    if (inputs.length !== rows.length) return;

    setSaving(true);
    setImported(0);
    const created: ModelView[] = [];
    const failed = new Map<string, string>();
    // 接口逐条保存；保留失败项以便修正后重试，避免重复创建已成功的模型。
    for (const { id, model } of inputs) {
      try {
        created.push(await createModel(model));
      } catch (e) {
        failed.set(id, errorText(e));
      }
    }
    setRows(checked.filter((row) => failed.has(row.id)).map((row) => ({ ...row, error: failed.get(row.id) })));
    setImported(created.length);
    setSaving(false);
    if (created.length) onImported(created);
  };

  return (
    <Drawer width={680} open onClose={() => { if (!saving) onClose(); }} maskClosable={false} keyboard={false}
      title="从模型目录导入" extra={<Button type="primary" disabled={!rows.length} loading={saving} onClick={() => void importSelected()}>导入所选模型</Button>}>
      <Space direction="vertical" size={16} style={{ width: '100%' }}>
        <Typography.Text>API 连接：{connection.name}</Typography.Text>
        {connection.endpoints && <Space wrap>
          <Select aria-label="目录服务地址" value={endpoint} disabled={saving} style={{ minWidth: 240 }}
            options={endpoints.map((item, index) => ({ value: index, label: item.baseURL }))}
            onChange={(index) => { setEndpoint(index); setKey(0); setRows([]); setImported(0); }} />
          <Select aria-label="目录 API Key" value={key} disabled={saving} style={{ minWidth: 180 }}
            options={keys.map((mask, index) => ({ value: index, label: `Key ${index + 1} · ${mask}` }))}
            onChange={(index) => { setKey(index); setRows([]); setImported(0); }} />
        </Space>}
        {catalog.isPending && <Spin tip="正在读取上游模型目录" fullscreen={false}><div style={{ minHeight: 72 }} /></Spin>}
        {catalog.isError && <Alert type="error" showIcon message="读取模型目录失败" description={errorText(catalog.error)} />}
        {catalog.isSuccess && catalog.data.length === 0 && <Alert type="info" showIcon message="上游模型目录为空" />}
        <Space wrap>
          {(catalog.isError || catalog.isSuccess) && <Button disabled={saving} loading={catalog.isFetching} onClick={() => void catalog.refetch()}>
            {catalog.isError ? '重试读取目录' : '刷新目录'}
          </Button>}
          <Button disabled={saving} onClick={onManual}>手动添加模型</Button>
        </Space>
        {catalog.data && catalog.data.length > 0 && (
          <>
            <Typography.Text type="secondary">目录仅提供上游 Model ID。请选择要导入的模型，逐个确认类型和协议。</Typography.Text>
            <Select<string[]> mode="multiple" allowClear aria-label="目录模型" placeholder="搜索并选择目录模型"
              style={{ width: '100%' }} maxTagCount={4} disabled={saving} value={rows.map((row) => row.id)} onChange={select}
              options={catalog.data.map((id) => ({ value: id, label: id }))} />
          </>
        )}
        {imported > 0 && <Alert type="success" showIcon message={`已导入 ${imported} 个模型${rows.length ? '，其余模型可修正后重试' : ''}`} />}
        {rows.map((row) => (
          <Card key={row.id} size="small" title={<Typography.Text style={{ whiteSpace: 'normal', overflowWrap: 'anywhere' }}>{row.id}</Typography.Text>}>
            <Space direction="vertical" size={8} style={{ width: '100%' }}>
              <Space wrap>
                <Select<ModelType> aria-label="模型类型" placeholder="模型类型" style={{ width: 130 }} disabled={saving}
                  value={row.type} options={TYPE_OPTIONS} onChange={(type) => changeRow(row.id, { type, protocol: undefined })} />
                <Select<Exclude<ModelProtocolChoice, 'custom'>> aria-label="接口协议" placeholder="选择接口协议或模板" showSearch optionFilterProp="label"
                  disabled={saving || !row.type} style={{ width: 300 }} value={row.protocol}
                  options={row.type ? protocolOptions(row.type, models) : []} onChange={(protocol) => changeRow(row.id, { protocol })} />
              </Space>
              {typeof row.protocol === 'number' && <Typography.Text type="secondary">
                模板路径：{models.find((m) => m.id === row.protocol)?.basePath || '未设置'}
              </Typography.Text>}
              {videoProtocolPreset(row.protocol) && (
                <Typography.Text type="secondary">协议路径：/v1/videos，查询 /agnesapi（自动带上该模型 ID）</Typography.Text>
              )}
              {row.error ? <Typography.Text role="alert" type="danger">{row.error}</Typography.Text> :
                row.type && importedType(row.id, row.type) && <Typography.Text type="warning">此连接已添加该类型的同名模型</Typography.Text>}
            </Space>
          </Card>
        ))}
      </Space>
    </Drawer>
  );
}
