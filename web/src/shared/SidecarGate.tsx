// 所有依赖本地服务的界面都包在 SidecarGate 里：
// 启动中显示等待；失败显示原因和“重试”；就绪后把 info 交给子组件。
// 数据目录可能是失败原因时（用的是自定义目录，或目录配置读不出来），再给一个“改用默认数据目录”的退路，
// 否则外接盘丢失 / 没有写权限时用户会被永远卡在失败页（设置页也在 Gate 里面，进不去）。
// sidecar 重启后端口会变，子树以端口为 key 重新挂载，避免继续用旧地址。
import { Fragment, useEffect, useReducer, useState, type FormEvent, type ReactNode } from 'react';
import {
  DataDirSwitchError,
  NotTauriError,
  getDataDir,
  getServerInfo,
  getSidecarStatus,
  onSidecarStatus,
  restartSidecar,
  saveWebSessionToken,
  switchToDefaultDataDir,
  webModeAvailable,
  type ServerInfo,
} from './server';
import { gateReducer, initialGateState, isDataDirBusy, offerDefaultDataDir, startingMessage, type DataDirProbe } from './gateState';

export function SidecarGate({ children }: { children: (info: ServerInfo) => ReactNode }) {
  const [state, dispatch] = useReducer(gateReducer, initialGateState);
  const [dataDir, setDataDir] = useState<DataDirProbe | null>(null);
  const [fallbackError, setFallbackError] = useState<string | null>(null);
  // 服务器模式下“还没登录”和“sidecar 崩了”是两回事：只有前者给登录页。
  const [needsWebLogin, setNeedsWebLogin] = useState(false);

  useEffect(() => {
    let unlisten: (() => void) | undefined;
    let disposed = false;
    void onSidecarStatus((status) => dispatch({ type: 'status', status })).then((u) => {
      if (disposed) u();
      else unlisten = u;
    });
    // 迁移数据目录在窗口出现前就开始了，migrating 事件可能早于上面的订阅：挂载时主动问一次。
    getSidecarStatus().then(
      (status) => {
        if (!disposed && status.status === 'migrating') dispatch({ type: 'status', status });
      },
      () => undefined,
    );
    return () => {
      disposed = true;
      unlisten?.();
    };
  }, []);

  useEffect(() => {
    if (state.view.kind !== 'starting') return;
    const epoch = state.epoch;
    getServerInfo().then(
      (info) => {
        setNeedsWebLogin(false);
        dispatch({ type: 'info', epoch, info });
      },
      (e) => {
        const notTauri = e instanceof NotTauriError;
        setNeedsWebLogin(notTauri && webModeAvailable());
        dispatch({ type: 'error', epoch, reason: notTauri ? e.message : String(e) });
      },
    );
  }, [state.epoch, state.view.kind]);

  // 每次进入失败页都重新查一次数据目录，决定要不要显示“改用默认数据目录”
  useEffect(() => {
    if (state.view.kind !== 'failed') return;
    let stale = false;
    setDataDir(null);
    getDataDir().then(
      (info) => !stale && setDataDir({ ok: true, info }),
      () => !stale && setDataDir({ ok: false }),
    );
    return () => {
      stale = true;
    };
  }, [state.epoch, state.view.kind]);

  const switchDefault = () => {
    setFallbackError(null);
    // 配置切换失败时 sidecar 没有重启，原因显示在按钮下方；重启失败的原因由失败页本身显示，不重复
    // 不在这里切到“启动中”：配置写好之前 server_info 仍会返回旧的失败原因。重启开始时壳会发 starting 事件。
    switchToDefaultDataDir().catch((e) => {
      if (e instanceof DataDirSwitchError) setFallbackError(e.message);
    });
  };

  const retry = () => {
    setFallbackError(null);
    // 先发起重启（写入缓存），再切到“启动中”让组件等待新的 info
    void restartSidecar().catch(() => undefined);
    dispatch({ type: 'status', status: { status: 'starting' } });
  };

  if (state.view.kind === 'starting') {
    const themed = 'bg-background text-foreground';
    const style = { padding: 24, minHeight: '100vh' } as const;
    return <div className={themed} style={style}>{startingMessage(state.view)}</div>;
  }
  if (state.view.kind === 'failed') {
    // 服务器模式：页面是 sidecar 自己发的，失败只可能是还没登录 / 令牌不对，给登录入口而不是"本地服务未启动"。
    if (needsWebLogin) return <ServerLogin reason={state.view.reason} />;
    return (
      <div className="bg-background text-foreground" style={{ padding: 24, minHeight: '100vh' }}>
        <h2>本地服务未启动</h2>
        <pre style={{ whiteSpace: 'pre-wrap', color: '#f88', userSelect: 'text' }}>{state.view.reason}</pre>
        <button onClick={retry}>重试</button>
        {/* 上一个窗口仍在关闭：稍后点“重试”即可，切换数据目录没有意义 */}
        {dataDir && offerDefaultDataDir(dataDir) && !isDataDirBusy(state.view.reason) && (
          <div style={{ marginTop: 16 }}>
            <p>
              {dataDir.ok
                ? `当前使用的是自定义数据目录：${dataDir.info.current}。如果它所在的磁盘没有连接、或者没有写入权限，本地服务就无法启动。`
                : '数据目录配置文件读取失败，本地服务不知道数据放在哪里，所以无法启动。'}
              可以改用默认数据目录先用起来：原目录里的数据不会被删除或移动，但默认目录里看不到它们。
              问题解决后（例如重新连接磁盘），在“设置 → 配置 → 数据目录 → 更改…”里选择原来的文件夹，
              再选“直接使用该目录（不迁移）”，即可切回原来的数据。
            </p>
            <button onClick={switchDefault}>改用默认数据目录</button>
          </div>
        )}
        {fallbackError && (
          <pre style={{ whiteSpace: 'pre-wrap', color: '#f88', userSelect: 'text' }}>{fallbackError}</pre>
        )}
      </div>
    );
  }
  return <Fragment key={state.view.info.port}>{children(state.view.info)}</Fragment>;
}

/**
 * 服务器模式的登录页：站点由 sidecar 自己提供，但浏览器里还没有 token。
 * 输入部署时配置的访问令牌（--token-file 里的值），或直接用 https://域名/?token=… 打开。
 */
function ServerLogin({ reason }: { reason: string }) {
  const [token, setToken] = useState('');
  const [error, setError] = useState<string | null>(null);
  const submit = (e: FormEvent) => {
    e.preventDefault();
    try {
      saveWebSessionToken(token);
      window.location.reload();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  };
  return (
    <div className="bg-background text-foreground" style={{ padding: 24, minHeight: '100vh' }}>
      <h2>服务器模式 · 需要访问令牌</h2>
      <p>
        这个网页部署在你的服务器上。第一次访问请用带令牌的链接（部署文档里的 https://你的域名/?token=…），
        或在这里输入部署时设置的访问令牌。令牌只保存在这台设备的浏览器里。
      </p>
      <form onSubmit={submit} style={{ display: 'flex', gap: 8, maxWidth: 560 }}>
        <input
          type="password"
          value={token}
          onChange={(e) => setToken(e.target.value)}
          placeholder="访问令牌（至少 32 位）"
          autoFocus
          style={{ flex: 1 }}
        />
        <button type="submit">连接</button>
      </form>
      {error && <pre style={{ whiteSpace: 'pre-wrap', color: '#f88', userSelect: 'text' }}>{error}</pre>}
      <details style={{ marginTop: 16 }}>
        <summary>连接失败的原因</summary>
        <pre style={{ whiteSpace: 'pre-wrap', userSelect: 'text' }}>{reason}</pre>
      </details>
    </div>
  );
}
