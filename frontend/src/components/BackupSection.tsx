import { ChangeEvent, CSSProperties, useCallback, useEffect, useRef, useState } from 'react'
import { AlertTriangle, Archive, Download, FileJson, FileSpreadsheet, RotateCcw, Share2, Trash2 } from 'lucide-react'
import { api, saveFile } from '../api'
import type { BackupFileInfo, BackupStatus, CsvSeparator, RestorePreview } from '../types'
import { fmtDateTime, fmtNumber, hasKey, t, tm, tp, type MessageKey } from '../i18n'
import { Collapsible } from './Collapsible'

// Export, automatische Sicherungen und Wiederherstellung.
// Alles bleibt lokal; es wird nichts an Discogs gesendet.

function formatSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${fmtNumber(bytes / 1024, { maximumFractionDigits: 0 })} KB`
  return `${fmtNumber(bytes / 1024 / 1024, { maximumFractionDigits: 1 })} MB`
}

function canShareFile(file: File) {
  try {
    return typeof navigator.share === 'function' && typeof navigator.canShare === 'function' && navigator.canShare({ files: [file] })
  } catch {
    return false
  }
}

// Ein Eintrag der Liste: tägliche Sicherung (CSV und JSON desselben Tages)
// oder eine Sicherung vor einer Änderung.
interface BackupGroup {
  key: string
  kind: BackupFileInfo['kind']
  reason: string
  createdAt: string
  size: number
  files: BackupFileInfo[]
}

const dailyName = /^aside-(\d{4}-\d{2}-\d{2})\.(csv|json)$/

export function groupBackups(files: BackupFileInfo[]): BackupGroup[] {
  const groups = new Map<string, BackupGroup>()
  for (const f of files) {
    const m = f.kind === 'daily' ? dailyName.exec(f.name) : null
    const key = m ? 'daily:' + m[1] : f.name
    let g = groups.get(key)
    if (!g) {
      g = { key, kind: f.kind, reason: f.reason || (f.kind === 'daily' ? 'daily' : ''), createdAt: f.created_at, size: 0, files: [] }
      groups.set(key, g)
    }
    g.files.push(f)
    g.size += f.size
    if (f.created_at > g.createdAt) g.createdAt = f.created_at
  }
  const out = [...groups.values()]
  for (const g of out) g.files.sort((a, b) => a.format.localeCompare(b.format)) // CSV vor JSON
  return out.sort((a, b) => (a.createdAt < b.createdAt ? 1 : a.createdAt > b.createdAt ? -1 : a.key < b.key ? 1 : -1))
}

const reasonLabel = (reason: string) =>
  hasKey(`backup.reason.${reason}`) ? t(`backup.reason.${reason}` as MessageKey) : t('backup.beforeChange')

const SEPARATORS: CsvSeparator[] = ['semicolon', 'comma', 'tab']
const tableLabel = (table: string, fallback: string) => (hasKey(`backup.table.${table}`) ? t(`backup.table.${table}` as MessageKey) : fallback)

const errorBox: CSSProperties = {
  display: 'flex',
  gap: 8,
  alignItems: 'flex-start',
  padding: '10px 12px',
  borderRadius: 10,
  background: 'rgba(239, 68, 68, 0.12)',
  border: '1px solid rgba(239, 68, 68, 0.4)',
  color: '#fca5a5',
  fontSize: '0.84rem',
}

const mutedText: CSSProperties = { fontSize: '0.84rem', color: 'var(--text-muted)' }

export function BackupSection() {
  const [status, setStatus] = useState<BackupStatus | null>(null)
  const [files, setFiles] = useState<BackupFileInfo[]>([])
  const [separator, setSeparator] = useState<CsvSeparator>('semicolon')
  // Vorbereitete Datei: erst laden, dann in einem eigenen Tipp teilen.
  // So ruft der Tipp auf „Teilen“ navigator.share direkt auf (iOS verlangt das).
  const [prepared, setPrepared] = useState<{ key: string; file: File } | null>(null)
  const [loadingKey, setLoadingKey] = useState<string | null>(null)
  const [error, setError] = useState('')

  const [restoreText, setRestoreText] = useState('')
  const [restoreName, setRestoreName] = useState('')
  const [preview, setPreview] = useState<RestorePreview | null>(null)
  const [restoreBusy, setRestoreBusy] = useState(false)
  const [restoreError, setRestoreError] = useState('')
  const [restoreDone, setRestoreDone] = useState<string>('')
  const fileInput = useRef<HTMLInputElement>(null)

  const [deleting, setDeleting] = useState<string | null>(null)
  const [deleteError, setDeleteError] = useState('')
  const groups = groupBackups(files)
  const jsonCount = files.filter((f) => f.format === 'json').length

  async function removeGroup(g: BackupGroup, label: string) {
    const date = fmtDateTime(g.createdAt)
    const question = g.kind === 'daily' ? t('backup.deleteConfirmDaily', { label, date }) : t('backup.deleteConfirm', { label, date })
    if (!window.confirm(question)) return
    setDeleteError('')
    setDeleting(g.key)
    try {
      // Tägliche Sicherung: der Server löscht CSV und JSON des Tages zusammen.
      await api.deleteBackupFile(g.files[0].name)
    } catch (e) {
      setDeleteError(e instanceof Error ? e.message : t('backup.err.delete'))
    } finally {
      setDeleting(null)
      reload()
    }
  }

  const reload = useCallback(() => {
    api.backupStatus().then(setStatus).catch(() => setStatus(null))
    api.backupFiles().then((r) => setFiles(r.files)).catch(() => setFiles([]))
  }, [])

  useEffect(() => {
    reload()
  }, [reload])

  async function prepare(key: string, load: () => Promise<File>) {
    setError('')
    setPrepared(null)
    setLoadingKey(key)
    try {
      const file = await load()
      setPrepared({ key, file })
    } catch (e) {
      setError(e instanceof Error ? e.message : t('backup.err.load'))
    } finally {
      setLoadingKey(null)
    }
  }

  function share(file: File) {
    setError('')
    // Kein await davor: Der Aufruf muss direkt im Tipp passieren.
    navigator.share({ files: [file], title: file.name }).catch((e: unknown) => {
      if (e instanceof Error && e.name === 'AbortError') return // Abbruch durch Nutzer ist kein Fehler
      setError(t('backup.err.share'))
    })
  }

  function renderPrepared(k: string) {
    if (!prepared || prepared.key !== k) return null
    const { file } = prepared
    return (
      <div
        style={{
          display: 'flex',
          flexWrap: 'wrap',
          alignItems: 'center',
          gap: 8,
          padding: '10px 12px',
          borderRadius: 10,
          background: 'var(--accent-soft)',
        }}
      >
        <span style={{ fontSize: '0.84rem', flex: '1 1 100%', wordBreak: 'break-all' }}>
          {t('backup.ready')} <strong>{file.name}</strong> ({formatSize(file.size)})
        </span>
        {canShareFile(file) && (
          <button type="button" className="btn btn-primary btn-sm" onClick={() => share(file)}>
            <Share2 size={15} /> {t('backup.share')}
          </button>
        )}
        <button type="button" className="btn btn-secondary btn-sm" onClick={() => saveFile(file)}>
          <Download size={15} /> {t('backup.saveFile')}
        </button>
      </div>
    )
  }

  async function onRestoreFile(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]
    e.target.value = ''
    setPreview(null)
    setRestoreError('')
    setRestoreDone('')
    if (!file) return
    setRestoreBusy(true)
    try {
      const text = await file.text()
      const p = await api.restorePreview(text)
      setRestoreText(text)
      setRestoreName(file.name)
      setPreview(p)
    } catch (err) {
      setRestoreError(err instanceof Error ? err.message : t('srv.restore_preview_failed'))
    } finally {
      setRestoreBusy(false)
    }
  }

  async function doRestore() {
    if (!restoreText) return
    const ok = window.confirm(t('backup.confirmRestore'))
    if (!ok) return
    setRestoreBusy(true)
    setRestoreError('')
    try {
      const r = await api.restoreBackup(restoreText)
      setRestoreDone(
        t('backup.restored', {
          items: r.restored.collection_items ?? 0,
          wants: r.restored.wantlist_items ?? 0,
          playlists: r.restored.playlists ?? 0,
          backup: r.pre_restore_backup,
        }),
      )
      setPreview(null)
      setRestoreText('')
      reload()
    } catch (err) {
      setRestoreError(err instanceof Error ? err.message : t('backup.err.restore'))
    } finally {
      setRestoreBusy(false)
    }
  }

  const statusError = status && (!status.dir_writable ? status.dir_error : status.last_run_error)

  return (
    <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div>
        <h3 style={{ fontSize: '1rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
          <Archive size={18} color="var(--accent)" /> {t('backup.title')}
        </h3>
        <p style={{ ...mutedText, marginTop: 2 }}>
          {t('backup.intro')}
        </p>
      </div>

      {/* Status der automatischen Sicherung */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
        <div style={{ fontSize: '0.9rem' }}>
          {t('backup.lastAuto')}{' '}
          <strong>{status?.last_success_at ? fmtDateTime(status.last_success_at) : t('backup.noneYet')}</strong>
        </div>
        {status && (
          <div style={mutedText}>
            {t('backup.schedule', { schedule: tm(status.schedule), days: status.retention_days, keep: status.keep_min_daily, before: status.keep_before })}
            {status.next_run_at ? ` ${t('backup.next', { date: fmtDateTime(status.next_run_at) })}` : ''}
          </div>
        )}
        {statusError && (
          <div style={errorBox} role="alert">
            <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: 1 }} />
            <span>{tm(statusError)}</span>
          </div>
        )}
      </div>

      {/* Export */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: '0.84rem' }}>
          {t('backup.separator')}
          <select className="select" value={separator} onChange={(e) => setSeparator(e.target.value as CsvSeparator)}>
            {SEPARATORS.map((s) => (
              <option key={s} value={s}>
                {t(`backup.sep.${s}` as MessageKey)}
              </option>
            ))}
          </select>
        </label>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
          <button
            type="button"
            className="btn btn-primary"
            style={{ flex: '1 1 180px', minHeight: 44 }}
            disabled={loadingKey !== null}
            onClick={() => prepare('csv', () => api.exportCollection('csv', separator))}
          >
            <FileSpreadsheet size={16} /> {loadingKey === 'csv' ? t('backup.creating') : t('backup.exportCsv')}
          </button>
          <button
            type="button"
            className="btn btn-secondary"
            style={{ flex: '1 1 180px', minHeight: 44 }}
            disabled={loadingKey !== null}
            onClick={() => prepare('json', () => api.exportCollection('json'))}
          >
            <FileJson size={16} /> {loadingKey === 'json' ? t('backup.creating') : t('backup.exportJson')}
          </button>
        </div>
        {renderPrepared('csv')}
        {renderPrepared('json')}
        {error && (
          <div style={errorBox} role="alert">
            <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: 1 }} />
            <span>{error}</span>
          </div>
        )}
      </div>

      {/* Liste der Sicherungen: eingeklappt, Kopfzeile mit Anzahl und Gesamtgröße */}
      <Collapsible
        testId="backup-files"
        title={t('backup.files')}
        meta={t('backup.filesMeta', { n: groups.length, size: formatSize(groups.reduce((sum, g) => sum + g.size, 0)) })}
      >
        {groups.length === 0 && <div style={mutedText}>{t('backup.noFiles')}</div>}
        {groups.map((g) => {
          const label = reasonLabel(g.reason)
          const isLastJson = jsonCount > 0 && g.files.filter((f) => f.format === 'json').length === jsonCount
          return (
            <div key={g.key} data-testid="backup-entry" style={{ display: 'flex', flexDirection: 'column', gap: 6, paddingBottom: 6, borderBottom: '1px solid var(--border)' }}>
              <div style={{ minWidth: 0 }}>
                <div style={{ fontSize: '0.86rem', fontWeight: 600 }}>{label}</div>
                <div style={{ ...mutedText, fontSize: '0.76rem' }}>
                  {fmtDateTime(g.createdAt)} · {formatSize(g.size)}
                </div>
              </div>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
                {g.files.map((f) => (
                  <button
                    key={f.name}
                    type="button"
                    className="btn btn-secondary btn-sm"
                    style={{ minHeight: 36 }}
                    disabled={loadingKey !== null}
                    aria-label={t('backup.downloadFormat', { format: f.format.toUpperCase() })}
                    onClick={() => prepare('file:' + f.name, () => api.backupFile(f.name))}
                  >
                    <Download size={14} /> {loadingKey === 'file:' + f.name ? t('common.loading') : f.format.toUpperCase()}
                  </button>
                ))}
                <button
                  type="button"
                  className="btn btn-secondary btn-sm"
                  style={{ minHeight: 36, marginLeft: 'auto' }}
                  disabled={deleting !== null || isLastJson}
                  title={isLastJson ? t('backup.lastJsonHint') : undefined}
                  onClick={() => void removeGroup(g, label)}
                >
                  <Trash2 size={14} /> {t('backup.delete')}
                </button>
              </div>
              {isLastJson && <div style={{ ...mutedText, fontSize: '0.76rem' }}>{t('backup.lastJsonHint')}</div>}
              {g.files.map((f) => renderPrepared('file:' + f.name))}
            </div>
          )
        })}
        {deleteError && (
          <div style={errorBox} role="alert">
            <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: 1 }} />
            <span>{deleteError}</span>
          </div>
        )}
      </Collapsible>

      {/* Wiederherstellung */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        <div style={{ fontWeight: 600, fontSize: '0.9rem' }}>{t('backup.restore')}</div>
        <p style={mutedText}>{t('backup.restoreText')}</p>
        <input ref={fileInput} type="file" accept=".json,application/json" style={{ display: 'none' }} onChange={onRestoreFile} />
        <button
          type="button"
          className="btn btn-secondary"
          style={{ minHeight: 44 }}
          disabled={restoreBusy}
          onClick={() => fileInput.current?.click()}
        >
          <RotateCcw size={16} /> {restoreBusy && !preview ? t('backup.checking') : t('backup.chooseFile')}
        </button>

        {preview && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            <div style={mutedText}>
              {t('backup.previewFor')} <strong>{restoreName}</strong>, {t('backup.createdAt', { date: fmtDateTime(preview.exported_at) })}
            </div>
            <div style={{ overflowX: 'auto' }}>
              <table style={{ width: '100%', fontSize: '0.8rem', borderCollapse: 'collapse' }}>
                <thead>
                  <tr style={{ textAlign: 'right', color: 'var(--text-muted)' }}>
                    <th style={{ textAlign: 'left', padding: '4px 6px 4px 0' }}>{t('backup.col.area')}</th>
                    <th style={{ padding: 4 }}>{t('backup.col.file')}</th>
                    <th style={{ padding: 4 }}>{t('backup.col.now')}</th>
                    <th style={{ padding: 4 }}>{t('backup.col.new')}</th>
                    <th style={{ padding: 4 }}>{t('backup.col.changed')}</th>
                    <th style={{ padding: 4 }}>{t('backup.col.removed')}</th>
                  </tr>
                </thead>
                <tbody>
                  {preview.tables.map((tb) =>
                    tb.not_in_backup ? (
                      <tr key={tb.table} style={{ borderTop: '1px solid var(--border)', color: 'var(--text-muted)' }}>
                        <td style={{ padding: '4px 6px 4px 0' }}>{tableLabel(tb.table, tb.label)}</td>
                        <td colSpan={5} style={{ padding: 4 }}>
                          {t('backup.notInFile', { n: tb.current })}
                        </td>
                      </tr>
                    ) : (
                    <tr key={tb.table} style={{ textAlign: 'right', borderTop: '1px solid var(--border)' }}>
                      <td style={{ textAlign: 'left', padding: '4px 6px 4px 0' }}>{tableLabel(tb.table, tb.label)}</td>
                      <td style={{ padding: 4 }}>{tb.in_backup}</td>
                      <td style={{ padding: 4 }}>{tb.current}</td>
                      <td style={{ padding: 4 }}>{tb.new}</td>
                      <td style={{ padding: 4 }}>{tb.changed}</td>
                      <td style={{ padding: 4, color: tb.removed > 0 ? '#fca5a5' : undefined }}>{tb.removed}</td>
                    </tr>
                    ),
                  )}
                </tbody>
              </table>
            </div>
            {preview.missing_photos.length > 0 && (
              <div style={errorBox}>
                <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: 1 }} />
                <span>
                  {tp('backup.missingPhotos', preview.missing_photos.length)}
                  {preview.missing_photos.length <= 5 && <> ({preview.missing_photos.join(', ')})</>}
                </span>
              </div>
            )}
            {(preview.custom_values_lost ?? 0) > 0 && (
              <div style={errorBox} data-testid="restore-custom-lost">
                <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: 1 }} />
                <span>{tp('backup.customLost', preview.custom_values_lost ?? 0)}</span>
              </div>
            )}
            {(preview.custom_fields_renamed?.length ?? 0) > 0 && (
              <div style={mutedText}>{t('backup.customRenamed', { list: (preview.custom_fields_renamed ?? []).join(', ') })}</div>
            )}
            {(preview.custom_values_dropped ?? 0) > 0 && <div style={mutedText}>{tp('backup.customDropped', preview.custom_values_dropped ?? 0)}</div>}
            {preview.unknown_columns.length > 0 && (
              <div style={mutedText}>{t('backup.unknownColumns', { list: preview.unknown_columns.join(', ') })}</div>
            )}
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              <button type="button" className="btn btn-danger" style={{ flex: '1 1 160px', minHeight: 44 }} disabled={restoreBusy} onClick={doRestore}>
                {restoreBusy ? t('backup.restoring') : t('backup.restore')}
              </button>
              <button
                type="button"
                className="btn btn-secondary"
                style={{ flex: '1 1 120px', minHeight: 44 }}
                disabled={restoreBusy}
                onClick={() => {
                  setPreview(null)
                  setRestoreText('')
                }}
              >
                {t('common.cancel')}
              </button>
            </div>
          </div>
        )}
        {restoreError && (
          <div style={errorBox} role="alert">
            <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: 1 }} />
            <span>{restoreError}</span>
          </div>
        )}
        {restoreDone && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            <div style={{ fontSize: '0.84rem' }}>{restoreDone}</div>
            <button type="button" className="btn btn-primary" style={{ minHeight: 44 }} onClick={() => window.location.reload()}>
              {t('backup.reloadApp')}
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
