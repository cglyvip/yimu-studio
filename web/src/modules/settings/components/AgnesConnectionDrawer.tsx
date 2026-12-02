import { useState } from 'react';
import { Alert, App as AntApp, Button, Checkbox, Drawer, Form, Input, Select, Space, Typography } from 'antd';
import { openExternal } from '@/shared/openExternal';
import { connectionEndpoints, errorText, saveAgnesConnection, type AgnesRegion, type ConnectionView } from '../api';
import { KEY_OPTIONS, parseKeys, type KeyMode } from './ConnectionEndpointsFields';

const REGIONS: Array<{ label: string; value: AgnesRegion }> = [
  { label: '中国站', value: 'cn' }, { label: '国际站', value: 'international' },
];

interface Props {
  initialRegion: AgnesRegion;
  connections: ConnectionView[];
  pricingUrls?: Partial<Record<AgnesRegion, string>>;
  onClose: () => void;
  onSaved: (saved: ConnectionView) => void;
}

export function AgnesConnectionDrawer({ initialRegion, connections, pricingUrls, onClose, onSaved }: Props) {
  const { message } = AntApp.useApp();
  const [region, setRegion] = useState(initialRegion);
  const current = connections.find((connection) => connection.preset === `agnes-${region}`);
  const masks = current ? connectionEndpoints(current).flatMap((endpoint) => endpoint.apiKeysMasked) : [];
  const [keyMode, setKeyMode] = useState<KeyMode>('keep');
  const [keys, setKeys] = useState('');
  const [confirmation, setConfirmation] = useState<boolean>();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string>();
  const mode = current && masks.length ? keyMode : 'replace';
  const confirmed = confirmation ?? (mode === 'keep' && !!current?.freeTrialConfirmed);
  const pricingUrl = pricingUrls?.[region];

  const save = async () => {
    const apiKeys = mode === 'keep' ? [] : parseKeys(keys);
    if (mode !== 'keep' && !apiKeys.length) {
      setError('请至少填写一个 API Key');
      return;
    }
    setSaving(true);
    setError(undefined);
    try {
      const saved = await saveAgnesConnection({
        region,
        ...(apiKeys.length > 0 && { apiKeys, replaceKeys: mode === 'replace' && !!current }),
        // 后端缺省为 false；保留已有 Key 时也必须发送当前确认状态。
        freeTrialConfirmed: confirmed,
      });
      setKeys('');
      onSaved(saved);
      message.success('Agnes 配置已保存');
      onClose();
    } catch (e) {
      setError(errorText(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Drawer width={580} open title="配置 Agnes" maskClosable={false} keyboard={false}
      onClose={() => { if (!saving) { setKeys(''); onClose(); } }}
      extra={<Button type="primary" onClick={() => void save()} loading={saving}>保存 Agnes 配置</Button>}>
      <Form layout="vertical" disabled={saving}>
        <Form.Item label="Agnes 地区">
          <Select aria-label="Agnes 地区" options={REGIONS} value={region} onChange={(next: AgnesRegion) => {
            setRegion(next); setKeyMode('keep'); setKeys(''); setConfirmation(undefined); setError(undefined);
          }} />
        </Form.Item>
        <Typography.Paragraph>
          保存后为此地区配置三个模型：agnes-3.0-flash、agnes-image-2.5-flash、agnes-video-2.5-flash。
        </Typography.Paragraph>
        {current && masks.length > 0 && <>
          <Typography.Paragraph type="secondary" style={{ overflowWrap: 'anywhere' }}>已保存 {masks.length} 个 Key · {masks.join('，')}</Typography.Paragraph>
          <Form.Item label="Agnes Key 更新方式">
            <Select aria-label="Agnes Key 更新方式" options={KEY_OPTIONS} value={keyMode} onChange={(next: KeyMode) => {
              setKeyMode(next); setKeys(''); setConfirmation(undefined); setError(undefined);
            }} />
          </Form.Item>
        </>}
        {mode !== 'keep' && <Form.Item label="Agnes API Key" extra="每行填写一个 Key。">
          <Input.TextArea aria-label="Agnes API Key" rows={3} value={keys} autoComplete="off" spellCheck={false}
            onChange={(event) => { setKeys(event.target.value); setConfirmation(undefined); }} />
        </Form.Item>}
        <Space direction="vertical" size={12}>
          <Alert type={confirmed ? 'success' : 'warning'} showIcon
            message={confirmed ? '已确认免费试用资格' : '确认免费试用资格后才可运行 Agnes 模型'}
            description="请在该地区控制台核对每个 Key 所属账户的档位和这三个模型的实际价格。更换或追加 Key 后需要重新确认。" />
          {pricingUrl && <Button type="link" href={pricingUrl} style={{ paddingInline: 0 }} onClick={(event) => {
            event.preventDefault();
            void openExternal(pricingUrl).catch((e) => message.error(errorText(e)));
          }}>查看此地区 Agnes 定价</Button>}
          <Checkbox checked={confirmed} disabled={saving} onChange={(event) => setConfirmation(event.target.checked)}>
            我已在控制台确认本次配置中每个 Key 所属账户均为 default 免费试用，且上述三个模型的实际价格均为 0。
          </Checkbox>
          {error && <Alert type="error" showIcon message={error} />}
        </Space>
      </Form>
    </Drawer>
  );
}
