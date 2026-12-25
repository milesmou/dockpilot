import React, { useState } from 'react';
import { Clock, Play, Plus, Power, Trash2, CheckCircle2, AlertTriangle } from 'lucide-react';
import { ApiClient, BackupTargetType, CronJobItem, CronJobType, CronRunItem } from '../api';

interface Props {
  client: ApiClient;
  jobs: CronJobItem[];
  runs: CronRunItem[];
  onRefresh: () => void;
  onToast: (msg: string, error?: boolean) => void;
}

const PRESETS = [
  { label: '每天 03:00', value: '0 3 * * *' },
  { label: '每小时', value: '@hourly' },
  { label: '每 30 分钟', value: '@every 30m' },
  { label: '每周日 04:00', value: '0 4 * * 0' },
];

export default function CronView({ client, jobs, runs, onRefresh, onToast }: Props) {
  const [showCreate, setShowCreate] = useState(false);
  const [runningName, setRunningName] = useState<string | null>(null);
  const [outputModal, setOutputModal] = useState<{ title: string; text: string } | null>(null);

  const handleRunNow = async (name: string) => {
    setRunningName(name);
    try {
      const res = await client.request<{ run: CronRunItem }>(`/api/cron/${encodeURIComponent(name)}/run`, { method: 'POST' });
      if (res.run.status === 'ok') {
        onToast(`任务 ${name} 执行成功 (${res.run.duration_ms}ms)`);
      } else {
        onToast(`任务 ${name} 执行失败：${res.run.error}`, true);
      }
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    } finally {
      setRunningName(null);
    }
  };

  const handleToggle = async (job: CronJobItem) => {
    try {
      await client.request(`/api/cron/${encodeURIComponent(job.name)}`, {
        method: 'PUT',
        body: JSON.stringify({ enabled: !job.enabled }),
      });
      onToast(job.enabled ? `已暂停任务 ${job.name}` : `已启用任务 ${job.name}`);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const handleDelete = async (job: CronJobItem) => {
    if (!window.confirm(`确认删除计划任务 ${job.name}？`)) return;
    try {
      const res = await client.request<{ status: string }>(`/api/cron/${encodeURIComponent(job.name)}?reason=UI+delete`, {
        method: 'DELETE',
      });
      onToast(res.status === 'pending_approval' ? '已提交 L2 删除审批（并通知飞书）' : `已删除任务 ${job.name}`);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  return (
    <section>
      <div className="card-header" style={{ marginBottom: 16 }}>
        <div style={{ fontSize: 13, color: 'var(--muted)' }}>
          内置轻量调度器（不污染宿主机 crontab），支持定时清理镜像、定时机外备份、HTTP 触发与容器内 exec，失败自动推飞书告警。
        </div>
        <button className="btn btn-sm btn-primary" onClick={() => setShowCreate(true)}>
          <Plus size={14} /> 新建计划任务
        </button>
      </div>

      {jobs.length === 0 ? (
        <div className="empty-state" style={{ marginBottom: 18 }}>
          <div className="empty-icon"><Clock size={22} /></div>
          <h3 className="empty-title">暂无计划任务</h3>
          <p className="empty-desc">
            建议先建两个保底任务：每天凌晨 3 点自动执行「整机备份并同步 OSS/R2」、每周日凌晨 4 点「清理悬空 Docker 镜像」。
          </p>
          <button className="btn btn-primary" onClick={() => setShowCreate(true)}>
            <Plus size={14} /> 创建第一个计划任务
          </button>
        </div>
      ) : (
        <div className="app-list" style={{ marginBottom: 20 }}>
          {jobs.map((job) => (
            <div className="app-row" key={job.id} style={{ opacity: job.enabled ? 1 : 0.65 }}>
              <div>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                  <strong style={{ fontSize: 15.5 }}>{job.name}</strong>
                  <span className={`badge ${job.enabled ? 'badge-green' : 'badge-gray'}`}>
                    {job.enabled ? '运行中' : '已暂停'}
                  </span>
                  <span className="badge badge-blue mono">{job.type}</span>
                  <span className="badge badge-gray mono">{job.schedule}</span>
                  {job.last_status && (
                    <span className={`badge ${job.last_status === 'ok' ? 'badge-green' : 'badge-red'}`}>
                      {job.last_status === 'ok' ? <CheckCircle2 size={11} /> : <AlertTriangle size={11} />}
                      上次 {job.last_status} ({job.last_duration_ms}ms)
                    </span>
                  )}
                </div>
                <div className="app-meta">
                  {job.description && <span>{job.description}</span>}
                  {job.next_run_at && job.enabled && (
                    <span className="mono">下次执行：{new Date(job.next_run_at).toLocaleString()}</span>
                  )}
                  {job.last_output && (
                    <button
                      className="btn btn-ghost btn-sm"
                      style={{ padding: '1px 6px' }}
                      onClick={() => setOutputModal({ title: `最近输出：${job.name}`, text: job.last_output || '' })}
                    >
                      查看最近输出
                    </button>
                  )}
                </div>
              </div>
              <div className="actions-row">
                <button className="btn btn-sm btn-primary" disabled={runningName === job.name} onClick={() => handleRunNow(job.name)}>
                  <Play size={12} /> {runningName === job.name ? '执行中...' : '立即执行'}
                </button>
                <button className="btn btn-sm" onClick={() => handleToggle(job)}>
                  <Power size={12} /> {job.enabled ? '暂停' : '启用'}
                </button>
                <button className="btn btn-sm btn-danger" onClick={() => handleDelete(job)}>
                  <Trash2 size={12} />
                </button>
              </div>
            </div>
          ))}
        </div>
      )}

      {runs.length > 0 && (
        <div className="card">
          <div className="card-header">
            <strong>最近执行记录（最近 30 条）</strong>
          </div>
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>时间</th>
                  <th>任务</th>
                  <th>触发方式</th>
                  <th>结果</th>
                  <th>耗时</th>
                  <th>输出 / 错误</th>
                </tr>
              </thead>
              <tbody>
                {runs.slice(0, 30).map((r) => (
                  <tr key={r.id}>
                    <td className="mono">{new Date(r.created_at).toLocaleString()}</td>
                    <td className="mono">{r.job_name}</td>
                    <td className="mono">{r.trigger}</td>
                    <td>
                      <span className={`badge ${r.status === 'ok' ? 'badge-green' : 'badge-red'}`}>{r.status}</span>
                    </td>
                    <td className="mono">{r.duration_ms}ms</td>
                    <td className="mono" style={{ maxWidth: 380, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      {r.error || r.output || '-'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {showCreate && (
        <CreateCronModal
          onClose={() => setShowCreate(false)}
          onSubmit={async (payload) => {
            await client.request('/api/cron', { method: 'POST', body: JSON.stringify(payload) });
            onToast('计划任务已创建');
            setShowCreate(false);
            onRefresh();
          }}
        />
      )}

      {outputModal && (
        <div className="modal-backdrop" onClick={() => setOutputModal(null)}>
          <div className="modal" onClick={(e) => e.stopPropagation()}>
            <div className="card-header">
              <strong>{outputModal.title}</strong>
              <button className="btn btn-sm" onClick={() => setOutputModal(null)}>关闭</button>
            </div>
            <div className="code-box">{outputModal.text}</div>
          </div>
        </div>
      )}
    </section>
  );
}

function CreateCronModal({
  onClose,
  onSubmit,
}: {
  onClose: () => void;
  onSubmit: (payload: Record<string, unknown>) => Promise<void>;
}) {
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [schedule, setSchedule] = useState('0 3 * * *');
  const [type, setType] = useState<CronJobType>('backup');
  const [notifyOnFail, setNotifyOnFail] = useState(true);

  // Per-type fields
  const [httpMethod, setHttpMethod] = useState('POST');
  const [httpURL, setHttpURL] = useState('https://');
  const [httpBody, setHttpBody] = useState('');
  const [execContainer, setExecContainer] = useState('');
  const [execCmd, setExecCmd] = useState('');
  const [backupType, setBackupType] = useState<BackupTargetType>('system');
  const [backupContainer, setBackupContainer] = useState('');
  const [backupDBUser, setBackupDBUser] = useState('postgres');
  const [backupDBName, setBackupDBName] = useState('');

  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState('');

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setErr('');
    try {
      let payload: Record<string, unknown> = {};
      if (type === 'http') {
        payload = { method: httpMethod, url: httpURL.trim(), body: httpBody };
      } else if (type === 'docker_exec') {
        payload = { container: execContainer.trim(), shell_cmd: execCmd.trim() };
      } else if (type === 'backup') {
        payload = {
          target_type: backupType,
          container: backupContainer.trim(),
          db_user: backupDBUser.trim(),
          db_name: backupDBName.trim(),
        };
      }
      await onSubmit({
        name: name.trim(),
        description: description.trim(),
        schedule: schedule.trim(),
        type,
        payload,
        notify_on_fail: notifyOnFail,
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
          <strong>新建计划任务</strong>
          <button className="btn btn-sm" onClick={onClose}>取消</button>
        </div>
        <form onSubmit={handleSubmit}>
          <div className="form-grid">
            <div className="field">
              <label>任务名（小写字母/数字/连字符）</label>
              <input className="input mono" required placeholder="daily-backup" value={name} onChange={(e) => setName(e.target.value)} />
            </div>
            <div className="field">
              <label>任务类型</label>
              <select className="select" value={type} onChange={(e) => setType(e.target.value as CronJobType)}>
                <option value="backup">定时备份并同步 OSS/R2/S3</option>
                <option value="prune_images">自动清理悬空 Docker 镜像</option>
                <option value="http">定时调用 HTTP/API 接口</option>
                <option value="docker_exec">定时在容器内执行命令</option>
              </select>
            </div>
          </div>

          <div className="field">
            <label>Cron 表达式（标准 5 位 或 @hourly / @daily / @every 30m）</label>
            <input className="input mono" required value={schedule} onChange={(e) => setSchedule(e.target.value)} />
            <div className="actions-row" style={{ marginTop: 6 }}>
              {PRESETS.map((p) => (
                <button key={p.value} type="button" className="btn btn-sm" onClick={() => setSchedule(p.value)}>
                  {p.label} ({p.value})
                </button>
              ))}
            </div>
          </div>

          {type === 'http' && (
            <>
              <div className="form-grid">
                <div className="field">
                  <label>HTTP Method</label>
                  <select className="select" value={httpMethod} onChange={(e) => setHttpMethod(e.target.value)}>
                    <option value="GET">GET</option>
                    <option value="POST">POST</option>
                  </select>
                </div>
                <div className="field">
                  <label>请求 URL</label>
                  <input className="input mono" required value={httpURL} onChange={(e) => setHttpURL(e.target.value)} />
                </div>
              </div>
              <div className="field">
                <label>请求体（可选）</label>
                <input className="input mono" value={httpBody} onChange={(e) => setHttpBody(e.target.value)} />
              </div>
            </>
          )}

          {type === 'docker_exec' && (
            <div className="form-grid">
              <div className="field">
                <label>目标容器名</label>
                <input className="input mono" required placeholder="dp-orders" value={execContainer} onChange={(e) => setExecContainer(e.target.value)} />
              </div>
              <div className="field">
                <label>容器内 Shell 命令</label>
                <input className="input mono" required placeholder="node scripts/cleanup.js" value={execCmd} onChange={(e) => setExecCmd(e.target.value)} />
              </div>
            </div>
          )}

          {type === 'backup' && (
            <>
              <div className="form-grid">
                <div className="field">
                  <label>备份目标类型</label>
                  <select className="select" value={backupType} onChange={(e) => setBackupType(e.target.value as BackupTargetType)}>
                    <option value="system">整机控制面（SQLite 热备 + Caddy + .env）</option>
                    <option value="postgres">PostgreSQL 容器 (pg_dump)</option>
                    <option value="mysql">MySQL 容器 (mysqldump)</option>
                    <option value="redis">Redis 容器 (RDB)</option>
                  </select>
                </div>
                {backupType !== 'system' && (
                  <div className="field">
                    <label>数据库容器名</label>
                    <input className="input mono" required placeholder="postgres-main" value={backupContainer} onChange={(e) => setBackupContainer(e.target.value)} />
                  </div>
                )}
              </div>
              {(backupType === 'postgres' || backupType === 'mysql') && (
                <div className="form-grid">
                  <div className="field">
                    <label>数据库用户名</label>
                    <input className="input mono" value={backupDBUser} onChange={(e) => setBackupDBUser(e.target.value)} />
                  </div>
                  <div className="field">
                    <label>数据库名（留空备份全部库）</label>
                    <input className="input mono" value={backupDBName} onChange={(e) => setBackupDBName(e.target.value)} />
                  </div>
                </div>
              )}
            </>
          )}

          <div className="form-grid">
            <div className="field">
              <label>备注说明</label>
              <input className="input" placeholder="每日凌晨 3 点全量备份" value={description} onChange={(e) => setDescription(e.target.value)} />
            </div>
            <div className="field" style={{ display: 'flex', alignItems: 'flex-end', paddingBottom: 8 }}>
              <label style={{ display: 'inline-flex', alignItems: 'center', gap: 6, color: 'var(--text)', margin: 0 }}>
                <input type="checkbox" checked={notifyOnFail} onChange={(e) => setNotifyOnFail(e.target.checked)} />
                执行失败时发送飞书告警
              </label>
            </div>
          </div>

          {err && <p style={{ color: '#f87171', fontSize: 13 }}>{err}</p>}
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
            <button className="btn" type="button" onClick={onClose}>取消</button>
            <button className="btn btn-primary" type="submit" disabled={submitting}>
              {submitting ? '创建中...' : '创建任务'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
