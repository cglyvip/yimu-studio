import { useEffect, useState } from 'react';
import { Alert, App as AntApp, Button, Card, Form, Input, Space, Switch, Tag, Typography } from 'antd';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  errorText,
  getImageHost,
  saveImageHost,
  testImageHost,
  type ImageHostInput,
  type ImageHostProbeResult,
} from '../api';

const QUERY_KEY = ['settings-image-host'];

interface FormValues {
  enabled: boolean;
  endpoint: string;
  apiKey: string;
  expiration: string;
}

/** 上传地址必须指向 Chevereto 官方上传接口，避免把 Key 发到任意站点。 */
function endpointError(endpoint: string): string | undefined {
  const raw = endpoint.trim();
  if (!raw) return '启用图床后请填写上传接口，例如 你的图床域名/api/1/upload';
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    return '上传接口必须是完整的 HTTPS 地址，例如 你的图床域名/api/1/upload';
  }
  if (url.protocol !== 'https:') return '上传接口必须是完整的 HTTPS 地址（不要使用 http://）';
  if (url.username || url.password) return '上传接口不能包含用户名或密码';
  if (url.search || url.hash) return '上传接口不能带查询参数或锚点，请直接填写 …/api/1/upload';
  if (url.pathname.replace(/\/+$/, '') !== '/api/1/upload') return '上传接口必须是完整的 HTTPS 地址，路径为 /api/1/upload';
  return undefined;
}

/** Chevereto 图床：把本地参考图片换成公网 HTTPS 地址，音视频仍走对象存储。 */
export function ImageHostCard() {
  const { message, modal } = AntApp.useApp();
  const qc = useQueryClient();
  const q = useQuery({ queryKey: QUERY_KEY, queryFn: getImageHost });
  const [form] = Form.useForm<FormValues>();
  const [probe, setProbe] = useState<ImageHostProbeResult | null>(null);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);

  const view = q.data;

  useEffect(() => {
    if (!view) return;
    // Key 不回显：服务端只返回 hasApiKey，输入框始终从空开始，留空表示沿用。
    form.setFieldsValue({
      enabled: view.enabled,
      endpoint: view.endpoint,
      apiKey: '',
      expiration: view.expiration,
    });
  }, [view, form]);

  const values = (): ImageHostInput => {
    const f = form.getFieldsValue();
    return {
      enabled: !!f.enabled,
      endpoint: (f.endpoint ?? '').trim(),
      apiKey: f.apiKey ?? '',
      expiration: (f.expiration ?? '').trim(),
    };
  };

  /** 提交前在本地拦一次明显的错误；服务端仍会做权威校验。 */
  function validate(v: ImageHostInput): string | undefined {
    if (!v.enabled) return undefined;
    const bad = endpointError(v.endpoint);
    if (bad) return bad;
    const changed = v.endpoint !== (view?.endpoint ?? '');
    const savedKey = !!view?.hasApiKey;
    if ((changed || !savedKey) && !v.apiKey?.trim()) {
      return changed ? '更换上传接口后请重新填写 API Key，避免把旧 Key 发到新站点' : '请填写图床的 API Key';
    }
    return undefined;
  }

  async function handleSave() {
    const v = values();
    const bad = validate(v);
    if (bad) {
      setProbe({ ok: false, message: bad });
      return;
    }
    setSaving(true);
    try {
      const saved = await saveImageHost(v);
      qc.setQueryData(QUERY_KEY, saved);
      form.setFieldsValue({ apiKey: '' });
      setProbe(null);
      message.success('图床配置已保存');
    } catch (e) {
      setProbe({ ok: false, message: errorText(e) });
    } finally {
      setSaving(false);
    }
  }

  async function runTest() {
    const v = values();
    const bad = validate(v);
    if (bad) {
      setProbe({ ok: false, message: bad });
      return;
    }
    setTesting(true);
    setProbe(null);
    try {
      const result = await testImageHost(v);
      setProbe(result);
    } catch (e) {
      setProbe({ ok: false, message: errorText(e) });
    } finally {
      setTesting(false);
    }
  }

  function confirmTest() {
    modal.confirm({
      title: '测试上传',
      content: '会向所填图床上传一张小测试图片（1×1 PNG），用于确认地址与 Key 可用。这张图片会留在图床里（设置了过期时间的话会按图床规则过期），不会保存本次填写的配置。',
      okText: '确认上传',
      cancelText: '取消',
      onOk: () => runTest(),
    });
  }

  const error = q.isError ? errorText(q.error) : undefined;

  return (
    <Card
      title="图床（参考图片）"
      extra={view ? (view.enabled ? <Tag color="green">已启用</Tag> : <Tag>未启用</Tag>) : null}
    >
      <Typography.Paragraph type="secondary">
        Chevereto 图床只用于把本地参考图片换成公网 HTTPS 地址交给模型；不支持音频和视频（它们仍需要对象存储）。
        图片将成为公网可访问的链接，请自行评估内容风险，并给图床设置合理的过期策略。
      </Typography.Paragraph>
      {error && (
        <Alert style={{ marginBottom: 12 }} showIcon type="error" message={error} />
      )}
      <Form form={form} layout="vertical" initialValues={{ enabled: false, endpoint: '', apiKey: '', expiration: '' }}>
        <Form.Item label="启用图床" name="enabled" valuePropName="checked">
          <Switch />
        </Form.Item>
        <Form.Item label="上传接口" name="endpoint">
          <Input placeholder="你的图床域名/api/1/upload" autoComplete="off" />
        </Form.Item>
        <Form.Item label="API Key" name="apiKey">
          <Input.Password
            autoComplete="new-password"
            placeholder={view?.hasApiKey ? '已保存，留空保留原 Key' : '图床用户设置里的 API Key'}
          />
        </Form.Item>
        <Form.Item label="过期时间" name="expiration">
          <Input placeholder="可选，如 P1D；留空表示按图床默认" autoComplete="off" />
        </Form.Item>
      </Form>
      {probe && (
        <Alert
          style={{ marginBottom: 12 }}
          showIcon
          type={probe.ok ? 'success' : 'error'}
          message={probe.message}
          description={probe.ok && probe.url ? probe.url : undefined}
        />
      )}
      <Space>
        {q.isError && <Button autoInsertSpace={false} onClick={() => q.refetch()}>重试</Button>}
        <Button onClick={confirmTest} loading={testing} disabled={q.isError}>测试上传</Button>
        <Button type="primary" onClick={() => void handleSave()} loading={saving} disabled={q.isError}>保存</Button>
      </Space>
    </Card>
  );
}
