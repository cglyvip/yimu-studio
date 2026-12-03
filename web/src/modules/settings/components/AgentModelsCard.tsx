import { useEffect, useMemo, useRef, useState } from 'react';
import { App as AntApp, Button, Card, InputNumber, Select, Space, Typography } from 'antd';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { errorText, getAgentModels, updateAgentModels, type AgentModelRole, type AgentModelRoleConfig, type AgentModelRoleUpdate, type ModelView } from '../api';
import { invalidateAfterSettingsChange } from '../invalidate';

const ROLES: { role: AgentModelRole; label: string; description: string }[] = [
  { role: 'planner', label: '画布 Agent 主模型', description: '负责理解任务并规划画布操作。' },
  { role: 'subagent_vision', label: '视觉子 Agent', description: '处理图像理解与视觉相关任务。' },
  { role: 'subagent_video', label: '视频子 Agent', description: '处理视频理解与视频相关任务。' },
  { role: 'subagent_audio', label: '音频子 Agent', description: '处理音频理解与音频相关任务。' },
  { role: 'utility', label: '轻量工具 Agent', description: '处理轻量文本工具任务。' },
];

type RoleDraft = { modelId: string | null; temperature: number | null; maxOutputTokens: number | null };
type Drafts = Record<AgentModelRole, RoleDraft>;

function normalize(roles: AgentModelRoleConfig[] | undefined): Drafts {
  const byRole = new Map((roles ?? []).map((item) => [item.role, item]));
  return Object.fromEntries(ROLES.map(({ role }) => {
    const item = byRole.get(role);
    return [role, {
      modelId: item?.modelId ?? null,
      temperature: item?.temperature ?? null,
      maxOutputTokens: item?.maxOutputTokens ?? null,
    }];
  })) as Drafts;
}

export function AgentModelsCard({ models }: { models: ModelView[] }) {
  const { message } = AntApp.useApp();
  const qc = useQueryClient();
  const query = useQuery({ queryKey: ['settings-agent-models'], queryFn: getAgentModels });
  const [drafts, setDrafts] = useState<Drafts>(() => normalize(undefined));
  const dirtyRoles = useRef(new Set<AgentModelRole>());
  useEffect(() => {
    if (!query.data) return;
    const fresh = normalize(query.data.roles);
    // 保存和后台刷新只同步未编辑的角色，避免覆盖其他角色的草稿。
    setDrafts((current) => Object.fromEntries(ROLES.map(({ role }) => [
      role, dirtyRoles.current.has(role) ? current[role] : fresh[role],
    ])) as Drafts);
  }, [query.data]);

  const textModels = useMemo(() => models.filter((model) => model.type === 'text' && model.enabled), [models]);
  const optionsFor = (role: AgentModelRole) => {
    const selected = drafts[role]?.modelId;
    const options = [{ value: '', label: '未配置' }, ...textModels.map((model) => ({ value: model.modelId, label: `${model.name} · ${model.modelId}` }))];
    if (selected && !options.some((option) => option.value === selected)) {
      options.unshift({ value: selected, label: `${selected}（当前不可用）` });
    }
    return options;
  };

  const save = useMutation({
    mutationFn: (role: AgentModelRole) => {
      const draft = drafts[role];
      const before = normalize(query.data?.roles)[role];
      const update: AgentModelRoleUpdate = { role, modelId: draft.modelId };
      // 数值留空/遗漏只表示保留；不能伪装成“恢复默认”。
      if (draft.temperature !== null && draft.temperature !== before.temperature) update.temperature = draft.temperature;
      if (draft.maxOutputTokens !== null && draft.maxOutputTokens !== before.maxOutputTokens) update.maxOutputTokens = draft.maxOutputTokens;
      return updateAgentModels({ roles: [update] });
    },
    onSuccess: (result, role) => {
      dirtyRoles.current.delete(role);
      setDrafts((current) => ({ ...current, [role]: normalize(result.roles)[role] }));
      qc.setQueryData(['settings-agent-models'], result);
      invalidateAfterSettingsChange(qc);
      message.success('Agent 角色配置已保存');
    },
    onError: (error) => message.error(errorText(error)),
  });

  const updateDraft = (role: AgentModelRole, patch: Partial<RoleDraft>) => {
    dirtyRoles.current.add(role);
    setDrafts((current) => ({ ...current, [role]: { ...current[role], ...patch } }));
  };

  return (
    <Card title="Agent 角色模型">
      <Typography.Paragraph type="secondary">
        为不同 Agent 角色选择本地已启用的文本模型。画布 Agent 面板顶部的「新对话」下拉是会话列表，不是模型切换；要在此处切换主模型，请选择「画布 Agent 主模型」并点保存。未绑定主模型时 Agent 无法回复。参数按角色保存，清空绑定后暂不显示，重新绑定该角色会沿用上次设置。温度和输出上限留空表示保持已有值，不会重置。
      </Typography.Paragraph>
      {query.isError && <Typography.Text type="danger">读取 Agent 配置失败：{errorText(query.error)}</Typography.Text>}
      <Space direction="vertical" size={16} style={{ width: '100%' }}>
        {ROLES.map(({ role, label, description }) => {
          const draft = drafts[role];
          return (
            <div key={role} style={{ display: 'grid', gridTemplateColumns: 'minmax(220px, 1fr) minmax(220px, 1.5fr) 130px 150px auto', gap: 12, alignItems: 'center' }}>
              <div>
                <Typography.Text strong>{label}</Typography.Text>
                <br />
                <Typography.Text type="secondary">{description}</Typography.Text>
              </div>
              <Select
                aria-label={`${label}模型`}
                value={draft.modelId ?? ''}
                disabled={query.isLoading || query.isError || save.isPending}
                allowClear
                placeholder="未配置"
                options={optionsFor(role)}
                loading={query.isLoading}
                onChange={(modelId: string | undefined) => updateDraft(role, { modelId: modelId || null })}
              />
              <InputNumber
                aria-label={`${label}温度`}
                value={draft.temperature}
                min={0}
                max={2}
                step={0.1}
                placeholder="默认温度"
                style={{ width: '100%' }}
                onChange={(temperature) => updateDraft(role, { temperature })}
              />
              <InputNumber
                aria-label={`${label}最大输出 token`}
                value={draft.maxOutputTokens}
                min={1}
                max={1000000}
                placeholder="默认输出上限"
                style={{ width: '100%' }}
                onChange={(maxOutputTokens) => updateDraft(role, { maxOutputTokens })}
              />
              <Button
                type="primary"
                disabled={query.isLoading || query.isError}
                loading={save.isPending && save.variables === role}
                onClick={() => save.mutate(role)}
              >保存</Button>
            </div>
          );
        })}
      </Space>
    </Card>
  );
}
