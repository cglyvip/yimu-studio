import { Form, Input } from 'antd';
import type { CustomModelProtocol, ModelType, ModelView, UISchema } from '../api';

/** 视频上游没有统一的 OpenAI 兼容协议，内置几种确定能用的官方协议供选择。 */
export type VideoProtocolPresetId = 'agnes-video-text' | 'agnes-video-keyframe' | 'agnes-video-reference';

export const FISH_AUDIO_TTS = 'fish-audio-tts' as const;
export const FISH_AUDIO_FREE_MODELS = ['s3-pro-free', 's2.1-pro-free'] as const;

export type ModelProtocolChoice = 'openai' | 'custom' | VideoProtocolPresetId | typeof FISH_AUDIO_TTS | number;

export function fishAudioProtocol(referenceId?: string): CustomModelProtocol {
  const voice = referenceId?.trim();
  return {
    basePath: '/v1/tts',
    requestTemplate: {
      $protocol: FISH_AUDIO_TTS,
      text: '{{prompt}}',
      format: 'mp3',
      ...(voice ? { reference_id: voice } : {}),
    },
  };
}

const OPENAI_PROTOCOLS: Partial<Record<ModelType, string>> = {
  text: 'OpenAI 兼容 · 文本对话',
  image: 'OpenAI 兼容 · 图片生成',
  audio: 'OpenAI 兼容 · 语音合成',
};

export interface ProtocolPreset {
  value: VideoProtocolPresetId;
  label: string;
  /** 请求模板里的 model / 查询里的 model_name 会换成上游 Model ID，导入时才知道。 */
  build: (wireId: string) => Required<Pick<CustomModelProtocol, 'basePath' | 'requestTemplate'>> & CustomModelProtocol;
}

// Agnes 官方文档：创建 POST /v1/videos（basePath=/v1/videos），查询 GET /agnesapi?video_id=&model_name=
// （路径挂在域名根下，不走 /v1 前缀）。seconds 取 "4"–"12" 字符串，n 固定 1。
const AGNES_VIDEO_UI: UISchema = {
  duration: {
    label: '时长', default: 5,
    options: [4, 5, 6, 7, 8, 9, 10, 11, 12].map((value) => ({ label: `${value} 秒`, value })),
  },
  size: {
    label: '清晰度', default: '720P',
    options: ['720P', '1080P', '1K', '2K'].map((value) => ({ label: value, value })),
  },
  ratio: {
    label: '比例', default: '16:9',
    options: ['21:9', '16:9', '4:3', '1:1', '3:4', '9:16'].map((value) => ({ label: value, value })),
  },
};

// 节点默认自动判定模式，三种入口共用同一模板，由服务端按已校验模式筛选媒体字段。
function agnesVideoProtocol(wireId: string) {
  return {
    basePath: '/v1/videos',
    requestTemplate: {
      model: wireId,
      mode: '{{mode}}',
      prompt: '{{prompt}}',
      seconds: { $if: 'duration', $then: '{{duration}}', $else: '5' },
      size: { $if: 'size', $then: '{{size}}', $else: '720P' },
      aspect_ratio: { $if: 'ratio', $then: '{{ratio}}', $else: '16:9' },
      n: 1,
      first_frame: '{{images[0]}}',
      last_frame: '{{images[1]}}',
      images: '{{images}}',
      videos: '{{videos}}',
      audios: '{{audios}}',
    } as Record<string, unknown>,
    pollingTemplate: {
      method: 'GET',
      path: `/agnesapi?video_id={{task_id}}&model_name=${encodeURIComponent(wireId)}`,
      taskIdField: 'video_id',
      statusField: 'status',
      completedValue: 'completed',
      failedValue: 'failed',
      urlField: 'url',
      interval: 5,
      maxWait: 1800,
    } as Record<string, unknown>,
    uiSchema: {
      ...AGNES_VIDEO_UI,
      size: {
        ...AGNES_VIDEO_UI.size,
        options: (wireId === 'agnes-video-2.5-flash' ? ['720P'] : ['720P', '1080P', '1K', '2K'])
          .map((value) => ({ label: value, value })),
      },
    },
  };
}

export const VIDEO_PROTOCOL_PRESETS: ProtocolPreset[] = [
  {
    value: 'agnes-video-text',
    label: 'Agnes Video · 文生视频（官方异步接口）',
    build: (wireId) => agnesVideoProtocol(wireId),
  },
  {
    value: 'agnes-video-keyframe',
    label: 'Agnes Video · 首尾帧控制（keyframe 模式）',
    build: (wireId) => agnesVideoProtocol(wireId),
  },
  {
    value: 'agnes-video-reference',
    label: 'Agnes Video · 多模态参考（reference 模式）',
    build: (wireId) => agnesVideoProtocol(wireId),
  },
];

export function videoProtocolPreset(value: ModelProtocolChoice | undefined): ProtocolPreset | undefined {
  return typeof value === 'string' ? VIDEO_PROTOCOL_PRESETS.find((preset) => preset.value === value) : undefined;
}

export function protocolOptions(type: ModelType, models: ModelView[], allowCustom = false) {
  const standard = OPENAI_PROTOCOLS[type];
  return [
    ...(standard ? [{ value: 'openai' as const, label: standard }] : []),
    ...(type === 'video' ? VIDEO_PROTOCOL_PRESETS.map((preset) => ({ value: preset.value, label: preset.label })) : []),
    // Fish Audio 使用手动添加，不通过 OpenAI 风格的模型目录导入。
    ...(type === 'audio' && allowCustom ? [{ value: FISH_AUDIO_TTS, label: 'Fish Audio · 免费语音合成' }] : []),
    ...models.filter((m) => m.type === type).map((m) => ({ value: m.id, label: `${m.name} · ${m.upstreamModelId || m.modelId}` })),
    ...(allowCustom ? [{ value: 'custom' as const, label: '手动配置接口' }] : []),
  ];
}

export interface ProtocolFormValues {
  basePath?: string;
  requestTemplate?: string;
  pollingTemplate?: string;
  uiSchema?: string;
}

function readJsonObject(value: string | undefined, allowNull: true): Record<string, unknown> | null | undefined;
function readJsonObject(value: string | undefined, allowNull: false): Record<string, unknown> | undefined;
function readJsonObject(value: string | undefined, allowNull: boolean): Record<string, unknown> | null | undefined {
  const raw = value?.trim();
  if (!raw) return undefined;
  const parsed: unknown = JSON.parse(raw);
  if (parsed === null && allowNull) return null;
  if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) throw new Error('请填写 JSON 对象');
  return parsed as Record<string, unknown>;
}

export function formToProtocol(values: ProtocolFormValues, original?: ModelView): CustomModelProtocol {
  const result: CustomModelProtocol = {};
  const path = values.basePath?.trim();
  const request = readJsonObject(values.requestTemplate, false);
  const polling = readJsonObject(values.pollingTemplate, true);
  const schema = readJsonObject(values.uiSchema, true) as UISchema | null | undefined;
  if (path && path !== original?.basePath) result.basePath = path;
  if (request !== undefined && JSON.stringify(request) !== JSON.stringify(original?.requestTemplate)) result.requestTemplate = request;
  if (polling !== undefined && JSON.stringify(polling) !== JSON.stringify(original?.pollingTemplate)) result.pollingTemplate = polling;
  if (schema !== undefined && JSON.stringify(schema) !== JSON.stringify(original?.uiSchema)) result.uiSchema = schema;
  return result;
}

export function protocolToForm(model: ModelView): ProtocolFormValues {
  const format = (value: unknown) => value == null ? '' : JSON.stringify(value, null, 2);
  return {
    basePath: model.basePath,
    requestTemplate: format(model.requestTemplate),
    pollingTemplate: format(model.pollingTemplate),
    uiSchema: format(model.uiSchema),
  };
}

const JSON_FIELDS = [
  { name: 'requestTemplate', label: '请求模板（JSON）' },
  { name: 'pollingTemplate', label: '轮询模板（JSON）' },
  { name: 'uiSchema', label: '参数定义（JSON）' },
] as const;

export function ModelProtocolFields({ creating = false }: { creating?: boolean }) {
  return (
    <>
      <Form.Item name="basePath" label="请求路径" preserve={!creating}
        extra="填写以 / 开头的接口路径，例如 /v1/video/generations。"
        rules={[{ required: true, whitespace: true, message: '请填写请求路径' }]}>
        <Input autoComplete="off" />
      </Form.Item>
      {JSON_FIELDS.map(({ name, label }) => (
        <Form.Item key={name} name={name} label={label} preserve={!creating}
          extra={name !== 'requestTemplate' ? '可选。输入 null 清空。' : undefined}
          rules={[
            { required: name === 'requestTemplate', whitespace: true, message: '请填写请求模板' },
            { validator: async (_, value?: string) => {
              try {
                if (name === 'requestTemplate') readJsonObject(value, false);
                else readJsonObject(value, true);
              } catch {
                throw new Error(name === 'requestTemplate' ? '请填写有效的 JSON 对象' : '请填写有效的 JSON 对象或 null');
              }
            } },
          ]}>
          <Input.TextArea rows={3} spellCheck={false} />
        </Form.Item>
      ))}
    </>
  );
}
