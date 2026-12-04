import { Alert, Button, Drawer, Form, Input, Select, Typography } from 'antd';
import type { ConnectionView, ModelCreate, ModelType, ModelView } from '../api';
import { TYPE_OPTIONS } from '../pages/modelForm';
import {
  FISH_AUDIO_FREE_MODELS, FISH_AUDIO_TTS, fishAudioProtocol, formToProtocol, ModelProtocolFields, protocolOptions, videoProtocolPreset,
  type ModelProtocolChoice, type ProtocolFormValues,
} from './ModelProtocolFields';

interface CreateFormValues extends ProtocolFormValues {
  name: string;
  upstreamModelId: string;
  type: ModelType;
  protocol: ModelProtocolChoice;
  connectionId?: string;
  modelId?: string;
  fishReferenceId?: string;
}

interface Props {
  initialType: ModelType;
  initialConnectionId?: string;
  connections: ConnectionView[];
  models: ModelView[];
  saving: boolean;
  onCreate: (input: ModelCreate) => void;
  onClose: () => void;
}

export function ManualModelDrawer({ initialType, initialConnectionId, connections, models, saving, onCreate, onClose }: Props) {
  const [form] = Form.useForm<CreateFormValues>();
  const type = Form.useWatch('type', form) ?? initialType;
  const protocol = Form.useWatch('protocol', form);
  const fishAudio = type === 'audio' && protocol === FISH_AUDIO_TTS;
  const selectedTemplate = typeof protocol === 'number' ? models.find((model) => model.id === protocol) : undefined;
  const selectedPreset = videoProtocolPreset(protocol);
  const submit = (values: CreateFormValues) => {
    const { type, protocol, connectionId } = values;
    const modelId = values.modelId?.trim();
    const preset = videoProtocolPreset(protocol);
    onCreate({
      name: values.name.trim(), type, upstreamModelId: values.upstreamModelId.trim(),
      ...(modelId && { modelId }), ...(connectionId && { connectionId }),
      ...(preset ? preset.build(values.upstreamModelId.trim()) : {}),
      ...(protocol === FISH_AUDIO_TTS && fishAudioProtocol(values.fishReferenceId)),
      ...(typeof protocol === 'number' && { templateId: protocol }),
      ...(protocol === 'custom' && formToProtocol(values)),
    });
  };

  return (
    <Drawer width={640} open onClose={() => { if (!saving) onClose(); }}
      maskClosable={false} keyboard={false} title="新增自定义模型"
      extra={<Button type="primary" onClick={() => form.submit()} loading={saving}>创建模型</Button>}>
      <Alert type="info" showIcon style={{ marginBottom: 16 }} message="请确认类型和上游接口协议，新增模型不会发起生成。" />
      <Form name="manual-model" form={form} layout="vertical" initialValues={{ type: initialType, connectionId: initialConnectionId }} onFinish={submit} disabled={saving}>
        <Form.Item name="connectionId" label="API 连接"
          extra={fishAudio ? '先在 API 连接中配置 https://api.fish.audio；不要在服务地址里填写 /v1/tts。' : '不选连接时使用全局上游，创建后也可在编辑面板设置独立上游。'}
          rules={fishAudio ? [{ required: true, message: '请选择 Fish Audio 的 API 连接' }] : []}>
          <Select allowClear showSearch optionFilterProp="label" placeholder={fishAudio ? '选择 Fish Audio 连接' : '使用全局上游'}
            options={connections.map((item) => ({ value: item.id, label: item.name }))} />
        </Form.Item>
        <Form.Item name="type" label="模型类型" rules={[{ required: true, message: '请选择模型类型' }]}>
          <Select options={TYPE_OPTIONS} onChange={() => form.setFieldValue('protocol', undefined)} />
        </Form.Item>
        <Form.Item name="protocol" label="接口协议" rules={[{ required: true, message: '请选择兼容的接口协议或模板' }]}>
          <Select showSearch optionFilterProp="label" placeholder="选择接口协议或模板" options={protocolOptions(type, models, true)} />
        </Form.Item>
        {selectedTemplate && (
          <Typography.Paragraph type="secondary">
            沿用模板的路径（{selectedTemplate.basePath || '未设置'}）、轮询方式、输入格式和参数定义。请确认目标接口兼容。
          </Typography.Paragraph>
        )}
        {selectedPreset && (
          <Typography.Paragraph type="secondary">
            内置的 {selectedPreset.label}：创建后会用你填的上游 Model ID 生成请求模板和轮询地址。
          </Typography.Paragraph>
        )}
        <Form.Item name="name" label="显示名称" rules={[{ required: true, whitespace: true, message: '请输入显示名称' }, { max: 64 }]}>
          <Input placeholder="例如 我的图像模型" maxLength={64} />
        </Form.Item>
        <Form.Item name="upstreamModelId" label="上游 Model ID"
          extra={fishAudio ? 's2.1-pro-free 是 s3-pro-free 的旧别名。' : undefined}
          rules={[{ required: true, whitespace: true, message: '请输入上游 Model ID' }, ...(fishAudio ? [{
            validator: async (_: unknown, value: string) => {
              if (!FISH_AUDIO_FREE_MODELS.some((id) => id === value)) throw new Error('请选择 Fish Audio 免费模型');
            },
          }] : [])]}>
          {fishAudio ? <Select virtual={false} placeholder="选择免费模型"
            options={FISH_AUDIO_FREE_MODELS.map((id) => ({ value: id, label: id }))} /> :
            <Input autoComplete="off" placeholder="填写准确的上游模型名" />}
        </Form.Item>
        {fishAudio && <Form.Item name="fishReferenceId" label="Fish Audio 音色 ID" preserve={false}
          extra="可选，填 Fish Audio 站内音色的 ID；留空使用默认音色。不需要上传参考音频。">
          <Input autoComplete="off" />
        </Form.Item>}
        <Form.Item name="modelId" label="本地 Model ID" extra="可选。留空会自动生成，用于本机引用模型。"
          rules={[{ validator: async (_, value?: string) => {
            if (value?.trim() && models.some((m) => m.modelId === value.trim())) throw new Error('此本地 Model ID 已存在');
          } }]}>
          <Input autoComplete="off" />
        </Form.Item>
        {protocol === 'custom' && <ModelProtocolFields creating />}
      </Form>
    </Drawer>
  );
}
