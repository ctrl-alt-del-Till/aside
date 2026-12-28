import { FormEvent, useCallback, useEffect, useState } from 'react'
import { KeyRound, RefreshCw, Search, Shield, ShieldOff, Trash2, Unlink } from 'lucide-react'
import { api } from '../api'
import type { AdminOverview, AdminUser } from '../types'
import { fmtDate, t } from '../i18n'
import { tn } from '../i18n/rich'

interface Props {
  currentUserId: string
  notify: (msg: string) => void
}

export function AdminView({ currentUserId, notify }: Props) {
  const [data, setData] = useState<AdminOverview | null>(null)
  const [loading, setLoading] = useState(true)
  const [filter, setFilter] = useState('')
  const [resetTarget, setResetTarget] = useState<AdminUser | null>(null)
  const [newPassword, setNewPassword] = useState('')
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null)
  const [busyId, setBusyId] = useState<string | null>(null)

  const load = useCallback(async () => {
    setLoading(true)
    try {
      const res = await api.adminListUsers()
      setData(res)
    } catch (err) {
      notify(err instanceof Error ? err.message : t('admin.loadFailed'))
    } finally {
      setLoading(false)
    }
  }, [notify])

  useEffect(() => {
    load()
  }, [load])

  async function handleResetPassword(e: FormEvent) {
    e.preventDefault()
    if (!resetTarget || newPassword.length < 8) return
    setBusyId(resetTarget.id)
    try {
      await api.adminResetPassword(resetTarget.id, newPassword)
      notify(t('admin.pwUpdated', { email: resetTarget.email }))
      setResetTarget(null)
      setNewPassword('')
    } catch (err) {
      notify(err instanceof Error ? err.message : t('admin.pwFailed'))
    } finally {
      setBusyId(null)
    }
  }

  async function handleDisconnectDiscogs(u: AdminUser) {
    setBusyId(u.id)
    try {
      await api.adminDisconnectDiscogs(u.id)
      notify(t('admin.discogsCleared', { email: u.email }))
      load()
    } catch (err) {
      notify(err instanceof Error ? err.message : t('admin.actionFailed'))
    } finally {
      setBusyId(null)
    }
  }

  async function handleToggleAdmin(u: AdminUser) {
    setBusyId(u.id)
    try {
      await api.adminSetRole(u.id, !u.is_admin)
      notify(!u.is_admin ? t('admin.nowAdmin', { email: u.email }) : t('admin.noLongerAdmin', { email: u.email }))
      load()
    } catch (err) {
      notify(err instanceof Error ? err.message : t('admin.roleFailed'))
    } finally {
      setBusyId(null)
    }
  }

  async function handleDeleteUser(u: AdminUser) {
    setBusyId(u.id)
    try {
      await api.adminDeleteUser(u.id)
      notify(t('admin.deleted', { email: u.email }))
      setConfirmDeleteId(null)
      load()
    } catch (err) {
      notify(err instanceof Error ? err.message : t('srv.account_delete_failed'))
    } finally {
      setBusyId(null)
    }
  }

  const users = (data?.users || []).filter((u) => {
    const q = filter.trim().toLowerCase()
    if (!q) return true
    return (
      u.email.toLowerCase().includes(q) ||
      u.username.toLowerCase().includes(q) ||
      u.discogs_username.toLowerCase().includes(q)
    )
  })

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}>
        <div>
          <h2 style={{ fontSize: '1.35rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
            <Shield size={20} color="#f59e0b" /> {t('admin.title')}
          </h2>
          <p style={{ color: 'var(--text-muted)', fontSize: '0.86rem' }}>
            {t('admin.intro')}
          </p>
        </div>
        <button className="btn btn-secondary btn-sm" onClick={load} disabled={loading}>
          <RefreshCw size={15} /> {t('admin.refresh')}
        </button>
      </div>

      {data && (
        <div className="stats-grid">
          <div className="stat-card">
            <div className="stat-label">{t('admin.users')}</div>
            <div className="stat-value">{data.summary.total_users}</div>
          </div>
          <div className="stat-card">
            <div className="stat-label">{t('admin.items')}</div>
            <div className="stat-value" style={{ color: 'var(--accent)' }}>
              {data.summary.total_items}
            </div>
          </div>
          <div className="stat-card">
            <div className="stat-label">{t('admin.linked')}</div>
            <div className="stat-value" style={{ color: 'var(--green)' }}>
              {data.summary.discogs_connected}
            </div>
          </div>
          <div className="stat-card">
            <div className="stat-label">{t('admin.photos')}</div>
            <div className="stat-value">{data.summary.total_photos}</div>
          </div>
        </div>
      )}

      <div className="search-box">
        <Search size={17} />
        <input
          className="input"
          placeholder={t('admin.filter')}
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
      </div>

      {loading && !data ? (
        <div className="empty-state">{t('admin.loading')}</div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          {users.map((u) => {
            const isSelf = u.id === currentUserId
            const busy = busyId === u.id
            return (
              <div key={u.id} className="card" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: 8 }}>
                  <div>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <strong style={{ fontSize: '0.98rem' }}>{u.username}</strong>
                      {u.is_admin && <span className="signed-pill">{t('nav.admin')}</span>}
                      {isSelf && <span className="pl-badge pl-neutral">{t('admin.you')}</span>}
                      {u.discogs_connected && (
                        <span className="pl-badge pl-pos">
                          Discogs{u.discogs_username ? `: @${u.discogs_username}` : ''}
                        </span>
                      )}
                    </div>
                    <div style={{ fontSize: '0.84rem', color: 'var(--text-muted)', marginTop: 2 }}>{u.email}</div>
                    <div style={{ fontSize: '0.78rem', color: 'var(--text-dim)', marginTop: 3 }}>
                      {t('admin.userLine', { date: fmtDate(u.created_at), items: u.item_count, photos: u.photo_count, currency: u.currency })}
                    </div>
                  </div>

                  <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      disabled={busy}
                      onClick={() => {
                        setResetTarget(u)
                        setNewPassword('')
                      }}
                    >
                      <KeyRound size={14} /> {t('admin.resetPw')}
                    </button>

                    {u.discogs_connected && (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        disabled={busy}
                        onClick={() => handleDisconnectDiscogs(u)}
                      >
                        <Unlink size={14} /> {t('admin.resetDiscogs')}
                      </button>
                    )}

                    {!isSelf && (
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        disabled={busy}
                        onClick={() => handleToggleAdmin(u)}
                      >
                        {u.is_admin ? <ShieldOff size={14} /> : <Shield size={14} />}
                        {u.is_admin ? t('admin.demote') : t('admin.makeAdmin')}
                      </button>
                    )}

                    {!isSelf &&
                      (confirmDeleteId === u.id ? (
                        <div style={{ display: 'flex', gap: 6 }}>
                          <button
                            type="button"
                            className="btn btn-danger btn-sm"
                            disabled={busy}
                            onClick={() => handleDeleteUser(u)}
                          >
                            {t('admin.confirmDelete')}
                          </button>
                          <button
                            type="button"
                            className="btn btn-secondary btn-sm"
                            onClick={() => setConfirmDeleteId(null)}
                          >
                            {t('common.cancel')}
                          </button>
                        </div>
                      ) : (
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          disabled={busy}
                          onClick={() => setConfirmDeleteId(u.id)}
                        >
                          <Trash2 size={14} /> {t('common.delete')}
                        </button>
                      ))}
                  </div>
                </div>
              </div>
            )
          })}
        </div>
      )}

      {resetTarget && (
        <div className="modal-backdrop" style={{ alignItems: 'center', padding: 16 }} onClick={() => setResetTarget(null)}>
          <div className="modal-panel" style={{ maxWidth: 420, borderRadius: 16 }} onClick={(e) => e.stopPropagation()}>
            <div className="modal-header">
              <h3 style={{ fontSize: '1rem', fontWeight: 700 }}>{t('admin.resetPwTitle')}</h3>
            </div>
            <form className="modal-body" onSubmit={handleResetPassword}>
              <p style={{ fontSize: '0.86rem', color: 'var(--text-muted)' }}>
                {tn('admin.resetPwText', { email: <strong>{resetTarget.email}</strong> })}
              </p>
              <input
                className="input"
                type="text"
                required
                minLength={8}
                placeholder={t('admin.tempPw')}
                value={newPassword}
                onChange={(e) => setNewPassword(e.target.value)}
              />
              <div style={{ display: 'flex', gap: 8, justifyContent: 'flex-end' }}>
                <button type="button" className="btn btn-secondary btn-sm" onClick={() => setResetTarget(null)}>
                  {t('common.cancel')}
                </button>
                <button type="submit" className="btn btn-primary btn-sm" disabled={newPassword.length < 8 || busyId === resetTarget.id}>
                  {t('admin.savePw')}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  )
}
