import React, { useRef, useState } from 'react';
import { Layers, Plus, Trash2, Upload, Sparkles } from 'lucide-react';
import { ApiClient, LocalImageItem, PruneResult } from '../api';

interface Props {
  client: ApiClient;
  images: LocalImageItem[];
  isAdmin: boolean;
  onRefresh: () => void;
  onToast: (msg: string, error?: boolean) => void;
  onDeployFromImage: (imageTag: string) => void;
}

export default function ImagesView({ client, images, isAdmin, onRefresh, onToast, onDeployFromImage }: Props) {
  const [uploading, setUploading] = useState(false);
  const [pruning, setPruning] = useState(false);
  const fileRef = useRef<HTMLInputElement>(null);

  const handleUpload = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setUploading(true);
    try {
      const res = await client.uploadFile<{ loaded_tags: string[] }>('/api/images/load', file);
      onToast(`镜像导入成功：${(res.loaded_tags || []).join(', ')}`);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    } finally {
      setUploading(false);
    }
  };

  const handlePrune = async () => {
    setPruning(true);
    try {
      const res = await client.request<PruneResult>('/api/images/prune', { method: 'POST' });
      onToast(`已清理 ${res.images_deleted} 个悬空镜像，释放 ${res.space_reclaimed_mb.toFixed(1)} MB 空间`);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    } finally {
      setPruning(false);
    }
  };

  const handleRemove = async (ref: string) => {
    if (!window.confirm(`确认删除本地镜像 ${ref}？`)) return;
    try {
      await client.request(`/api/images/${encodeURIComponent(ref)}`, { method: 'DELETE' });
      onToast(`已删除镜像 ${ref}`);
      onRefresh();
    } catch (err) {
      onToast(err instanceof Error ? err.message : String(err), true);
    }
  };

  const totalSizeMB = images.reduce((acc, i) => acc + i.size_mb, 0);

  return (
    <section className="card">
      <input
        ref={fileRef}
        type="file"
        accept=".tar,.gz,.tgz"
        style={{ display: 'none' }}
        onChange={handleUpload}
      />

      <div className="card-header">
        <div>
          <strong>
            <Layers size={15} style={{ verticalAlign: -2, marginRight: 6 }} />
            宿主机本地 Docker 镜像（{images.length} 个 · 共 {totalSizeMB.toFixed(1)} MB）
          </strong>
          <div style={{ fontSize: 12, color: 'var(--muted)', marginTop: 4 }}>
            支持直接复用宿主机 <span className="mono">docker build</span> / <span className="mono">docker load</span> 的本地镜像，或直接上传 <span className="mono">docker save my-api:v1 | gzip &gt; my-api.tar.gz</span> 离线包。
          </div>
        </div>
        <div className="actions-row">
          <button className="btn btn-sm" onClick={handlePrune} disabled={pruning}>
            <Sparkles size={13} /> {pruning ? '清理中...' : '清理悬空镜像'}
          </button>
          <button className="btn btn-sm btn-primary" onClick={() => fileRef.current?.click()} disabled={uploading}>
            <Upload size={13} /> {uploading ? '导入中...' : '上传 .tar / .tar.gz 镜像'}
          </button>
        </div>
      </div>

      {images.length === 0 ? (
        <p style={{ color: 'var(--muted)' }}>本机暂无 Docker 镜像</p>
      ) : (
        <div className="table-wrap">
          <table>
            <thead>
              <tr>
                <th>镜像标签 (Repo:Tag)</th>
                <th>Image ID</th>
                <th>体积</th>
                <th>关联应用</th>
                <th>创建时间</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              {images.map((img) => {
                const primaryTag = img.repo_tags?.[0] || img.id;
                const inUse = img.in_use_by && img.in_use_by.length > 0;
                return (
                  <tr key={img.id + primaryTag}>
                    <td className="mono">
                      {img.repo_tags && img.repo_tags.length > 0 ? (
                        img.repo_tags.map((t) => (
                          <div key={t}>{t}</div>
                        ))
                      ) : (
                        <span style={{ color: 'var(--muted)' }}>&lt;none&gt;</span>
                      )}
                    </td>
                    <td className="mono" style={{ color: 'var(--muted)' }}>{img.id}</td>
                    <td className="mono">{img.size_mb.toFixed(1)} MB</td>
                    <td>
                      {inUse ? (
                        img.in_use_by!.map((a) => (
                          <span key={a} className="badge badge-green mono" style={{ marginRight: 4 }}>
                            {a}
                          </span>
                        ))
                      ) : (
                        <span className="badge badge-gray">未使用</span>
                      )}
                    </td>
                    <td className="mono">{new Date(img.created_at).toLocaleString()}</td>
                    <td>
                      <div className="actions-row">
                        {img.repo_tags && img.repo_tags.length > 0 && (
                          <button
                            className="btn btn-sm btn-primary"
                            onClick={() => onDeployFromImage(primaryTag)}
                          >
                            <Plus size={12} /> 以此镜像开站
                          </button>
                        )}
                        {isAdmin && (
                          <button
                            className="btn btn-sm btn-danger"
                            disabled={Boolean(inUse)}
                            title={inUse ? '正在被应用使用，无法直接删除' : '删除镜像'}
                            onClick={() => handleRemove(primaryTag)}
                          >
                            <Trash2 size={12} />
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
