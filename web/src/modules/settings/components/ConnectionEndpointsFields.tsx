import { Button, Card, Form, Input, Select, Space, Typography } from 'antd';
import type { ConnectionEndpointView, ConnectionInput } from '../api';

export type KeyMode = 'keep' | 'append' | 'replace';
export const CATALOG_DEFAULT = '/v1/models';
export const KEY_OPTIONS: Array<{ value: KeyMode; label: string }> = [
  { value: 'keep', label: '保留已保存 Key' },
  { value: 'append', label: '追加 Key' },
  { value: 'replace', label: '替换全部 Key' },
];

export function parseKeys(lines: string | undefined): string[] {
  return [...new Set((lines ?? '').split(/\r?\n/).map((line) => line.trim()).filter(Boolean))];
}

interface EndpointForm {
  baseURL: string;
  catalogPath?: string;
  keyMode?: KeyMode;
  keys?: string;
}
export interface ConnectionForm {
  name: string;
  endpoints: EndpointForm[];
}

function savedEndpoint(endpoints: ConnectionEndpointView[], address: string | undefined) {
  const normalized = (address ?? '').trim().replace(/\/+$/, '');
  return endpoints.find((item) => item.baseURL.replace(/\/+$/, '') === normalized);
}

export function connectionInput(values: ConnectionForm, existing: ConnectionEndpointView[]): ConnectionInput {
  return {
    name: values.name.trim(),
    endpoints: values.endpoints.map(({ baseURL, catalogPath, keyMode, keys }) => {
      const input = { baseURL: baseURL.trim(), catalogPath: catalogPath?.trim() || CATALOG_DEFAULT };
      if (!savedEndpoint(existing, baseURL) || keyMode === 'replace') return { ...input, apiKeys: parseKeys(keys) };
      if (keyMode === 'append') return { ...input, appendKeys: parseKeys(keys) };
      return input;
    }),
  };
}

export function ConnectionEndpointsFields({ existing }: { existing: ConnectionEndpointView[] }) {
  return (
    <Form.List name="endpoints">
      {(fields, { add, remove }) => <Space direction="vertical" size={12} style={{ width: '100%' }}>
        {fields.map((field, index) => (
          <Card key={field.key} size="small" title={`地址 ${index + 1}`}
            extra={fields.length > 1 && <Button size="small" danger onClick={() => remove(field.name)}>移除此地址</Button>}>
            <Form.Item name={[field.name, 'baseURL']} label="服务地址"
              rules={[{ required: true, whitespace: true, message: '请填写服务地址' }]}>
              <Input autoComplete="off" placeholder="填写上游服务地址" />
            </Form.Item>
            <Form.Item name={[field.name, 'catalogPath']} label="模型目录路径" extra="从站点根目录算起，留空使用 /v1/models。">
              <Input autoComplete="off" placeholder={CATALOG_DEFAULT} />
            </Form.Item>
            <Form.Item noStyle shouldUpdate>
              {({ getFieldValue }) => {
                const path = ['endpoints', field.name];
                const saved = savedEndpoint(existing, getFieldValue([...path, 'baseURL']));
                const mode: KeyMode = saved ? getFieldValue([...path, 'keyMode']) ?? 'keep' : 'replace';
                return <>
                  {saved && <>
                    <Typography.Paragraph type="secondary" style={{ overflowWrap: 'anywhere' }}>
                      已保存 {saved.apiKeysMasked.length} 个 Key · {saved.apiKeysMasked.join('，')}
                    </Typography.Paragraph>
                    <Form.Item name={[field.name, 'keyMode']} label="Key 更新方式" initialValue="keep">
                      <Select options={KEY_OPTIONS} />
                    </Form.Item>
                  </>}
                  {mode !== 'keep' && <Form.Item name={[field.name, 'keys']} label="连接 API Key" preserve={false} extra="每行填写一个 Key。"
                    rules={[{ validator: (_, value: string | undefined) => parseKeys(value).length ? Promise.resolve() : Promise.reject(new Error('请至少填写一个 API Key')) }]}>
                    <Input.TextArea rows={3} autoComplete="off" spellCheck={false} />
                  </Form.Item>}
                </>;
              }}
            </Form.Item>
          </Card>
        ))}
        <Button onClick={() => add({ catalogPath: CATALOG_DEFAULT, keyMode: 'keep' })}>添加服务地址</Button>
      </Space>}
    </Form.List>
  );
}
