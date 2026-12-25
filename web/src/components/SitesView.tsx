import React, { useRef, useState } from 'react';
import {
  ArrowRightLeft,
  Code2,
  Edit3,
  FileArchive,
  FolderOpen,
  Globe,
  Lock,
  Plus,
  Power,
  ShieldCheck,
  Trash2,
  Upload,
} from 'lucide-react';
import { ApiClient, AppItem, SiteDetailResp, SiteItem, SiteListEntry, SiteType } from '../api';

interface Props {
  client: ApiClient;
  sites: SiteListEntry[];
  apps: AppItem[];
  baseDomain: string;
  onRefresh: () => void;
  onToast: (msg: string, error?: boolean) => void;
}

export default function SitesView({ client, sites, apps, baseDomain, onRefresh, onToast }: Props) {
  const [editing, setEditing] = useState<SiteItem | null>(null);
  const [showCreate, setShowCreate] = useState(false);
  const [detailModal, setDetailModal] = useState<SiteDetailResp | null>(null);
  const [uploadingSite, setUploadingSite] = useState<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const openDetail = async (name: string) => {
    try {
      const detail = await client.request<SiteDetailResp>(`/api/sites/${encodeURIComponent(name)}`);
      setDetailModal(detail);
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const toggleEnabled = async (site: SiteItem) => {
    try {
      await client.request(`/api/sites/${encodeURIComponent(site.name)}`, {
        method: 'PUT',
        body: JSON.stringify({ enabled: !site.enabled }),
      });
      onToast(site.enabled ? `已停用网站 ${site.name}` : `已启用网站 ${site.name} 并重载 Caddy`);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const handleDelete = async (site: SiteItem) => {
    if (!window.confirm(`确认删除网站 ${site.name}（${site.domain}）？（Agent 账号将进入 L2 审批队列）`)) return;
    try {
      const res = await client.request<{ status: string }>(`/api/sites/${encodeURIComponent(site.name)}?reason=UI+delete`, {
        method: 'DELETE',
      });
      if (res.status === 'pending_approval') {
        onToast('已提交 L2 删除网站审批请求（并通知飞书）');
      } else {
        onToast(`已删除网站 ${site.name}`);
      }
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const triggerZipUpload = (siteName: string) => {
    setUploadingSite(siteName);
    fileInputRef.current?.click();
  };

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file || !uploadingSite) return;
    try {
      const res = await client.uploadFile<{ files_deployed: number }>(
        `/api/sites/${encodeURIComponent(uploadingSite)}/upload`,
        file
      );
      onToast(`静态站点 ${uploadingSite} 已部署 ${res.files_deployed} 个文件`);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    } finally {
      setUploadingSite(null);
    }
  };

  return (
    <section>
      <input
        ref={fileInputRef}
        type="file"
        accept=".zip"
        style={{ display: 'none' }}
        onChange={handleFileChange}
      />

      <div className="card-header" style={{ marginBottom: 16 }}>
        <div style={{ fontSize: 13, color: 'var(--muted)' }}>
          共 <strong style={{ color: 'var(--text)' }}>{sites.length}</strong> 个网站（支持反代代理、静态网站 ZIP 部署、域名跳转与自动 HTTPS 续期）
        </div>
        <button className="btn btn-sm btn-primary" onClick={() => setShowCreate(true)}>
          <Plus size={14} /> 新建网站
        </button>
      </div>

      {sites.length === 0 ? (
        <div className="empty-state">
          <div className="empty-icon"><Globe size={22} /></div>
          <h3 className="empty-title">暂无配置网站</h3>
          <p className="empty-desc">
            创建 Docker 应用时会自动生成对应的反向代理网站；你也可以在此新建静态网站、多域名反代或 301/302 跳转。
          </p>
          <button className="btn btn-primary" onClick={() => setShowCreate(true)}>
            <Plus size={14} /> 创建第一个网站
          </button>
        </div>
      ) : (
        <div className="app-list">
          {sites.map(({ site, tls, shared_domain_count }) => {
            const pathPrefix = site.path_prefix && site.path_prefix !== '/' ? site.path_prefix : '';
            const fullURL = `${site.auto_https ? 'https' : 'http'}://${site.domain}${pathPrefix}`;
            return (
            <div className="app-row" key={site.id} style={{ opacity: site.enabled ? 1 : 0.65 }}>
              <div>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <strong style={{ fontSize: 16 }}>{site.name}</strong>
                  <span className={`badge ${site.enabled ? 'badge-green' : 'badge-gray'}`}>
                    {site.enabled ? '运行中' : '已停用'}
                  </span>
                  <TypeBadge type={site.type} />
                  {pathPrefix && (
                    <span className="badge badge-blue mono">
                      路径 {pathPrefix}{site.strip_prefix ? ' · 去前缀' : ''}
                    </span>
                  )}
                  {(shared_domain_count || 0) > 1 && (
                    <span className="badge badge-gray">共用域名 ({shared_domain_count})</span>
                  )}
                  {site.auto_https ? (
                    tls?.valid ? (
                      <span className={`badge ${tls.days_remaining < 14 ? 'badge-amber' : 'badge-green'}`}>
                        <ShieldCheck size={11} /> HTTPS 剩余 {tls.days_remaining} 天
                      </span>
                    ) : (
                      <span className="badge badge-amber" title={tls?.error || '待签发'}>
                        HTTPS {tls?.error ? '异常' : '自动'}
                      </span>
                    )
                  ) : (
                    <span className="badge badge-gray">仅 HTTP</span>
                  )}
                  {site.cors_enabled && <span className="badge badge-blue">CORS</span>}
                  {site.basic_auth_user && (
                    <span className="badge badge-amber">
                      <Lock size={11} /> BasicAuth
                    </span>
                  )}
                </div>

                <div className="app-meta">
                  <a
                    href={fullURL}
                    target="_blank"
                    rel="noreferrer"
                    className="mono"
                  >
                    <Globe size={12} style={{ verticalAlign: -1, marginRight: 4 }} />
                    {fullURL}
                  </a>
                  {site.aliases && site.aliases.length > 0 && (
                    <span className="mono">+{site.aliases.length} 别名 ({site.aliases.join(', ')})</span>
                  )}
                  {site.type === 'proxy' && (
                    <span className="mono">
                      → {site.app_name ? `app:${site.app_name} (${site.upstream})` : site.upstream}
                    </span>
                  )}
                  {site.type === 'static' && (
                    <span className="mono">
                      <FolderOpen size={12} style={{ verticalAlign: -1, marginRight: 4 }} />
                      /srv/www/{site.root_dir} {site.spa_fallback ? '(SPA)' : ''}
                    </span>
                  )}
                  {site.type === 'redirect' && (
                    <span className="mono">
                      <ArrowRightLeft size={12} style={{ verticalAlign: -1, marginRight: 4 }} />
                      {site.redirect_code || 301} → {site.redirect_url}
                    </span>
                  )}
                </div>
              </div>

              <div className="actions-row">
                {site.type === 'static' && (
                  <button className="btn btn-sm btn-primary" onClick={() => triggerZipUpload(site.name)}>
                    <Upload size={12} /> 上传 ZIP
                  </button>
                )}
                <button className="btn btn-sm" onClick={() => setEditing(site)}>
                  <Edit3 size={12} /> 配置
                </button>
                <button className="btn btn-sm" onClick={() => openDetail(site.name)}>
                  <Code2 size={12} /> Caddyfile
                </button>
                <button className="btn btn-sm" onClick={() => toggleEnabled(site)}>
                  <Power size={12} /> {site.enabled ? '停用' : '启用'}
                </button>
                <button className="btn btn-sm btn-danger" onClick={() => handleDelete(site)}>
                  <Trash2 size={12} />
                </button>
              </div>
            </div>
            );
          })}
        </div>
      )}

      {(showCreate || editing) && (
        <SiteFormModal
          initial={editing}
          apps={apps}
          baseDomain={baseDomain}
          onClose={() => {
            setShowCreate(false);
            setEditing(null);
          }}
          onSubmit={async (payload, isEdit, siteName) => {
            if (isEdit) {
              await client.request(`/api/sites/${encodeURIComponent(siteName)}`, {
                method: 'PUT',
                body: JSON.stringify(payload),
              });
              onToast(`网站 ${siteName} 配置已更新并重载 Caddy`);
            } else {
              await client.request('/api/sites', {
                method: 'POST',
                body: JSON.stringify(payload),
              });
              onToast(`网站 ${siteName} 已创建并生效`);
            }
            setShowCreate(false);
            setEditing(null);
            onRefresh();
          }}
        />
      )}

      {detailModal && (
        <div className="modal-backdrop" onClick={() => setDetailModal(null)}>
          <div className="modal" onClick={(e) => e.stopPropagation()}>
            <div className="card-header">
              <strong>
                <Code2 size={15} style={{ verticalAlign: -2 }} /> 网站详情：{detailModal.site.name}
              </strong>
              <button className="btn btn-sm" onClick={() => setDetailModal(null)}>
                关闭
              </button>
            </div>
            <div className="field">
              <label>实时生成的 Caddyfile（受 caddy validate 校验保护）</label>
              <div className="code-box">{detailModal.caddy_config}</div>
            </div>
            {detailModal.site.type === 'static' && (
              <div className="field">
                <label>
                  <FileArchive size={13} style={{ verticalAlign: -2 }} /> 静态目录文件（最多显示前 50 项）
                </label>
                <div className="code-box">
                  {detailModal.static_files && detailModal.static_files.length > 0
                    ? detailModal.static_files.join('\n')
                    : '(空目录)'}
                </div>
              </div>
            )}
            {detailModal.recent_errors && detailModal.recent_errors.length > 0 && (
              <div className="field">
                <label>最近 5xx / 慢请求记录（来自 Caddy JSON 访问日志）</label>
                <div className="code-box">
                  {detailModal.recent_errors
                    .map((e) => `${e.timestamp} [${e.status}] ${e.method} ${e.uri} (${e.duration_ms.toFixed(0)}ms)`)
                    .join('\n')}
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </section>
  );
}

function TypeBadge({ type }: { type: SiteType }) {
  if (type === 'static') return <span className="badge badge-blue">静态网站</span>;
  if (type === 'redirect') return <span className="badge badge-amber">域名跳转</span>;
  return <span className="badge badge-blue">反向代理</span>;
}

function SiteFormModal({
  initial,
  apps,
  baseDomain,
  onClose,
  onSubmit,
}: {
  initial: SiteItem | null;
  apps: AppItem[];
  baseDomain: string;
  onClose: () => void;
  onSubmit: (payload: Record<string, unknown>, isEdit: boolean, siteName: string) => Promise<void>;
}) {
  const isEdit = Boolean(initial);
  const [name, setName] = useState(initial?.name || '');
  const [description, setDescription] = useState(initial?.description || '');
  const [type, setType] = useState<SiteType>(initial?.type || 'proxy');
  const [domain, setDomain] = useState(initial?.domain || '');
  const [aliasesText, setAliasesText] = useState((initial?.aliases || []).join(', '));
  const [pathPrefix, setPathPrefix] = useState(initial?.path_prefix || '/');
  const [stripPrefix, setStripPrefix] = useState(initial ? initial.strip_prefix : false);
  const [appName, setAppName] = useState(initial?.app_name || '');
  const [upstream, setUpstream] = useState(initial?.upstream || '');
  const [healthPath, setHealthPath] = useState(initial?.health_path || '/health');
  const [redirectURL, setRedirectURL] = useState(initial?.redirect_url || 'https://');
  const [redirectCode, setRedirectCode] = useState(initial?.redirect_code || 301);
  const [autoHTTPS, setAutoHTTPS] = useState(initial ? initial.auto_https : true);
  const [enableGzip, setEnableGzip] = useState(initial ? initial.enable_gzip : true);
  const [spaFallback, setSPAFallback] = useState(initial ? initial.spa_fallback : true);
  const [corsEnabled, setCORSEnabled] = useState(initial ? initial.cors_enabled : false);
  const [maxBodyMB, setMaxBodyMB] = useState(initial?.max_body_mb || 0);
  const [basicAuthUser, setBasicAuthUser] = useState(initial?.basic_auth_user || '');
  const [basicAuthPass, setBasicAuthPass] = useState('');
  const [extraCaddy, setExtraCaddy] = useState(initial?.extra_caddy || '');
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState('');

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setErr('');
    try {
      const aliases = aliasesText
        .split(/[,\n]/)
        .map((s) => s.trim())
        .filter(Boolean);

      const payload: Record<string, unknown> = {
        description,
        type,
        domain: domain.trim(),
        aliases,
        path_prefix: pathPrefix.trim() || '/',
        strip_prefix: stripPrefix,
        auto_https: autoHTTPS,
        enable_gzip: enableGzip,
        spa_fallback: spaFallback,
        cors_enabled: corsEnabled,
        max_body_mb: Number(maxBodyMB) || 0,
        basic_auth_user: basicAuthUser.trim(),
        extra_caddy: extraCaddy,
      };
      if (!isEdit) payload.name = name.trim();
      if (basicAuthPass) payload.basic_auth_pass = basicAuthPass;
      if (isEdit && !basicAuthUser.trim()) payload.clear_auth = true;

      if (type === 'proxy') {
        payload.app_name = appName;
        payload.upstream = appName ? '' : upstream.trim();
        payload.health_path = healthPath.trim();
      } else if (type === 'redirect') {
        payload.redirect_url = redirectURL.trim();
        payload.redirect_code = Number(redirectCode);
      }

      await onSubmit(payload, isEdit, isEdit ? initial!.name : name.trim());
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
          <strong>{isEdit ? `编辑网站配置：${initial!.name}` : '新建网站（Caddy 自动 HTTPS）'}</strong>
          <button className="btn btn-sm" onClick={onClose}>
            取消
          </button>
        </div>

        <form onSubmit={handleSubmit}>
          <div className="form-grid">
            <div className="field">
              <label>网站标识（小写字母/数字/连字符）</label>
              <input
                className="input mono"
                required
                disabled={isEdit}
                placeholder="landing-web"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </div>
            <div className="field">
              <label>网站类型</label>
              <select className="select" value={type} onChange={(e) => setType(e.target.value as SiteType)}>
                <option value="proxy">反向代理（Docker 应用 / 自定义上游）</option>
                <option value="static">静态网站（React/Vue/HTML + ZIP 部署）</option>
                <option value="redirect">域名重定向（301 / 302 跳转）</option>
              </select>
            </div>
          </div>

          <div className="form-grid">
            <div className="field">
              <label>主域名（留空默认 {name || '<name>'}.{baseDomain}）</label>
              <input
                className="input mono"
                placeholder={`${name || 'site'}.${baseDomain}`}
                value={domain}
                onChange={(e) => setDomain(e.target.value)}
              />
            </div>
            <div className="field">
              <label>路径前缀（填不同路径如 /api/orders 可共用同一域名）</label>
              <input
                className="input mono"
                placeholder="/ 或 /api/orders 或 /docs"
                value={pathPrefix}
                onChange={(e) => setPathPrefix(e.target.value)}
              />
            </div>
          </div>

          <div className="form-grid">
            <div className="field">
              <label>附加域名别名（逗号分隔，自动签发 HTTPS）</label>
              <input
                className="input mono"
                placeholder="www.example.com, m.example.com"
                value={aliasesText}
                onChange={(e) => setAliasesText(e.target.value)}
              />
            </div>
            <div className="field" style={{ display: 'flex', alignItems: 'flex-end', paddingBottom: 8 }}>
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--text)', margin: 0 }}>
                <input
                  type="checkbox"
                  checked={stripPrefix}
                  disabled={!pathPrefix.trim() || pathPrefix.trim() === '/'}
                  onChange={(e) => setStripPrefix(e.target.checked)}
                />
                转发/伺服前自动去掉路径前缀（strip_prefix）
              </label>
            </div>
          </div>

          {type === 'proxy' && (
            <div className="form-grid">
              <div className="field">
                <label>关联托管 Docker App（可选）</label>
                <select className="select" value={appName} onChange={(e) => setAppName(e.target.value)}>
                  <option value="">-- 不关联，手动填上游地址 --</option>
                  {apps.map((a) => (
                    <option key={a.id} value={a.name}>
                      {a.name} ({a.mode} :{a.internal_port})
                    </option>
                  ))}
                </select>
              </div>
              {!appName ? (
                <div className="field">
                  <label>上游地址（容器名:端口 或 IP:端口）</label>
                  <input
                    className="input mono"
                    required
                    placeholder="my-service:8080"
                    value={upstream}
                    onChange={(e) => setUpstream(e.target.value)}
                  />
                </div>
              ) : (
                <div className="field">
                  <label>上游健康检查路径</label>
                  <input
                    className="input mono"
                    placeholder="/health"
                    value={healthPath}
                    onChange={(e) => setHealthPath(e.target.value)}
                  />
                </div>
              )}
            </div>
          )}

          {type === 'redirect' && (
            <div className="form-grid">
              <div className="field">
                <label>跳转目标 URL</label>
                <input
                  className="input mono"
                  required
                  placeholder="https://example.com"
                  value={redirectURL}
                  onChange={(e) => setRedirectURL(e.target.value)}
                />
              </div>
              <div className="field">
                <label>跳转状态码</label>
                <select className="select" value={redirectCode} onChange={(e) => setRedirectCode(Number(e.target.value))}>
                  <option value={301}>301 永久重定向</option>
                  <option value={302}>302 临时重定向</option>
                </select>
              </div>
            </div>
          )}

          <div className="field">
            <label>常用开关</label>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 16, fontSize: 13 }}>
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--text)', margin: 0 }}>
                <input type="checkbox" checked={autoHTTPS} onChange={(e) => setAutoHTTPS(e.target.checked)} />
                自动 HTTPS（Let&apos;s Encrypt 自动续期）
              </label>
              {type !== 'redirect' && (
                <>
                  <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--text)', margin: 0 }}>
                    <input type="checkbox" checked={enableGzip} onChange={(e) => setEnableGzip(e.target.checked)} />
                    Zstd / Gzip 压缩
                  </label>
                  <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--text)', margin: 0 }}>
                    <input type="checkbox" checked={corsEnabled} onChange={(e) => setCORSEnabled(e.target.checked)} />
                    开启 CORS 跨域
                  </label>
                </>
              )}
              {type === 'static' && (
                <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--text)', margin: 0 }}>
                  <input type="checkbox" checked={spaFallback} onChange={(e) => setSPAFallback(e.target.checked)} />
                  SPA 路由回退 (/index.html)
                </label>
              )}
            </div>
          </div>

          {type !== 'redirect' && (
            <div className="form-grid">
              <div className="field">
                <label>BasicAuth 用户名（留空关闭基础认证）</label>
                <input
                  className="input mono"
                  placeholder="可选，保护后台/测试站"
                  value={basicAuthUser}
                  onChange={(e) => setBasicAuthUser(e.target.value)}
                />
              </div>
              <div className="field">
                <label>BasicAuth 密码（{initial?.basic_auth_user ? '留空保持原密码' : '自动 bcrypt 加密'}）</label>
                <input
                  className="input mono"
                  type="password"
                  placeholder="可选"
                  value={basicAuthPass}
                  onChange={(e) => setBasicAuthPass(e.target.value)}
                />
              </div>
            </div>
          )}

          <div className="form-grid">
            <div className="field">
              <label>备注说明</label>
              <input className="input" placeholder="官网前端 / 订单 API 外部入口" value={description} onChange={(e) => setDescription(e.target.value)} />
            </div>
            {type !== 'redirect' && (
              <div className="field">
                <label>最大请求体大小 MB（0 表示不限制）</label>
                <input className="input" type="number" min={0} value={maxBodyMB} onChange={(e) => setMaxBodyMB(Number(e.target.value))} />
              </div>
            )}
          </div>

          <div className="field">
            <label>高级自定义 Caddyfile 片段（可选，保存前自动校验语法）</label>
            <textarea
              className="textarea"
              style={{ minHeight: 72 }}
              placeholder="# 例如：header Cache-Control &quot;public, max-age=3600&quot;"
              value={extraCaddy}
              onChange={(e) => setExtraCaddy(e.target.value)}
            />
          </div>

          {err && <p style={{ color: '#f87171', fontSize: 13 }}>{err}</p>}
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <button className="btn" type="button" onClick={onClose}>
              取消
            </button>
            <button className="btn btn-primary" type="submit" disabled={submitting}>
              {submitting ? '校验并重载 Caddy...' : isEdit ? '保存并重载' : '创建网站'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
