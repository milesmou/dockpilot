import React, { useEffect, useMemo, useState } from 'react';
import {
  Activity,
  AlertTriangle,
  Bell,
  Box,
  CheckCircle2,
  ClipboardCheck,
  Clock,
  Copy,
  Cpu,
  Database,
  Globe,
  HardDrive,
  KeyRound,
  Layers,
  LogOut,
  Menu,
  Plus,
  RefreshCw,
  RotateCcw,
  ScrollText,
  Send,
  Server,
  Settings,
  ShieldAlert,
  Stethoscope,
  Terminal,
  Trash2,
  Webhook,
  X,
} from 'lucide-react';
import {
  AlertEventItem,
  AlertSettings,
  ApiClient,
  AppItem,
  ApprovalItem,
  AuditLogItem,
  BackupConfig,
  BackupRecordItem,
  CronJobItem,
  CronRunItem,
  DiagnosisReport,
  LocalImageItem,
  OverviewResp,
  PullPolicy,
  SiteListEntry,
} from './api';
import SitesView from './components/SitesView';
import ImagesView from './components/ImagesView';
import CronView from './components/CronView';
import BackupsView from './components/BackupsView';

type Tab = 'apps' | 'sites' | 'images' | 'cron' | 'backups' | 'approvals' | 'alerts' | 'audit' | 'settings';

const SAMPLE_COMPOSE = `services:
  api:
    image: ghcr.io/your-org/my-api:v1.0.0
    restart: unless-stopped
  redis:
    image: redis:7-alpine
    restart: unless-stopped
`;

export default function App() {
  const [token, setToken] = useState<string>(() => localStorage.getItem('dockpilot_token') || '');
  const [tokenInput, setTokenInput] = useState('');
  const [authInfo, setAuthInfo] = useState<{ actor_type: string; runtime_mode: string; base_domain: string } | null>(null);
  const [authError, setAuthError] = useState('');

  const [tab, setTab] = useState<Tab>(() => {
    const p = new URLSearchParams(window.location.search).get('tab');
    if (p === 'sites' || p === 'images' || p === 'cron' || p === 'backups' || p === 'approvals' || p === 'alerts' || p === 'audit' || p === 'settings') return p;
    return 'apps';
  });

  const [overview, setOverview] = useState<OverviewResp | null>(null);
  const [apps, setApps] = useState<AppItem[]>([]);
  const [sites, setSites] = useState<SiteListEntry[]>([]);
  const [images, setImages] = useState<LocalImageItem[]>([]);
  const [cronJobs, setCronJobs] = useState<CronJobItem[]>([]);
  const [cronRuns, setCronRuns] = useState<CronRunItem[]>([]);
  const [backups, setBackups] = useState<BackupRecordItem[]>([]);
  const [backupConfig, setBackupConfig] = useState<BackupConfig | null>(null);
  const [approvals, setApprovals] = useState<ApprovalItem[]>([]);
  const [alerts, setAlerts] = useState<AlertEventItem[]>([]);
  const [auditLogs, setAuditLogs] = useState<AuditLogItem[]>([]);
  const [settings, setSettings] = useState<AlertSettings | null>(null);
  const [agentToken, setAgentToken] = useState('');
  const [mcpEndpoint, setMcpEndpoint] = useState('');

  const [loading, setLoading] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const [toast, setToast] = useState<{ msg: string; error?: boolean } | null>(null);

  // Modals
  const [showCreate, setShowCreate] = useState(false);
  const [prefillImage, setPrefillImage] = useState<{ image: string; pullPolicy: PullPolicy } | null>(null);
  const [deployTarget, setDeployTarget] = useState<AppItem | null>(null);
  const [domainTarget, setDomainTarget] = useState<AppItem | null>(null);
  const [webhookModal, setWebhookModal] = useState<{ app: string; url: string; token: string } | null>(null);
  const [diagReport, setDiagReport] = useState<DiagnosisReport | null>(null);
  const [logModal, setLogModal] = useState<{ app: string; logs: string; keyword: string } | null>(null);

  const client = useMemo(() => new ApiClient(token), [token]);

  const showToast = (msg: string, error = false) => {
    setToast({ msg, error });
    window.setTimeout(() => setToast(null), 4000);
  };

  const refreshAll = async (c: ApiClient) => {
    setLoading(true);
    try {
      const [me, ov, appsRes, sitesRes, imgsRes, cronRes, runsRes, bakRes, aprRes, alRes, audRes] = await Promise.all([
        c.request<{ actor_type: string; runtime_mode: string; base_domain: string }>('/api/auth/me'),
        c.request<OverviewResp>('/api/overview'),
        c.request<{ apps: AppItem[] }>('/api/apps'),
        c.request<{ sites: SiteListEntry[] }>('/api/sites'),
        c.request<{ images: LocalImageItem[] }>('/api/images'),
        c.request<{ jobs: CronJobItem[] }>('/api/cron'),
        c.request<{ runs: CronRunItem[] }>('/api/cron/runs?limit=30'),
        c.request<{ backups: BackupRecordItem[] }>('/api/backups'),
        c.request<{ approvals: ApprovalItem[] }>('/api/approvals'),
        c.request<{ alerts: AlertEventItem[] }>('/api/alerts'),
        c.request<{ audit_logs: AuditLogItem[] }>('/api/audit'),
      ]);
      setAuthInfo(me);
      setOverview(ov);
      setApps(appsRes.apps || []);
      setSites(sitesRes.sites || []);
      setImages(imgsRes.images || []);
      setCronJobs(cronRes.jobs || []);
      setCronRuns(runsRes.runs || []);
      setBackups(bakRes.backups || []);
      setApprovals(aprRes.approvals || []);
      setAlerts(alRes.alerts || []);
      setAuditLogs(audRes.audit_logs || []);

      if (me.actor_type === 'admin') {
        const [setRes, bCfgRes] = await Promise.all([
          c.request<{ settings: AlertSettings; agent_token: string; mcp_endpoint: string }>('/api/settings'),
          c.request<{ config: BackupConfig }>('/api/backups/config'),
        ]);
        setSettings(setRes.settings);
        setAgentToken(setRes.agent_token);
        setMcpEndpoint(setRes.mcp_endpoint);
        setBackupConfig(bCfgRes.config);
      }
      setAuthError('');
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      if (msg.includes('token') || msg.includes('401')) {
        setAuthInfo(null);
        setAuthError(msg);
      } else {
        showToast(msg, true);
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (token) {
      refreshAll(client);
    }
  }, [token]);

  const handleLogin = (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = tokenInput.trim();
    if (!cleaned) return;
    localStorage.setItem('dockpilot_token', cleaned);
    setToken(cleaned);
  };

  const handleLogout = () => {
    localStorage.removeItem('dockpilot_token');
    setToken('');
    setAuthInfo(null);
  };

  if (!token || !authInfo) {
    return (
      <div className="login-wrap">
        <div className="login-card">
          <div className="brand" style={{ marginBottom: 18 }}>
            <div className="brand-icon"><Box size={20} /></div>
            <div>
              <h1>DockPilot</h1>
              <span>Agent-First Docker Control Plane</span>
            </div>
          </div>
          <form onSubmit={handleLogin}>
            <div className="field">
              <label>输入 Admin Token 或 Agent Token 登录</label>
              <input
                className="input mono"
                type="password"
                placeholder="dp_admin_..."
                value={tokenInput}
                onChange={(e) => setTokenInput(e.target.value)}
                autoFocus
              />
            </div>
            {authError && <p style={{ color: '#f87171', fontSize: 13, marginBottom: 12 }}>{authError}</p>}
            <button className="btn btn-primary" style={{ width: '100%', justifyContent: 'center' }} type="submit">
              连接控制面
            </button>
          </form>
          <p style={{ color: 'var(--muted)', fontSize: 12, marginTop: 16 }}>
            提示：首次启动时 Token 会打印在服务端终端日志中，或由环境变量 <span className="mono">DOCKPILOT_ADMIN_TOKEN</span> 指定。
          </p>
        </div>
      </div>
    );
  }

  const runDiagnose = async (name: string) => {
    try {
      const report = await client.request<DiagnosisReport>(`/api/apps/${encodeURIComponent(name)}/diagnose`);
      setDiagReport(report);
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const openLogs = async (name: string, keyword = '') => {
    try {
      const q = new URLSearchParams({ tail: '150' });
      if (keyword) q.set('keyword', keyword);
      const res = await client.request<{ logs: string }>(`/api/apps/${encodeURIComponent(name)}/logs?${q}`);
      setLogModal({ app: name, logs: res.logs || '(暂无日志)', keyword });
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const openWebhookModal = async (name: string) => {
    try {
      const res = await client.request<{ app: string; url: string; token: string }>(`/api/apps/${encodeURIComponent(name)}/webhook`);
      setWebhookModal(res);
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const rotateWebhook = async (name: string) => {
    if (!window.confirm(`确认重置 ${name} 的 Webhook Token？旧 CI 脚本里的 URL 将立即失效。`)) return;
    try {
      const res = await client.request<{ app: string; url: string; token: string }>(`/api/apps/${encodeURIComponent(name)}/webhook/rotate`, { method: 'POST' });
      setWebhookModal(res);
      showToast(`已重置 ${name} 的 Webhook Token`);
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const handleRestart = async (name: string) => {
    try {
      await client.request(`/api/apps/${encodeURIComponent(name)}/restart`, { method: 'POST' });
      showToast(`已重启 ${name}`);
      refreshAll(client);
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const handleRollback = async (name: string) => {
    if (!window.confirm(`确认将 ${name} 回滚到上一个版本？`)) return;
    try {
      await client.request(`/api/apps/${encodeURIComponent(name)}/rollback`, { method: 'POST', body: '{}' });
      showToast(`已回滚 ${name}`);
      refreshAll(client);
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const handleDelete = async (name: string) => {
    if (!window.confirm(`确认删除并归档应用 ${name}？（Agent 账号将进入 L2 审批队列）`)) return;
    try {
      const res = await client.request<{ status: string }>(`/api/apps/${encodeURIComponent(name)}?reason=UI+delete`, {
        method: 'DELETE',
      });
      if (res.status === 'pending_approval') {
        showToast(`已提交 L2 审批请求（并通知飞书）`);
      } else {
        showToast(`已归档并删除 ${name}`);
      }
      refreshAll(client);
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const handleDecision = async (id: string, approve: boolean) => {
    try {
      await client.request(`/api/approvals/${encodeURIComponent(id)}/${approve ? 'approve' : 'reject'}`, { method: 'POST' });
      showToast(approve ? '已批准并执行' : '已拒绝该请求');
      refreshAll(client);
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const handleTestFeishu = async () => {
    try {
      await client.request('/api/alerts/test', { method: 'POST' });
      showToast('飞书测试卡片发送成功！');
      refreshAll(client);
    } catch (err) {
      showToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const pendingCount = approvals.filter((a) => a.status === 'pending').length;

  const pageMeta: Record<Tab, { title: string; subtitle: string }> = {
    apps: { title: '应用管理', subtitle: `托管 Docker 镜像与 Compose API 服务 · 泛域名 *.${authInfo.base_domain}` },
    sites: { title: '网站管理', subtitle: 'Caddy 自动 HTTPS 反向代理、静态网站部署与 301/302 域名跳转' },
    images: { title: '本地镜像', subtitle: '查看宿主机 Docker 镜像、离线 .tar/.tar.gz 上传导入与悬空清理' },
    cron: { title: '计划任务', subtitle: '内置轻量 Cron 调度器：定时清理镜像、定时备份、HTTP 触发与容器 exec' },
    backups: { title: '备份与机外同步', subtitle: '一键整机热备、数据库容器导出，并自动同步至阿里云 OSS / Cloudflare R2 / S3' },
    approvals: { title: 'L2 安全审批', subtitle: 'Agent 发起的删除应用/网站/任务等高危操作需经人工确认后方可执行' },
    alerts: { title: '告警记录', subtitle: '30 秒自动巡检、容器崩溃、磁盘/内存水位与 HTTPS 证书到期飞书推送' },
    audit: { title: '操作审计', subtitle: '完整记录人工面板操作、CI Webhook 与 AI Agent MCP 调用耗时及结果' },
    settings: { title: '飞书告警 & Agent MCP', subtitle: '配置飞书加签机器人、大陆镜像加速源并复制 MCP 接入片段' },
  };

  const selectTab = (next: Tab) => {
    setTab(next);
    setSidebarOpen(false);
  };

  const memPct = overview ? Math.min(100, overview.host.mem_used_pct) : 0;
  const diskPct = overview ? Math.min(100, overview.host.disk_used_pct) : 0;
  const barColor = (pct: number, warn: number) => (pct >= warn ? '#ef4444' : pct >= warn - 15 ? '#f59e0b' : '#10b981');

  return (
    <div className="console-layout">
      <div className={`sidebar-backdrop ${sidebarOpen ? 'open' : ''}`} onClick={() => setSidebarOpen(false)} />

      <aside className={`sidebar ${sidebarOpen ? 'open' : ''}`}>
        <div className="sidebar-header">
          <div className="brand">
            <div className="brand-icon"><Box size={18} /></div>
            <div>
              <h1>DockPilot</h1>
              <span className="mono">{authInfo.runtime_mode} mode</span>
            </div>
          </div>
          <button className="btn btn-ghost btn-sm mobile-menu-btn" onClick={() => setSidebarOpen(false)} aria-label="关闭菜单">
            <X size={16} />
          </button>
        </div>

        <nav className="sidebar-nav">
          <div>
            <div className="nav-group-label">工作负载</div>
            <div className="nav-list">
              <button className={`nav-item ${tab === 'apps' ? 'active' : ''}`} onClick={() => selectTab('apps')}>
                <span className="nav-item-left"><Box size={16} /> 应用管理</span>
                <span className="nav-count">{apps.length}</span>
              </button>
              <button className={`nav-item ${tab === 'sites' ? 'active' : ''}`} onClick={() => selectTab('sites')}>
                <span className="nav-item-left"><Globe size={16} /> 网站管理</span>
                <span className="nav-count">{sites.length}</span>
              </button>
              <button className={`nav-item ${tab === 'images' ? 'active' : ''}`} onClick={() => selectTab('images')}>
                <span className="nav-item-left"><Layers size={16} /> 本地镜像</span>
                <span className="nav-count">{images.length}</span>
              </button>
            </div>
          </div>

          <div>
            <div className="nav-group-label">自动化与灾备</div>
            <div className="nav-list">
              <button className={`nav-item ${tab === 'cron' ? 'active' : ''}`} onClick={() => selectTab('cron')}>
                <span className="nav-item-left"><Clock size={16} /> 计划任务</span>
                <span className="nav-count">{cronJobs.length}</span>
              </button>
              <button className={`nav-item ${tab === 'backups' ? 'active' : ''}`} onClick={() => selectTab('backups')}>
                <span className="nav-item-left"><Database size={16} /> 备份管理</span>
                <span className="nav-count">{backups.length}</span>
              </button>
            </div>
          </div>

          <div>
            <div className="nav-group-label">安全与可观测</div>
            <div className="nav-list">
              <button className={`nav-item ${tab === 'approvals' ? 'active' : ''}`} onClick={() => selectTab('approvals')}>
                <span className="nav-item-left"><ClipboardCheck size={16} /> L2 审批</span>
                {pendingCount > 0 ? (
                  <span className="badge badge-amber">{pendingCount}</span>
                ) : (
                  <span className="nav-count">0</span>
                )}
              </button>
              <button className={`nav-item ${tab === 'alerts' ? 'active' : ''}`} onClick={() => selectTab('alerts')}>
                <span className="nav-item-left"><Bell size={16} /> 告警记录</span>
                <span className="nav-count">{alerts.length}</span>
              </button>
              <button className={`nav-item ${tab === 'audit' ? 'active' : ''}`} onClick={() => selectTab('audit')}>
                <span className="nav-item-left"><ScrollText size={16} /> 操作审计</span>
              </button>
            </div>
          </div>

          {authInfo.actor_type === 'admin' && (
            <div>
              <div className="nav-group-label">系统集成</div>
              <div className="nav-list">
                <button className={`nav-item ${tab === 'settings' ? 'active' : ''}`} onClick={() => selectTab('settings')}>
                  <span className="nav-item-left"><Settings size={16} /> 飞书 & Agent MCP</span>
                </button>
              </div>
            </div>
          )}
        </nav>

        <div className="sidebar-footer">
          {overview && (
            <div className="host-mini-box">
              <div className="host-mini-row">
                <span className="mono" style={{ color: 'var(--text-soft)', fontWeight: 600 }}>{overview.host.hostname}</span>
                <span className="mono">Load {overview.host.load_1m.toFixed(2)}</span>
              </div>
              <div className="host-mini-row">
                <span>内存</span>
                <span className="mono">{memPct.toFixed(0)}%</span>
              </div>
              <div className="mini-bar-track">
                <div className="mini-bar-fill" style={{ width: `${memPct}%`, background: barColor(memPct, 90) }} />
              </div>
              <div className="host-mini-row">
                <span>磁盘</span>
                <span className="mono">{diskPct.toFixed(0)}%</span>
              </div>
              <div className="mini-bar-track" style={{ marginBottom: 0 }}>
                <div className="mini-bar-fill" style={{ width: `${diskPct}%`, background: barColor(diskPct, 85) }} />
              </div>
            </div>
          )}
          <div className="user-row">
            <span className="badge badge-blue mono">{authInfo.actor_type}</span>
            <button className="btn btn-ghost btn-sm" onClick={handleLogout} title="退出登录">
              <LogOut size={13} /> 退出
            </button>
          </div>
        </div>
      </aside>

      <div className="main-area">
        <header className="page-header">
          <div className="page-header-left">
            <button className="btn btn-sm mobile-menu-btn" onClick={() => setSidebarOpen(true)} aria-label="打开菜单">
              <Menu size={16} />
            </button>
            <div style={{ minWidth: 0 }}>
              <h2 className="page-title">{pageMeta[tab].title}</h2>
              <div className="page-subtitle">{pageMeta[tab].subtitle}</div>
            </div>
          </div>
          <div className="actions-row">
            <button className="btn btn-sm" onClick={() => refreshAll(client)} disabled={loading}>
              <RefreshCw size={13} /> 刷新
            </button>
            {tab === 'apps' && (
              <button className="btn btn-sm btn-primary" onClick={() => setShowCreate(true)}>
                <Plus size={14} /> 新建应用
              </button>
            )}
            {tab === 'alerts' && authInfo.actor_type === 'admin' && (
              <button className="btn btn-sm btn-primary" onClick={handleTestFeishu}>
                <Bell size={13} /> 发送测试卡片
              </button>
            )}
          </div>
        </header>

        <main className="page-content">
          {tab === 'apps' && overview && (
            <section className="stats-grid">
              <div className="stat-card">
                <div className="stat-label">
                  <span className="stat-label-left"><Server size={14} /> 应用 / 网站</span>
                  <span className="badge badge-blue mono">{overview.container_count} 容器</span>
                </div>
                <div className="stat-value">{overview.app_count} / {overview.site_count}</div>
                <div className="stat-sub mono">*.{authInfo.base_domain}</div>
              </div>
              <div className="stat-card">
                <div className="stat-label">
                  <span className="stat-label-left"><Cpu size={14} /> 内存水位</span>
                  <span className="mono">{overview.host.mem_used_mb} MB</span>
                </div>
                <div className="stat-value">{memPct.toFixed(1)}%</div>
                <div className="mini-bar-track" style={{ marginTop: 8, marginBottom: 0 }}>
                  <div className="mini-bar-fill" style={{ width: `${memPct}%`, background: barColor(memPct, 90) }} />
                </div>
              </div>
              <div className="stat-card">
                <div className="stat-label">
                  <span className="stat-label-left"><HardDrive size={14} /> 磁盘水位</span>
                  <span className="mono">{overview.host.disk_used_gb.toFixed(1)} / {overview.host.disk_total_gb.toFixed(0)} GB</span>
                </div>
                <div className="stat-value">{diskPct.toFixed(1)}%</div>
                <div className="mini-bar-track" style={{ marginTop: 8, marginBottom: 0 }}>
                  <div className="mini-bar-fill" style={{ width: `${diskPct}%`, background: barColor(diskPct, 85) }} />
                </div>
              </div>
              <div className="stat-card">
                <div className="stat-label">
                  <span className="stat-label-left"><ShieldAlert size={14} /> 待审批 L2</span>
                  <span className="mono">{overview.tls_certificates.length} TLS</span>
                </div>
                <div className="stat-value" style={{ color: pendingCount > 0 ? '#fbbf24' : '#34d399' }}>
                  {pendingCount}
                </div>
                <div className="stat-sub">{pendingCount > 0 ? '有 Agent 高危操作待确认' : '当前无待处理审批'}</div>
              </div>
            </section>
          )}

          {tab === 'apps' && (
            <section className="app-list">
              {apps.length === 0 ? (
                <div className="empty-state">
                  <div className="empty-icon"><Box size={22} /></div>
                  <h3 className="empty-title">还没有托管的 Docker API 应用</h3>
                  <p className="empty-desc">
                    支持从远程镜像、宿主机本地镜像或 Docker Compose 一键开站，自动写入 Caddy 配置并申请 HTTPS 证书。
                  </p>
                  <div className="actions-row">
                    <button className="btn btn-primary" onClick={() => setShowCreate(true)}>
                      <Plus size={14} /> 创建第一个应用
                    </button>
                    {images.length > 0 && (
                      <button className="btn" onClick={() => selectTab('images')}>
                        <Layers size={14} /> 从本地镜像 ({images.length}) 开站
                      </button>
                    )}
                  </div>
                </div>
              ) : (
                apps.map((app) => (
                  <div className="app-row" key={app.id}>
                    <div>
                      <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                        <strong style={{ fontSize: 15.5 }}>{app.name}</strong>
                        <StatusBadge status={app.status} />
                        <span className="badge badge-blue mono">{app.mode}</span>
                        {app.pull_policy === 'never' && <span className="badge badge-green mono">local-only</span>}
                        <span className="badge badge-gray mono">v{app.current_revision}</span>
                      </div>
                      <div className="app-meta">
                        {app.domain && (
                          <a href={`https://${app.domain}`} target="_blank" rel="noreferrer" className="mono">
                            <Globe size={12} style={{ verticalAlign: -1, marginRight: 4 }} />
                            https://{app.domain}
                          </a>
                        )}
                        <span className="mono">:{app.internal_port}{app.health_path}</span>
                        {app.mode === 'image' && app.image && <span className="mono">{app.image}</span>}
                        {app.mode === 'compose' && <span className="mono">service: {app.service_name}</span>}
                      </div>
                    </div>
                    <div className="actions-row">
                      <button className="btn btn-sm btn-primary" onClick={() => setDeployTarget(app)}>
                        <Send size={12} /> 发布
                      </button>
                      <button className="btn btn-sm" onClick={() => runDiagnose(app.name)}>
                        <Stethoscope size={12} /> 诊断
                      </button>
                      <button className="btn btn-sm" onClick={() => openLogs(app.name)}>
                        <Terminal size={12} /> 日志
                      </button>
                      <button className="btn btn-sm" onClick={() => setDomainTarget(app)}>
                        <Globe size={12} /> 域名
                      </button>
                      {authInfo.actor_type === 'admin' && (
                        <button className="btn btn-sm" onClick={() => openWebhookModal(app.name)}>
                          <Webhook size={12} /> Webhook
                        </button>
                      )}
                      <button className="btn btn-sm" onClick={() => handleRestart(app.name)}>
                        <RefreshCw size={12} /> 重启
                      </button>
                      {app.prev_revision > 0 && (
                        <button className="btn btn-sm" onClick={() => handleRollback(app.name)}>
                          <RotateCcw size={12} /> 回滚
                        </button>
                      )}
                      <button className="btn btn-sm btn-danger" onClick={() => handleDelete(app.name)}>
                        <Trash2 size={12} />
                      </button>
                    </div>
                  </div>
                ))
              )}
            </section>
          )}

          {tab === 'sites' && (
            <SitesView
              client={client}
              sites={sites}
              apps={apps}
              baseDomain={authInfo.base_domain}
              onRefresh={() => refreshAll(client)}
              onToast={showToast}
            />
          )}

          {tab === 'images' && (
            <ImagesView
              client={client}
              images={images}
              isAdmin={authInfo.actor_type === 'admin'}
              onRefresh={() => refreshAll(client)}
              onToast={showToast}
              onDeployFromImage={(tag) => {
                setPrefillImage({ image: tag, pullPolicy: 'never' });
                setShowCreate(true);
              }}
            />
          )}

          {tab === 'cron' && (
            <CronView
              client={client}
              jobs={cronJobs}
              runs={cronRuns}
              onRefresh={() => refreshAll(client)}
              onToast={showToast}
            />
          )}

          {tab === 'backups' && (
            <BackupsView
              client={client}
              token={token}
              backups={backups}
              config={backupConfig}
              isAdmin={authInfo.actor_type === 'admin'}
              onRefresh={() => refreshAll(client)}
              onToast={showToast}
            />
          )}

          {tab === 'approvals' && (
            <section className="card">
              <div className="card-header">
                <strong>审批队列</strong>
              </div>
              {approvals.length === 0 ? (
                <div className="empty-state" style={{ padding: '36px 20px' }}>
                  <div className="empty-icon"><ClipboardCheck size={20} /></div>
                  <h3 className="empty-title">暂无待处理或历史审批单</h3>
                  <p className="empty-desc">当 AI Agent 发起删除应用或网站等 L2 高危操作时，会自动挂起并推送飞书审批卡片。</p>
                </div>
              ) : (
                <div className="table-wrap">
                  <table>
                    <thead>
                      <tr>
                        <th>单号</th>
                        <th>动作</th>
                        <th>目标</th>
                        <th>申请人</th>
                        <th>原因</th>
                        <th>状态</th>
                        <th>操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {approvals.map((a) => (
                        <tr key={a.id}>
                          <td className="mono">{a.id}</td>
                          <td className="mono">{a.action}</td>
                          <td className="mono">{a.target_app}</td>
                          <td className="mono">{a.requested_by}</td>
                          <td>{a.reason}</td>
                          <td><StatusBadge status={a.status} /></td>
                          <td>
                            {a.status === 'pending' && authInfo.actor_type === 'admin' ? (
                              <div className="actions-row">
                                <button className="btn btn-sm btn-primary" onClick={() => handleDecision(a.id, true)}>批准执行</button>
                                <button className="btn btn-sm btn-danger" onClick={() => handleDecision(a.id, false)}>拒绝</button>
                              </div>
                            ) : (
                              <span style={{ color: 'var(--muted)', fontSize: 12 }}>{a.result_message || '-'}</span>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          )}

          {tab === 'alerts' && (
            <section className="card">
              <div className="card-header">
                <strong>历史告警事件</strong>
              </div>
              {alerts.length === 0 ? (
                <div className="empty-state" style={{ padding: '36px 20px' }}>
                  <div className="empty-icon"><Bell size={20} /></div>
                  <h3 className="empty-title">一切正常，暂无告警记录</h3>
                  <p className="empty-desc">可在「飞书 & Agent MCP」页配置飞书机器人 Webhook，并点击右上角发送测试卡片验证连通性。</p>
                </div>
              ) : (
                <div className="table-wrap">
                  <table>
                    <thead>
                      <tr>
                        <th>时间</th>
                        <th>级别</th>
                        <th>分类</th>
                        <th>标题</th>
                        <th>飞书投递</th>
                      </tr>
                    </thead>
                    <tbody>
                      {alerts.map((e) => (
                        <tr key={e.id}>
                          <td className="mono">{new Date(e.created_at).toLocaleString()}</td>
                          <td><StatusBadge status={e.severity} /></td>
                          <td className="mono">{e.category}</td>
                          <td>{e.title}</td>
                          <td>
                            {e.delivered ? (
                              <span className="badge badge-green">已送达</span>
                            ) : (
                              <span className="badge badge-gray" title={e.delivery_err}>{e.delivery_err || '未配置'}</span>
                            )}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          )}

          {tab === 'audit' && (
            <section className="card">
              <div className="card-header">
                <strong>人机操作审计日志</strong>
              </div>
              {auditLogs.length === 0 ? (
                <div className="empty-state" style={{ padding: '36px 20px' }}>
                  <div className="empty-icon"><ScrollText size={20} /></div>
                  <h3 className="empty-title">暂无审计记录</h3>
                  <p className="empty-desc">所有来自 Web 控制台和 AI Agent MCP 的部署、诊断、网站变更都会按时间记录在这里。</p>
                </div>
              ) : (
                <div className="table-wrap">
                  <table>
                    <thead>
                      <tr>
                        <th>时间</th>
                        <th>执行者</th>
                        <th>风险</th>
                        <th>动作</th>
                        <th>目标</th>
                        <th>状态</th>
                        <th>摘要</th>
                        <th>耗时</th>
                      </tr>
                    </thead>
                    <tbody>
                      {auditLogs.map((l) => (
                        <tr key={l.id}>
                          <td className="mono">{new Date(l.created_at).toLocaleString()}</td>
                          <td>
                            <span className={`badge ${l.actor_type === 'agent' ? 'badge-blue' : 'badge-gray'}`}>
                              {l.actor_type}:{l.actor_id}
                            </span>
                          </td>
                          <td className="mono">{l.risk_level}</td>
                          <td className="mono">{l.action}</td>
                          <td className="mono">{l.target}</td>
                          <td><StatusBadge status={l.status} /></td>
                          <td>{l.summary}</td>
                          <td className="mono">{l.duration_ms}ms</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          )}

          {tab === 'settings' && settings && (
            <SettingsPanel
              settings={settings}
              agentToken={agentToken}
              mcpEndpoint={mcpEndpoint}
              onSave={async (next) => {
                await client.request('/api/settings', { method: 'PUT', body: JSON.stringify(next) });
                showToast('配置已保存');
                refreshAll(client);
              }}
              onTestFeishu={handleTestFeishu}
              onCopy={(msg) => showToast(msg)}
            />
          )}
        </main>
      </div>

      {showCreate && (
        <CreateAppModal
          baseDomain={authInfo.base_domain}
          localImages={images}
          prefill={prefillImage}
          onClose={() => {
            setShowCreate(false);
            setPrefillImage(null);
          }}
          onSubmit={async (payload) => {
            await client.request('/api/apps', { method: 'POST', body: JSON.stringify(payload) });
            showToast(`应用 ${payload.name} 创建成功`);
            setShowCreate(false);
            setPrefillImage(null);
            refreshAll(client);
          }}
        />
      )}

      {deployTarget && (
        <DeployModal
          app={deployTarget}
          localImages={images}
          onClose={() => setDeployTarget(null)}
          onSubmit={async (payload) => {
            await client.request(`/api/apps/${encodeURIComponent(deployTarget.name)}/deploy`, {
              method: 'POST',
              body: JSON.stringify(payload),
            });
            showToast(`应用 ${deployTarget.name} 发布成功`);
            setDeployTarget(null);
            refreshAll(client);
          }}
        />
      )}

      {domainTarget && (
        <DomainModal
          app={domainTarget}
          onClose={() => setDomainTarget(null)}
          onSubmit={async (domain) => {
            await client.request(`/api/apps/${encodeURIComponent(domainTarget.name)}/domain`, {
              method: 'PUT',
              body: JSON.stringify({ domain }),
            });
            showToast(`域名已更新为 https://${domain}`);
            setDomainTarget(null);
            refreshAll(client);
          }}
        />
      )}

      {webhookModal && (
        <div className="modal-backdrop" onClick={() => setWebhookModal(null)}>
          <div className="modal" onClick={(e) => e.stopPropagation()}>
            <div className="card-header">
              <strong><Webhook size={15} style={{ verticalAlign: -2 }} /> CI/CD 自动发布 Webhook：{webhookModal.app}</strong>
              <button className="btn btn-sm" onClick={() => setWebhookModal(null)}>关闭</button>
            </div>
            <p style={{ color: 'var(--muted)', fontSize: 13, marginTop: 0 }}>
              在 GitHub Actions / Gitea / GitLab CI 推送新镜像后调用此地址，DockPilot 会自动走大陆加速源拉镜像、探活、失败自动回滚并发送飞书卡片。
            </p>
            <div className="field">
              <label>Webhook URL</label>
              <div style={{ display: 'flex', gap: 8 }}>
                <input className="input mono" readOnly value={webhookModal.url} />
                <button
                  className="btn btn-sm btn-primary"
                  onClick={() => {
                    navigator.clipboard.writeText(webhookModal.url);
                    showToast('Webhook URL 已复制');
                  }}
                >
                  <Copy size={12} /> 复制
                </button>
              </div>
            </div>
            <div className="field">
              <label>CI / curl 触发示例（可传新镜像标签与备注）</label>
              <div className="code-box">{`curl -X POST "${webhookModal.url}" \\
  -H "Content-Type: application/json" \\
  -d '{"image":"ghcr.io/your-org/${webhookModal.app}:v1.2.3","message":"GitHub Actions build"}'`}</div>
            </div>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <button className="btn btn-sm btn-danger" onClick={() => rotateWebhook(webhookModal.app)}>
                <KeyRound size={12} /> 重置 Webhook Token
              </button>
              <button
                className="btn btn-sm"
                onClick={() => {
                  const cmd = `curl -X POST "${webhookModal.url}" -H "Content-Type: application/json" -d '{"message":"CI deploy"}'`;
                  navigator.clipboard.writeText(cmd);
                  showToast('curl 命令已复制');
                }}
              >
                <Copy size={12} /> 复制 curl
              </button>
            </div>
          </div>
        </div>
      )}

      {diagReport && (
        <div className="modal-backdrop" onClick={() => setDiagReport(null)}>
          <div className="modal" onClick={(e) => e.stopPropagation()}>
            <div className="card-header">
              <strong><Stethoscope size={16} style={{ verticalAlign: -2 }} /> 故障诊断报告：{diagReport.app_name}</strong>
              <button className="btn btn-sm" onClick={() => setDiagReport(null)}>关闭</button>
            </div>
            <div style={{ marginBottom: 14 }}>
              <div style={{ fontSize: 12, color: 'var(--muted)', marginBottom: 6 }}>自动根因研判（同款 JSON 会直接返回给 Agent）</div>
              {diagReport.root_cause_hints.map((h, i) => (
                <div className="hint-item" key={i}>{h}</div>
              ))}
            </div>
            <div className="form-grid" style={{ marginBottom: 14 }}>
              <div className="stat-card">
                <div className="stat-label"><Activity size={13} /> 内部探活</div>
                <div style={{ marginTop: 6 }}>
                  <StatusBadge status={diagReport.internal_health.ok ? 'running' : 'error'} />
                  <span className="mono" style={{ marginLeft: 8 }}>{diagReport.internal_health.latency_ms}ms</span>
                </div>
                <div className="stat-sub mono">{diagReport.internal_health.error || diagReport.internal_health.target_url}</div>
              </div>
              <div className="stat-card">
                <div className="stat-label"><Globe size={13} /> HTTPS 证书</div>
                <div style={{ marginTop: 6 }}>
                  <StatusBadge status={diagReport.tls_status.valid ? 'running' : 'warning'} />
                  {diagReport.tls_status.valid && (
                    <span className="mono" style={{ marginLeft: 8 }}>剩余 {diagReport.tls_status.days_remaining} 天</span>
                  )}
                </div>
                <div className="stat-sub mono">{diagReport.tls_status.issuer || diagReport.tls_status.error}</div>
              </div>
            </div>
            {diagReport.recent_error_logs && diagReport.recent_error_logs.length > 0 && (
              <div className="field">
                <label>最近异常日志（已自动脱敏密钥）</label>
                <div className="code-box">{diagReport.recent_error_logs.join('\n')}</div>
              </div>
            )}
          </div>
        </div>
      )}

      {logModal && (
        <div className="modal-backdrop" onClick={() => setLogModal(null)}>
          <div className="modal" onClick={(e) => e.stopPropagation()}>
            <div className="card-header">
              <strong><Terminal size={15} style={{ verticalAlign: -2 }} /> 容器日志：{logModal.app}（已脱敏）</strong>
              <button className="btn btn-sm" onClick={() => setLogModal(null)}>关闭</button>
            </div>
            <div style={{ display: 'flex', gap: 8, marginBottom: 10 }}>
              <input
                className="input"
                placeholder="关键词过滤（如 ERROR / 500）"
                value={logModal.keyword}
                onChange={(e) => setLogModal({ ...logModal, keyword: e.target.value })}
              />
              <button className="btn btn-primary" onClick={() => openLogs(logModal.app, logModal.keyword)}>过滤刷新</button>
            </div>
            <div className="code-box">{logModal.logs}</div>
          </div>
        </div>
      )}

      {toast && <div className={`toast ${toast.error ? 'error' : ''}`}>{toast.msg}</div>}
    </div>
  );
}

function StatusBadge({ status }: { status: string }) {
  const s = status.toLowerCase();
  let cls = 'badge-gray';
  if (['running', 'ok', 'resolved', 'executed', 'active'].includes(s)) cls = 'badge-green';
  else if (['unhealthy', 'warning', 'pending', 'pending_approval', 'deploying'].includes(s)) cls = 'badge-amber';
  else if (['error', 'critical', 'failed', 'rejected'].includes(s)) cls = 'badge-red';
  else if (['info'].includes(s)) cls = 'badge-blue';
  return (
    <span className={`badge ${cls}`}>
      {cls === 'badge-green' && <CheckCircle2 size={11} />}
      {cls === 'badge-amber' && <AlertTriangle size={11} />}
      {status}
    </span>
  );
}

function CreateAppModal({
  baseDomain,
  localImages,
  prefill,
  onClose,
  onSubmit,
}: {
  baseDomain: string;
  localImages: LocalImageItem[];
  prefill: { image: string; pullPolicy: PullPolicy } | null;
  onClose: () => void;
  onSubmit: (payload: Record<string, unknown>) => Promise<void>;
}) {
  const [name, setName] = useState('');
  const [mode, setMode] = useState<'image' | 'compose'>('image');
  const [image, setImage] = useState(prefill?.image || 'ghcr.io/your-org/my-api:v1.0.0');
  const [pullPolicy, setPullPolicy] = useState<PullPolicy>(prefill?.pullPolicy || 'if-not-present');
  const [composeYaml, setComposeYaml] = useState(SAMPLE_COMPOSE);
  const [serviceName, setServiceName] = useState('api');
  const [internalPort, setInternalPort] = useState(8000);
  const [domain, setDomain] = useState('');
  const [pathPrefix, setPathPrefix] = useState('/');
  const [stripPrefix, setStripPrefix] = useState(false);
  const [healthPath, setHealthPath] = useState('/health');
  const [envText, setEnvText] = useState('LOG_LEVEL=info');
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState('');

  const allLocalTags = localImages.flatMap((i) => i.repo_tags || []);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setErr('');
    try {
      const env: Record<string, string> = {};
      for (const line of envText.split('\n')) {
        const trimmed = line.trim();
        if (!trimmed || trimmed.startsWith('#')) continue;
        const idx = trimmed.indexOf('=');
        if (idx > 0) env[trimmed.slice(0, idx).trim()] = trimmed.slice(idx + 1).trim();
      }
      await onSubmit({
        name,
        mode,
        image: mode === 'image' ? image : '',
        pull_policy: pullPolicy,
        compose_yaml: mode === 'compose' ? composeYaml : '',
        service_name: mode === 'compose' ? serviceName : name,
        internal_port: Number(internalPort),
        domain: domain.trim(),
        path_prefix: pathPrefix.trim() || '/',
        strip_prefix: stripPrefix,
        health_path: healthPath.trim() || '/health',
        env,
      });
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : String(ex));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="card-header">
          <strong>新建 Docker API 应用</strong>
          <button className="btn btn-sm" onClick={onClose}>取消</button>
        </div>
        <form onSubmit={handleSubmit}>
          <div className="form-grid">
            <div className="field">
              <label>应用名（小写字母/数字/连字符）</label>
              <input className="input mono" required placeholder="orders-api" value={name} onChange={(e) => setName(e.target.value)} />
            </div>
            <div className="field">
              <label>部署模式</label>
              <select className="select" value={mode} onChange={(e) => setMode(e.target.value as 'image' | 'compose')}>
                <option value="image">Docker 镜像部署</option>
                <option value="compose">Docker Compose 编排</option>
              </select>
            </div>
          </div>

          {mode === 'image' ? (
            <>
              <div className="form-grid">
                <div className="field">
                  <label>Docker 镜像（支持远程或本地 Tag）</label>
                  <input className="input mono" required value={image} onChange={(e) => setImage(e.target.value)} />
                </div>
                <div className="field">
                  <label>快速选择本机已有镜像</label>
                  <select
                    className="select mono"
                    value=""
                    onChange={(e) => {
                      if (e.target.value) {
                        setImage(e.target.value);
                        setPullPolicy('never');
                      }
                    }}
                  >
                    <option value="">-- 从宿主机本地镜像中选择 ({allLocalTags.length}) --</option>
                    {allLocalTags.map((t) => (
                      <option key={t} value={t}>{t}</option>
                    ))}
                  </select>
                </div>
              </div>
              <div className="field">
                <label>镜像拉取策略 (Pull Policy)</label>
                <select className="select" value={pullPolicy} onChange={(e) => setPullPolicy(e.target.value as PullPolicy)}>
                  <option value="if-not-present">优先使用本地镜像，不存在时再远程拉取 (if-not-present)</option>
                  <option value="never">仅使用本地镜像，绝不访问远程仓库 (never)</option>
                  <option value="always">每次发布强制远程拉取最新镜像 (always)</option>
                </select>
              </div>
            </>
          ) : (
            <>
              <div className="form-grid">
                <div className="field">
                  <label>Compose 入口服务名（供 Caddy 反代）</label>
                  <input className="input mono" required value={serviceName} onChange={(e) => setServiceName(e.target.value)} />
                </div>
                <div className="field">
                  <label>Compose 拉取策略</label>
                  <select className="select" value={pullPolicy} onChange={(e) => setPullPolicy(e.target.value as PullPolicy)}>
                    <option value="if-not-present">优先本地 (--pull missing)</option>
                    <option value="never">仅本地镜像 (--pull never)</option>
                    <option value="always">总是远程拉取 (--pull always)</option>
                  </select>
                </div>
              </div>
              <div className="field">
                <label>compose.yaml</label>
                <textarea className="textarea" required value={composeYaml} onChange={(e) => setComposeYaml(e.target.value)} />
              </div>
            </>
          )}

          <div className="form-grid">
            <div className="field">
              <label>域名（留空默认 {name || '<name>'}.{baseDomain}）</label>
              <input className="input mono" placeholder={`${name || 'app'}.${baseDomain}`} value={domain} onChange={(e) => setDomain(e.target.value)} />
            </div>
            <div className="field">
              <label>路径前缀（可选，共用域名时如 /api/orders）</label>
              <div style={{ display: 'flex', gap: 8, alignItems: 'center' }}>
                <input className="input mono" placeholder="/" value={pathPrefix} onChange={(e) => setPathPrefix(e.target.value)} />
                <label style={{ display: 'inline-flex', alignItems: 'center', gap: 4, whiteSpace: 'nowrap', margin: 0, color: 'var(--text)', fontSize: 12 }}>
                  <input type="checkbox" checked={stripPrefix} disabled={pathPrefix.trim() === '' || pathPrefix.trim() === '/'} onChange={(e) => setStripPrefix(e.target.checked)} />
                  去前缀
                </label>
              </div>
            </div>
          </div>

          <div className="field">
            <label>容器内监听端口 & 健康检查路径</label>
            <div style={{ display: 'flex', gap: 8 }}>
              <input className="input mono" type="number" style={{ width: 110 }} value={internalPort} onChange={(e) => setInternalPort(Number(e.target.value))} />
              <input className="input mono" value={healthPath} onChange={(e) => setHealthPath(e.target.value)} />
            </div>
          </div>

          <div className="field">
            <label>环境变量（每行 KEY=VALUE，敏感键对 Agent 自动脱敏）</label>
            <textarea className="textarea" style={{ minHeight: 80 }} value={envText} onChange={(e) => setEnvText(e.target.value)} />
          </div>

          {err && <p style={{ color: '#f87171', fontSize: 13 }}>{err}</p>}
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <button className="btn" type="button" onClick={onClose}>取消</button>
            <button className="btn btn-primary" type="submit" disabled={submitting}>
              {submitting ? '部署中...' : '创建并自动配 HTTPS'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

function DeployModal({
  app,
  localImages,
  onClose,
  onSubmit,
}: {
  app: AppItem;
  localImages: LocalImageItem[];
  onClose: () => void;
  onSubmit: (payload: Record<string, unknown>) => Promise<void>;
}) {
  const [image, setImage] = useState(app.image || '');
  const [pullPolicy, setPullPolicy] = useState<PullPolicy>(app.pull_policy || 'if-not-present');
  const [composeYaml, setComposeYaml] = useState(app.compose_yaml || '');
  const [message, setMessage] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState('');

  const allLocalTags = localImages.flatMap((i) => i.repo_tags || []);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setErr('');
    try {
      await onSubmit({
        image: app.mode === 'image' ? image : undefined,
        pull_policy: pullPolicy,
        compose_yaml: app.mode === 'compose' ? composeYaml : undefined,
        message,
      });
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : String(ex));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="card-header">
          <strong>发布新版本：{app.name}（当前 v{app.current_revision}）</strong>
          <button className="btn btn-sm" onClick={onClose}>关闭</button>
        </div>
        <form onSubmit={handleSubmit}>
          {app.mode === 'image' ? (
            <>
              <div className="form-grid">
                <div className="field">
                  <label>新 Docker 镜像标签</label>
                  <input className="input mono" required value={image} onChange={(e) => setImage(e.target.value)} />
                </div>
                <div className="field">
                  <label>从本机已有镜像快选</label>
                  <select
                    className="select mono"
                    value=""
                    onChange={(e) => {
                      if (e.target.value) {
                        setImage(e.target.value);
                        setPullPolicy('never');
                      }
                    }}
                  >
                    <option value="">-- 选择本地镜像 ({allLocalTags.length}) --</option>
                    {allLocalTags.map((t) => (
                      <option key={t} value={t}>{t}</option>
                    ))}
                  </select>
                </div>
              </div>
              <div className="field">
                <label>拉取策略</label>
                <select className="select" value={pullPolicy} onChange={(e) => setPullPolicy(e.target.value as PullPolicy)}>
                  <option value="if-not-present">优先本地 (if-not-present)</option>
                  <option value="never">仅本地镜像 (never)</option>
                  <option value="always">强制远程拉取 (always)</option>
                </select>
              </div>
            </>
          ) : (
            <>
              <div className="field">
                <label>Compose 拉取策略</label>
                <select className="select" value={pullPolicy} onChange={(e) => setPullPolicy(e.target.value as PullPolicy)}>
                  <option value="if-not-present">优先本地 (--pull missing)</option>
                  <option value="never">仅本地镜像 (--pull never)</option>
                  <option value="always">强制远程拉取 (--pull always)</option>
                </select>
              </div>
              <div className="field">
                <label>更新 compose.yaml</label>
                <textarea className="textarea" required value={composeYaml} onChange={(e) => setComposeYaml(e.target.value)} />
              </div>
            </>
          )}
          <div className="field">
            <label>发布备注</label>
            <input className="input" placeholder="fix: timeout issue" value={message} onChange={(e) => setMessage(e.target.value)} />
          </div>
          <p style={{ color: 'var(--muted)', fontSize: 12 }}>
            提示：发布后会自动执行健康探活，若连续失败将自动回滚到 v{app.current_revision} 并发送飞书告警。
          </p>
          {err && <p style={{ color: '#f87171', fontSize: 13 }}>{err}</p>}
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <button className="btn" type="button" onClick={onClose}>取消</button>
            <button className="btn btn-primary" type="submit" disabled={submitting}>
              {submitting ? '发布中...' : '开始发布'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

function DomainModal({
  app,
  onClose,
  onSubmit,
}: {
  app: AppItem;
  onClose: () => void;
  onSubmit: (domain: string) => Promise<void>;
}) {
  const [domain, setDomain] = useState(app.domain || '');
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState('');

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setErr('');
    try {
      await onSubmit(domain.trim());
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : String(ex));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal" style={{ maxWidth: 460 }} onClick={(e) => e.stopPropagation()}>
        <div className="card-header">
          <strong>绑定域名（Caddy 自动 HTTPS）：{app.name}</strong>
          <button className="btn btn-sm" onClick={onClose}>关闭</button>
        </div>
        <form onSubmit={handleSubmit}>
          <div className="field">
            <label>域名（无需填写 https://）</label>
            <input className="input mono" required value={domain} onChange={(e) => setDomain(e.target.value)} />
          </div>
          {err && <p style={{ color: '#f87171', fontSize: 13 }}>{err}</p>}
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <button className="btn" type="button" onClick={onClose}>取消</button>
            <button className="btn btn-primary" type="submit" disabled={submitting}>校验并重载 Caddy</button>
          </div>
        </form>
      </div>
    </div>
  );
}

function SettingsPanel({
  settings,
  agentToken,
  mcpEndpoint,
  onSave,
  onTestFeishu,
  onCopy,
}: {
  settings: AlertSettings;
  agentToken: string;
  mcpEndpoint: string;
  onSave: (s: AlertSettings) => Promise<void>;
  onTestFeishu: () => Promise<void>;
  onCopy: (msg: string) => void;
}) {
  const [form, setForm] = useState<AlertSettings>(settings);
  const [mirrorsText, setMirrorsText] = useState((settings.image_mirrors || []).join('\n'));
  const [saving, setSaving] = useState(false);

  const mcpSnippet = JSON.stringify(
    {
      mcpServers: {
        dockpilot: {
          url: mcpEndpoint,
          headers: {
            Authorization: `Bearer ${agentToken}`,
          },
        },
      },
    },
    null,
    2
  );

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    try {
      const image_mirrors = mirrorsText
        .split(/[\n,]/)
        .map((s) => s.trim())
        .filter(Boolean);
      await onSave({ ...form, image_mirrors });
    } finally {
      setSaving(false);
    }
  };

  return (
    <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: 16 }}>
      <form className="card" onSubmit={handleSave}>
        <div className="card-header">
          <strong>飞书告警与域名配置</strong>
          <button className="btn btn-sm" type="button" onClick={onTestFeishu}>
            <Bell size={13} /> 发送测试
          </button>
        </div>
        <div className="field">
          <label>飞书机器人 Webhook URL</label>
          <input
            className="input mono"
            placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/..."
            value={form.feishu_webhook}
            onChange={(e) => setForm({ ...form, feishu_webhook: e.target.value })}
          />
        </div>
        <div className="field">
          <label>飞书签名密钥（开启加签时必填）</label>
          <input
            className="input mono"
            type="password"
            placeholder="可选"
            value={form.feishu_secret}
            onChange={(e) => setForm({ ...form, feishu_secret: e.target.value })}
          />
        </div>
        <div className="field">
          <label>默认泛解析主域名（*.base_domain）</label>
          <input
            className="input mono"
            value={form.base_domain}
            onChange={(e) => setForm({ ...form, base_domain: e.target.value })}
          />
        </div>
        <div className="form-grid">
          <div className="field">
            <label>磁盘告警阈值 (%)</label>
            <input className="input" type="number" value={form.disk_threshold} onChange={(e) => setForm({ ...form, disk_threshold: Number(e.target.value) })} />
          </div>
          <div className="field">
            <label>内存告警阈值 (%)</label>
            <input className="input" type="number" value={form.mem_threshold} onChange={(e) => setForm({ ...form, mem_threshold: Number(e.target.value) })} />
          </div>
          <div className="field">
            <label>HTTPS 证书到期提醒（天）</label>
            <input className="input" type="number" value={form.tls_warn_days} onChange={(e) => setForm({ ...form, tls_warn_days: Number(e.target.value) })} />
          </div>
          <div className="field">
            <label>同告警冷却时间（分钟）</label>
            <input className="input" type="number" value={form.cooldown_minutes} onChange={(e) => setForm({ ...form, cooldown_minutes: Number(e.target.value) })} />
          </div>
        </div>
        <div className="field">
          <label>Docker Hub 大陆镜像加速源（每行一个，按顺序尝试，全部失败回退官方源）</label>
          <textarea
            className="textarea"
            style={{ minHeight: 82 }}
            placeholder={"docker.1ms.run\ndocker.m.daocloud.io\ndocker.xuanyuan.me"}
            value={mirrorsText}
            onChange={(e) => setMirrorsText(e.target.value)}
          />
        </div>
        <div className="field">
          <label>GHCR (ghcr.io) 加速域名（留空则直连 ghcr.io）</label>
          <input
            className="input mono"
            placeholder="ghcr.m.daocloud.io"
            value={form.ghcr_mirror || ''}
            onChange={(e) => setForm({ ...form, ghcr_mirror: e.target.value })}
          />
        </div>
        <button className="btn btn-primary" type="submit" disabled={saving}>
          {saving ? '保存中...' : '保存配置'}
        </button>
      </form>

      <div className="card">
        <div className="card-header">
          <strong>AI Agent 接入（原生 Streamable HTTP MCP）</strong>
          <button
            className="btn btn-sm"
            onClick={() => {
              navigator.clipboard.writeText(mcpSnippet);
              onCopy('MCP 配置已复制到剪贴板');
            }}
          >
            <Copy size={13} /> 复制 JSON
          </button>
        </div>
        <p style={{ color: 'var(--muted)', fontSize: 13, marginTop: 0 }}>
          将下方配置贴入 Claude Code / Cursor / Antigravity / 自定义 Agent 客户端即可直接调用 24 个高内聚运维工具（覆盖应用发布/本地镜像/网站管理/计划任务/一键备份/故障诊断，L0 只读 / L1 自动回滚 / L2 飞书审批）。
        </p>
        <div className="code-box">{mcpSnippet}</div>
      </div>
    </div>
  );
}
