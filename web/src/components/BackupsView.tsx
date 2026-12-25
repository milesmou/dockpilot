import React, { useState } from 'react';
import { Cloud, CloudOff, Database, Download, HardDrive, Plus, Settings, Trash2 } from 'lucide-react';
import { ApiClient, BackupConfig, BackupRecordItem, BackupTargetType } from '../api';

interface Props {
  client: ApiClient;
  token: string;
  backups: BackupRecordItem[];
  config: BackupConfig | null;
  isAdmin: boolean;
  onRefresh: () => void;
  onToast: (msg: string, error?: boolean) => void;
}

export default function BackupsView({ client, token, backups, config, isAdmin, onRefresh, onToast }: Props) {
  const [runningSys, setRunningSys] = useState(false);
  const [showCustom, setShowCustom] = useState(false);
  const [showS3, setShowS3] = useState(false);

  const runSystemBackup = async () => {
    setRunningSys(true);
    try {
      const res = await client.request<{ backup: BackupRecordItem }>('/api/backups/run', {
        method: 'POST',
        body: JSON.stringify({ name: 'system', target_type: 'system' }),
      });
      const b = res.backup;
      onToast(`整机备份完成：${b.filename} (${formatSize(b.size_bytes)})${b.remote_synced ? ' · 已同步到机外对象存储' : ''}`);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    } finally {
      setRunningSys(false);
    }
  };

  const handleDownload = async (rec: BackupRecordItem) => {
    try {
      const res = await fetch(`/api/backups/${encodeURIComponent(rec.id)}/download`, {
        headers: { Authorization: `Bearer ${token}` },
      });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = rec.filename;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const handleDelete = async (rec: BackupRecordItem) => {
    if (!window.confirm(`确认删除备份 ${rec.filename}？（若已同步到 OSS/R2/S3 也会一并清理）`)) return;
    try {
      await client.request(`/api/backups/${encodeURIComponent(rec.id)}`, { method: 'DELETE' });
      onToast(`已删除备份 ${rec.filename}`);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const s3Configured = Boolean(config?.s3_endpoint && config?.s3_bucket && config?.s3_access_key);

  return (
    <section>
      <div className="card-header" style={{ marginBottom: 16 }}>
        <div style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
          <span className={`badge ${s3Configured ? 'badge-green' : 'badge-amber'}`}>
            {s3Configured ? <Cloud size={12} /> : <CloudOff size={12} />}
            {s3Configured ? `机外同步已启用 (${config?.s3_bucket} · 保留 ${config?.keep_count} 份)` : '仅本地备份（未配置 OSS / R2 / S3）'}
          </span>
        </div>
        <div className="actions-row">
          {isAdmin && (
            <button className="btn btn-sm" onClick={() => setShowS3(!showS3)}>
              <Settings size={13} /> {showS3 ? '收起 OSS/R2/S3 配置' : '配置 OSS / R2 / S3'}
            </button>
          )}
          <button className="btn btn-sm" onClick={() => setShowCustom(true)}>
            <Plus size={13} /> 数据库 / 目录备份
          </button>
          <button className="btn btn-sm btn-primary" disabled={runningSys} onClick={runSystemBackup}>
            <HardDrive size={13} /> {runningSys ? '备份中...' : '一键整机热备'}
          </button>
        </div>
      </div>

      {showS3 && isAdmin && config && (
        <S3ConfigCard
          initial={config}
          onSave={async (next) => {
            await client.request('/api/backups/config', { method: 'PUT', body: JSON.stringify(next) });
            onToast('备份存储配置已保存');
            onRefresh();
          }}
          onTest={async () => {
            await client.request('/api/backups/test-s3', { method: 'POST' });
            onToast('OSS / R2 / S3 写入与删除探针测试通过！');
          }}
          onError={(msg) => onToast(msg, true)}
        />
      )}

      {backups.length === 0 ? (
        <div className="empty-state">
          <div className="empty-icon"><Database size={22} /></div>
          <h3 className="empty-title">还没有备份记录</h3>
          <p className="empty-desc">
            「一键整机热备」会通过 SQLite VACUUM INTO 安全打包数据库、全部 Caddy 网站配置与 .env 密钥文件；配置阿里云 OSS / Cloudflare R2 / S3 后会自动上传并滚动保留。
          </p>
          <button className="btn btn-primary" disabled={runningSys} onClick={runSystemBackup}>
            <HardDrive size={14} /> 立即创建第一次整机备份
          </button>
        </div>
      ) : (
        <div className="card">
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>时间</th>
                  <th>文件名</th>
                  <th>类型</th>
                  <th>目标</th>
                  <th>体积</th>
                  <th>机外同步</th>
                  <th>状态</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {backups.map((b) => (
                  <tr key={b.id}>
                    <td className="mono">{new Date(b.created_at).toLocaleString()}</td>
                    <td className="mono">{b.filename}</td>
                    <td><span className="badge badge-blue mono">{b.target_type}</span></td>
                    <td className="mono">{b.target_ref}</td>
                    <td className="mono">{formatSize(b.size_bytes)}</td>
                    <td>
                      {b.remote_synced ? (
                        <span className="badge badge-green" title={b.remote_key}><Cloud size={11} /> 已上传</span>
                      ) : (
                        <span className="badge badge-gray">仅本地</span>
                      )}
                    </td>
                    <td>
                      <span className={`badge ${b.status === 'ok' ? 'badge-green' : 'badge-red'}`} title={b.error}>
                        {b.status}
                      </span>
                    </td>
                    <td>
                      <div className="actions-row">
                        {isAdmin && b.status === 'ok' && (
                          <button className="btn btn-sm" onClick={() => handleDownload(b)} title="下载本地备份">
                            <Download size={12} /> 下载
                          </button>
                        )}
                        {isAdmin && (
                          <button className="btn btn-sm btn-danger" onClick={() => handleDelete(b)}>
                            <Trash2 size={12} />
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {showCustom && (
        <CustomBackupModal
          onClose={() => setShowCustom(false)}
          onSubmit={async (payload) => {
            const res = await client.request<{ backup: BackupRecordItem }>('/api/backups/run', {
              method: 'POST',
              body: JSON.stringify(payload),
            });
            onToast(`备份成功：${res.backup.filename} (${formatSize(res.backup.size_bytes)})`);
            setShowCustom(false);
            onRefresh();
          }}
        />
      )}
    </section>
  );
}

function S3ConfigCard({
  initial,
  onSave,
  onTest,
  onError,
}: {
  initial: BackupConfig;
  onSave: (cfg: BackupConfig) => Promise<void>;
  onTest: () => Promise<void>;
  onError: (msg: string) => void;
}) {
  const [form, setForm] = useState<BackupConfig>(initial);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);

  const applyPreset = (provider: 'oss' | 'r2' | 'minio') => {
    if (provider === 'oss') {
      setForm({ ...form, s3_endpoint: 'https://oss-cn-hangzhou.aliyuncs.com', s3_region: 'cn-hangzhou', s3_path_style: false });
    } else if (provider === 'r2') {
      setForm({ ...form, s3_endpoint: 'https://<account-id>.r2.cloudflarestorage.com', s3_region: 'auto', s3_path_style: true });
    } else {
      setForm({ ...form, s3_endpoint: 'http://127.0.0.1:9000', s3_region: 'us-east-1', s3_path_style: true });
    }
  };

  return (
    <form
      className="card"
      onSubmit={async (e) => {
        e.preventDefault();
        setSaving(true);
        try {
          await onSave(form);
        } catch (ex) {
          onError(ex instanceof Error ? ex.message : String(ex));
        } finally {
          setSaving(false);
        }
      }}
    >
      <div className="card-header">
        <strong>对象存储机外同步配置（AWS SigV4 兼容：阿里云 OSS / Cloudflare R2 / S3 / MinIO）</strong>
        <div className="actions-row">
          <button type="button" className="btn btn-sm" onClick={() => applyPreset('oss')}>阿里云 OSS 模板</button>
          <button type="button" className="btn btn-sm" onClick={() => applyPreset('r2')}>Cloudflare R2 模板</button>
          <button type="button" className="btn btn-sm" onClick={() => applyPreset('minio')}>MinIO 模板</button>
        </div>
      </div>

      <div className="form-grid">
        <div className="field">
          <label>Endpoint URL</label>
          <input className="input mono" placeholder="https://oss-cn-hangzhou.aliyuncs.com" value={form.s3_endpoint} onChange={(e) => setForm({ ...form, s3_endpoint: e.target.value })} />
        </div>
        <div className="field">
          <label>Bucket 名称（阿里云 OSS 不可含下划线）</label>
          <input className="input mono" placeholder="my-dockpilot-backups" value={form.s3_bucket} onChange={(e) => setForm({ ...form, s3_bucket: e.target.value })} />
        </div>
        <div className="field">
          <label>Region（OSS 如 cn-hangzhou；R2 填 auto）</label>
          <input className="input mono" value={form.s3_region} onChange={(e) => setForm({ ...form, s3_region: e.target.value })} />
        </div>
        <div className="field">
          <label>对象路径前缀 & 滚动保留份数</label>
          <div style={{ display: 'flex', gap: 8 }}>
            <input className="input mono" placeholder="dockpilot-backups" value={form.s3_prefix} onChange={(e) => setForm({ ...form, s3_prefix: e.target.value })} />
            <input className="input" type="number" min={1} max={100} style={{ width: 90 }} value={form.keep_count} onChange={(e) => setForm({ ...form, keep_count: Number(e.target.value) })} />
          </div>
        </div>
        <div className="field">
          <label>Access Key ID</label>
          <input className="input mono" value={form.s3_access_key} onChange={(e) => setForm({ ...form, s3_access_key: e.target.value })} />
        </div>
        <div className="field">
          <label>Access Key Secret</label>
          <input className="input mono" type="password" value={form.s3_secret_key} onChange={(e) => setForm({ ...form, s3_secret_key: e.target.value })} />
        </div>
      </div>

      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
        <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, fontSize: 13, color: 'var(--muted)' }}>
          <input type="checkbox" checked={form.s3_path_style} onChange={(e) => setForm({ ...form, s3_path_style: e.target.checked })} />
          使用 Path-Style 寻址（R2 / MinIO 勾选，阿里云 OSS 会自动切为虚拟主机模式）
        </label>
        <div className="actions-row">
          <button
            type="button"
            className="btn btn-sm"
            disabled={testing}
            onClick={async () => {
              setTesting(true);
              try {
                await onSave(form);
                await onTest();
              } catch (ex) {
                onError(ex instanceof Error ? ex.message : String(ex));
              } finally {
                setTesting(false);
              }
            }}
          >
            {testing ? '测试中...' : '保存并测试连通性'}
          </button>
          <button type="submit" className="btn btn-sm btn-primary" disabled={saving}>
            {saving ? '保存中...' : '保存配置'}
          </button>
        </div>
      </div>
    </form>
  );
}

function CustomBackupModal({
  onClose,
  onSubmit,
}: {
  onClose: () => void;
  onSubmit: (payload: Record<string, unknown>) => Promise<void>;
}) {
  const [name, setName] = useState('');
  const [targetType, setTargetType] = useState<BackupTargetType>('postgres');
  const [container, setContainer] = useState('');
  const [dbUser, setDBUser] = useState('postgres');
  const [dbPassword, setDBPassword] = useState('');
  const [dbName, setDBName] = useState('');
  const [dirPath, setDirPath] = useState('www');
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState('');

  return (
    <div className="modal-backdrop" onClick={onClose}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="card-header">
          <strong>创建数据库 / 目录备份</strong>
          <button className="btn btn-sm" onClick={onClose}>取消</button>
        </div>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            setSubmitting(true);
            setErr('');
            try {
              await onSubmit({
                name: name.trim(),
                target_type: targetType,
                container: container.trim(),
                db_user: dbUser.trim(),
                db_password: dbPassword,
                db_name: dbName.trim(),
                dir_path: dirPath.trim(),
              });
            } catch (ex) {
              setErr(ex instanceof Error ? ex.message : String(ex));
            } finally {
              setSubmitting(false);
            }
          }}
        >
          <div className="form-grid">
            <div className="field">
              <label>备份名称标识（可选）</label>
              <input className="input mono" placeholder="prod-pg" value={name} onChange={(e) => setName(e.target.value)} />
            </div>
            <div className="field">
              <label>备份类型</label>
              <select className="select" value={targetType} onChange={(e) => setTargetType(e.target.value as BackupTargetType)}>
                <option value="postgres">PostgreSQL 容器 (pg_dump)</option>
                <option value="mysql">MySQL 容器 (mysqldump)</option>
                <option value="redis">Redis 容器 (dump.rdb)</option>
                <option value="dir">数据目录打包 (www / apps)</option>
                <option value="system">整机控制面热备</option>
              </select>
            </div>
          </div>

          {(targetType === 'postgres' || targetType === 'mysql' || targetType === 'redis') && (
            <div className="field">
              <label>数据库容器名</label>
              <input className="input mono" required placeholder="dp-billing-postgres-1" value={container} onChange={(e) => setContainer(e.target.value)} />
            </div>
          )}

          {(targetType === 'postgres' || targetType === 'mysql') && (
            <div className="form-grid">
              <div className="field">
                <label>数据库用户名</label>
                <input className="input mono" value={dbUser} onChange={(e) => setDBUser(e.target.value)} />
              </div>
              <div className="field">
                <label>数据库名（留空备份全部）</label>
                <input className="input mono" value={dbName} onChange={(e) => setDBName(e.target.value)} />
              </div>
            </div>
          )}

          {targetType === 'mysql' && (
            <div className="field">
              <label>MySQL 密码</label>
              <input className="input mono" type="password" value={dbPassword} onChange={(e) => setDBPassword(e.target.value)} />
            </div>
          )}

          {targetType === 'dir' && (
            <div className="field">
              <label>相对数据目录路径（例如 www/docs 或 apps/orders）</label>
              <input className="input mono" required value={dirPath} onChange={(e) => setDirPath(e.target.value)} />
            </div>
          )}

          {err && <p style={{ color: '#f87171', fontSize: 13 }}>{err}</p>}
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <button className="btn" type="button" onClick={onClose}>取消</button>
            <button className="btn btn-primary" type="submit" disabled={submitting}>
              {submitting ? '备份中...' : '立即执行备份'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}

function formatSize(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 B';
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
}
