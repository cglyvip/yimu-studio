import { useState } from 'react';
import { Check, ChevronDown } from 'lucide-react';
import type { ModelView } from '@/modules/settings/api';

interface AgentModelSelectorProps {
  models: ModelView[];
  selectedModelId: string | null;
  selectedModelName?: string;
  loading: boolean;
  saving: boolean;
  error: string | null;
  onSelect: (modelId: string) => void;
  onRetry: () => void;
}

export function AgentModelSelector({ models, selectedModelId, selectedModelName, loading, saving, error, onSelect, onRetry }: AgentModelSelectorProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const available = models.filter((model) => model.type === 'text' && model.enabled);
  return (
    <div className="relative shrink-0">
      <button
        type="button"
        aria-label="Agent 主模型"
        title={error ? `模型配置读取失败：${error}` : '切换 Agent 主模型'}
        disabled={loading || saving}
        onClick={() => setMenuOpen((value) => !value)}
        className="flex max-w-32 items-center gap-1 rounded border border-input bg-popover px-2 py-1 text-[10px] text-foreground hover:bg-accent disabled:opacity-50"
      >
        <span className="max-w-24 truncate">{loading ? '加载模型…' : selectedModelName ?? '未配置模型'}</span>
        <ChevronDown size={11} />
      </button>
      {menuOpen && <>
      <div className="fixed inset-0 z-10" onClick={() => setMenuOpen(false)} />
      <div className="absolute right-0 top-full z-20 mt-1 max-h-64 w-64 overflow-auto rounded border border-input bg-popover shadow-xl">
        <div className="border-b border-border px-3 py-2 text-[10px] text-muted-foreground">Agent 主模型（已启用文本模型）</div>
        {error && <div className="px-3 py-2 text-xs text-red-400">读取失败：{error}<button type="button" className="ml-2 underline" onClick={onRetry}>重试</button></div>}
        {available.map((model) => (
          <button
            key={model.modelId}
            type="button"
            disabled={saving}
            onClick={() => { setMenuOpen(false); onSelect(model.modelId); }}
            className="flex w-full items-center gap-2 border-0 bg-transparent px-3 py-2 text-left text-xs text-foreground hover:bg-accent disabled:opacity-50"
          >
            <span className="min-w-0 flex-1 truncate">{model.name}</span>
            {model.modelId === selectedModelId && <Check size={12} className="shrink-0 text-blue-400" />}
          </button>
        ))}
        {available.length === 0 && <div className="px-3 py-3 text-xs text-muted-foreground">请先到「设置 → 模型中心」添加并启用一个文本模型。</div>}
      </div>
      </>}
    </div>
  );
}
