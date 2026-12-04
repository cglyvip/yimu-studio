import { useState } from 'react';
import { Alert, App as AntApp, Button, Card, Drawer, Form, Input, Popconfirm, Space, Table, Tag, Typography } from 'antd';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { connectionEndpoints, createConnection, deleteConnection, errorText, getGeneral, SettingsApiError, updateConnection, type AgnesRegion, type ConnectionView } from '../api';
import { invalidateAfterSettingsChange } from '../invalidate';
import { AgnesConnectionDrawer } from './AgnesConnectionDrawer';
import { CATALOG_DEFAULT, connectionInput, ConnectionEndpointsFields, type ConnectionForm } from './ConnectionEndpointsFields';

export const CONNECTIONS_QUERY_KEY = ['settings-connections'] as const;

interface Props {
  connections: ConnectionView[];
  loading: boolean;
  error: Error | null;
  onRetry: () => void;
  onImport: (connectionId: string) => void;
  onChanged: () => void;
}

export function ConnectionsCard({ connections, loading, error, onRetry, onImport, onChanged }: Props) {
  const { message } = AntApp.useApp();
  const qc = useQueryClient();
  const [form] = Form.useForm<ConnectionForm>();
  const [editing, setEditing] = useState<ConnectionView | 'new' | null>(null);
  const [agnes, setAgnes] = useState<AgnesRegion | null>(null);
  const [saving, setSaving] = useState(false);
  const current = editing === 'new' ? null : editing;
  const existing = current ? connectionEndpoints(current) : [];
  // 价格页地址由服务端下发（agnesPricingUrls），前端不写死公网链接。
  const general = useQuery({ queryKey: ['settings-general'], queryFn: getGeneral });

  const openEditor = (connection: ConnectionView | 'new') => {
    form.resetFields();
    form.setFieldsValue(connection === 'new' ? { endpoints: [{ catalogPath: CATALOG_DEFAULT }] } : {
      name: connection.name,
      endpoints: connectionEndpoints(connection).map(({ baseURL, catalogPath }) => ({ baseURL, catalogPath })),
    });
    setEditing(connection);
  };
  const closeEditor = () => {
    form.resetFields();
    setEditing(null);
  };
  const refresh = (id: string, connection?: ConnectionView) => {
    qc.setQueryData<ConnectionView[]>(CONNECTIONS_QUERY_KEY, (old = []) => {
      if (!connection) return old.filter((item) => item.id !== id);
      if (old.some((item) => item.id === id)) return old.map((item) => item.id === id ? connection : item);
      return [...old, connection];
    });
    void qc.invalidateQueries({ queryKey: CONNECTIONS_QUERY_KEY });
    void qc.resetQueries({ queryKey: ['settings-connection-models', id] });
    invalidateAfterSettingsChange(qc);
    onChanged();
  };
  const submit = async (values: ConnectionForm) => {
    // Key 只留在表单和这次请求内，不进入 React Query 的 mutation 缓存。
    const input = connectionInput(values, existing);
    setSaving(true);
    try {
      const saved = current ? await updateConnection(current.id, input) : await createConnection(input);
      refresh(saved.id, saved);
      closeEditor();
      message.success(current ? '连接已保存' : '连接已添加');
    } catch (e) {
      if (e instanceof SettingsApiError && e.field === 'name') {
        form.setFields([{ name: 'name', errors: [errorText(e)] }]);
      } else {
        message.error(errorText(e));
      }
    } finally {
      setSaving(false);
    }
  };
  const remove = useMutation({
    mutationFn: deleteConnection,
    onSuccess: (_, id) => {
      refresh(id);
      message.success('连接已删除');
    },
    onError: (e) => message.error(e instanceof SettingsApiError && e.status === 409
      ? '此连接正在被模型使用，请先在模型中更换或解除绑定。'
      : errorText(e)),
  });

  return (
    <Card title="API 连接" extra={<Space wrap>
      <Button onClick={() => setAgnes('cn')}>配置 Agnes</Button>
      <Button onClick={() => openEditor('new')}>添加 API 连接</Button>
    </Space>}>
      <Typography.Paragraph type="secondary">每个连接可保存多个上游地址，每个地址可保存多把 Key。支持模型目录的连接可直接导入。</Typography.Paragraph>
      {error && <Alert type="error" showIcon message="读取 API 连接失败" description={errorText(error)}
        action={<Button size="small" onClick={onRetry}>重试</Button>} style={{ marginBottom: 12 }} />}
      <Table<ConnectionView> rowKey="id" loading={loading} size="small" dataSource={connections} locale={{ emptyText: '尚未添加 API 连接' }}
        pagination={connections.length > 5 ? { pageSize: 5, hideOnSinglePage: true } : false}
        columns={[
          {
            title: '连接',
            render: (_, item) => <Space direction="vertical" size={2}>
              <Typography.Text strong>{item.name}</Typography.Text>
              {item.preset && <Tag color={item.freeTrialConfirmed ? 'success' : 'warning'}>
                {item.freeTrialConfirmed ? '已确认免费试用' : '待确认免费试用'}
              </Tag>}
              {connectionEndpoints(item).map((endpoint) => <Typography.Text key={endpoint.baseURL} type="secondary" style={{ overflowWrap: 'anywhere' }}>
                {endpoint.baseURL}{!item.preset && ` · 目录 ${endpoint.catalogPath}`} · {endpoint.apiKeysMasked.length} 个 Key
              </Typography.Text>)}
            </Space>,
          },
          {
            title: '操作', width: 244,
            render: (_, item) => <Space wrap>
              {!item.preset && <Button size="small" onClick={() => onImport(item.id)}>从目录导入</Button>}
              <Button size="small" onClick={() => item.preset ? setAgnes(item.preset === 'agnes-cn' ? 'cn' : 'international') : openEditor(item)}>
                {item.preset ? '编辑 Agnes' : '编辑连接'}
              </Button>
              <Popconfirm title="删除此 API 连接？" okText="删除" cancelText="取消" onConfirm={() => remove.mutate(item.id)}>
                <Button size="small" danger loading={remove.isPending && remove.variables === item.id} disabled={remove.isPending}>删除连接</Button>
              </Popconfirm>
            </Space>,
          },
        ]} />
      <Drawer width={620} open={editing !== null} onClose={() => { if (!saving) closeEditor(); }}
        maskClosable={false} keyboard={false} destroyOnHidden title={current ? `编辑连接：${current.name}` : '添加 API 连接'}
        extra={<Button type="primary" onClick={() => form.submit()} loading={saving}>保存连接</Button>}>
        <Form form={form} name="api-connection" layout="vertical" onFinish={submit} disabled={saving}>
          <Form.Item name="name" label="连接名称" rules={[{ required: true, whitespace: true, message: '请填写连接名称' }]}>
            <Input maxLength={64} />
          </Form.Item>
          <ConnectionEndpointsFields existing={existing} />
        </Form>
      </Drawer>
      {agnes && <AgnesConnectionDrawer initialRegion={agnes} connections={connections} pricingUrls={general.data?.agnesPricingUrls}
        onClose={() => setAgnes(null)} onSaved={(saved) => refresh(saved.id, saved)} />}
    </Card>
  );
}
