import { ChangeEvent, CSSProperties, useCallback, useEffect, useRef, useState } from 'react'
import { AlertTriangle, Archive, Download, FileJson, FileSpreadsheet, RotateCcw, Share2 } from 'lucide-react'
import { api, saveFile } from '../api'
import type { BackupFileInfo, BackupStatus, CsvSeparator, RestorePreview } from '../types'

// Export, automatische Sicherungen und Wiederherstellung.
// Alles bleibt lokal; es wird nichts an Discogs gesendet.

function formatDate(iso?: string) {
  if (!iso) return ''
  return new Date(iso).toLocaleString('de-DE', { dateStyle: 'medium', timeStyle: 'short' })
}

function formatSize(bytes: number) {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toLocaleString('de-DE', { maximumFractionDigits: 0 })} KB`
  return `${(bytes / 1024 / 1024).toLocaleString('de-DE', { maximumFractionDigits: 1 })} MB`
}

function canShareFile(file: File) {
  try {
    return typeof navigator.share === 'function' && typeof navigator.canShare === 'function' && navigator.canShare({ files: [file] })
  } catch {
    return false
  }
}

const separatorLabels: Record<CsvSeparator, string> = {
  semicolon: 'Semikolon (Excel deutsch)',
  comma: 'Komma',
  tab: 'Tabulator',
}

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
      setError(e instanceof Error ? e.message : 'Laden fehlgeschlagen')
    } finally {
      setLoadingKey(null)
    }
  }

  function share(file: File) {
    setError('')
    // Kein await davor: Der Aufruf muss direkt im Tipp passieren.
    navigator.share({ files: [file], title: file.name }).catch((e: unknown) => {
      if (e instanceof Error && e.name === 'AbortError') return // Abbruch durch Nutzer ist kein Fehler
      setError('Teilen nicht möglich. Bitte „Speichern“ verwenden.')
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
          Bereit: <strong>{file.name}</strong> ({formatSize(file.size)})
        </span>
        {canShareFile(file) && (
          <button type="button" className="btn btn-primary btn-sm" onClick={() => share(file)}>
            <Share2 size={15} /> Teilen
          </button>
        )}
        <button type="button" className="btn btn-secondary btn-sm" onClick={() => saveFile(file)}>
          <Download size={15} /> Speichern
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
      setRestoreError(err instanceof Error ? err.message : 'Vorschau fehlgeschlagen')
    } finally {
      setRestoreBusy(false)
    }
  }

  async function doRestore() {
    if (!restoreText) return
    const ok = window.confirm(
      'Alle lokalen Daten dieses Kontos werden durch die Sicherung ersetzt. Der aktuelle Stand wird vorher automatisch gesichert. Es wird nichts an Discogs gesendet.\n\nJetzt wiederherstellen?',
    )
    if (!ok) return
    setRestoreBusy(true)
    setRestoreError('')
    try {
      const r = await api.restoreBackup(restoreText)
      setRestoreDone(
        `Wiederhergestellt: ${r.restored.collection_items ?? 0} Exemplare, ${r.restored.wantlist_items ?? 0} Wantlist-Einträge, ${r.restored.playlists ?? 0} Playlists. Vorheriger Stand gesichert als ${r.pre_restore_backup}.`,
      )
      setPreview(null)
      setRestoreText('')
      reload()
    } catch (err) {
      setRestoreError(err instanceof Error ? err.message : 'Wiederherstellung fehlgeschlagen')
    } finally {
      setRestoreBusy(false)
    }
  }

  const statusError = status && (!status.dir_writable ? status.dir_error : status.last_run_error)

  return (
    <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
      <div>
        <h3 style={{ fontSize: '1rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
          <Archive size={18} color="var(--accent)" /> Sicherung
        </h3>
        <p style={{ ...mutedText, marginTop: 2 }}>
          Export und Sicherung betreffen nur die Daten in dieser App. Es wird nichts an Discogs gesendet.
        </p>
      </div>

      {/* Status der automatischen Sicherung */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
        <div style={{ fontSize: '0.9rem' }}>
          Letzte automatische Sicherung:{' '}
          <strong>{status?.last_success_at ? formatDate(status.last_success_at) : 'noch keine'}</strong>
        </div>
        {status && (
          <div style={mutedText}>
            {status.schedule}, {status.retention_days} Tage aufbewahrt, mindestens die {status.keep_min_daily} neuesten.
            {status.next_run_at ? ` Nächste: ${formatDate(status.next_run_at)}.` : ''}
          </div>
        )}
        {statusError && (
          <div style={errorBox} role="alert">
            <AlertTriangle size={16} style={{ flexShrink: 0, marginTop: 1 }} />
            <span>{statusError}</span>
          </div>
        )}
      </div>

      {/* Export */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: '0.84rem' }}>
          Trennzeichen für CSV
          <select className="select" value={separator} onChange={(e) => setSeparator(e.target.value as CsvSeparator)}>
            {(Object.keys(separatorLabels) as CsvSeparator[]).map((s) => (
              <option key={s} value={s}>
                {separatorLabels[s]}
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
            <FileSpreadsheet size={16} /> {loadingKey === 'csv' ? 'Wird erstellt…' : 'Sammlung exportieren'}
          </button>
          <button
            type="button"
            className="btn btn-secondary"
            style={{ flex: '1 1 180px', minHeight: 44 }}
            disabled={loadingKey !== null}
            onClick={() => prepare('json', () => api.exportCollection('json'))}
          >
            <FileJson size={16} /> {loadingKey === 'json' ? 'Wird erstellt…' : 'Vollsicherung (JSON)'}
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

      {/* Liste der Sicherungen */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
        <div style={{ fontWeight: 600, fontSize: '0.9rem' }}>Gespeicherte Sicherungen</div>
        {files.length === 0 && <div style={mutedText}>Noch keine Sicherungen vorhanden.</div>}
        {files.map((f) => (
          <div key={f.name} style={{ display: 'flex', flexDirection: 'column', gap: 6, paddingBottom: 6, borderBottom: '1px solid var(--border)' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
              <div style={{ flex: 1, minWidth: 0 }}>
                <div style={{ fontSize: '0.84rem', wordBreak: 'break-all' }}>{f.name}</div>
                <div style={{ ...mutedText, fontSize: '0.76rem' }}>
                  {f.kind === 'pre-restore' ? 'Vor Änderung · ' : ''}
                  {formatDate(f.created_at)} · {formatSize(f.size)}
                </div>
              </div>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                style={{ minHeight: 36 }}
                disabled={loadingKey !== null}
                onClick={() => prepare('file:' + f.name, () => api.backupFile(f.name))}
              >
                {loadingKey === 'file:' + f.name ? 'Lädt…' : 'Laden'}
              </button>
            </div>
            {renderPrepared('file:' + f.name)}
          </div>
        ))}
      </div>

      {/* Wiederherstellung */}
      <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
        <div style={{ fontWeight: 600, fontSize: '0.9rem' }}>Wiederherstellen</div>
        <p style={mutedText}>
          Ersetzt alle lokalen Daten dieses Kontos durch eine JSON-Sicherung. Vorher wird der aktuelle Stand automatisch
          gesichert. Fotodateien werden nie gelöscht.
        </p>
        <input ref={fileInput} type="file" accept=".json,application/json" style={{ display: 'none' }} onChange={onRestoreFile} />
        <button
          type="button"
          className="btn btn-secondary"
          style={{ minHeight: 44 }}
          disabled={restoreBusy}
          onClick={() => fileInput.current?.click()}
        >
          <RotateCcw size={16} /> {restoreBusy && !preview ? 'Wird geprüft…' : 'Sicherung auswählen…'}
        </button>

        {preview && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            <div style={mutedText}>
              Vorschau für <strong>{restoreName}</strong>, erstellt {formatDate(preview.exported_at)}
            </div>
            <div style={{ overflowX: 'auto' }}>
              <table style={{ width: '100%', fontSize: '0.8rem', borderCollapse: 'collapse' }}>
                <thead>
                  <tr style={{ textAlign: 'right', color: 'var(--text-muted)' }}>
                    <th style={{ textAlign: 'left', padding: '4px 6px 4px 0' }}>Bereich</th>
                    <th style={{ padding: 4 }}>Datei</th>
                    <th style={{ padding: 4 }}>Jetzt</th>
                    <th style={{ padding: 4 }}>Neu</th>
                    <th style={{ padding: 4 }}>Geändert</th>
                    <th style={{ padding: 4 }}>Entfällt</th>
                  </tr>
                </thead>
                <tbody>
                  {preview.tables.map((t) =>
                    t.not_in_backup ? (
                      <tr key={t.table} style={{ borderTop: '1px solid var(--border)', color: 'var(--text-muted)' }}>
                        <td style={{ padding: '4px 6px 4px 0' }}>{t.label}</td>
                        <td colSpan={5} style={{ padding: 4 }}>
                          nicht in der Datei, bleibt unverändert ({t.current})
                        </td>
                      </tr>
                    ) : (
                    <tr key={t.table} style={{ textAlign: 'right', borderTop: '1px solid var(--border)' }}>
                      <td style={{ textAlign: 'left', padding: '4px 6px 4px 0' }}>{t.label}</td>
                      <td style={{ padding: 4 }}>{t.in_backup}</td>
                      <td style={{ padding: 4 }}>{t.current}</td>
                      <td style={{ padding: 4 }}>{t.new}</td>
                      <td style={{ padding: 4 }}>{t.changed}</td>
                      <td style={{ padding: 4, color: t.removed > 0 ? '#fca5a5' : undefined }}>{t.removed}</td>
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
                  {preview.missing_photos.length} Fotodatei(en) fehlen auf dem Server. Die Verweise werden trotzdem
                  wiederhergestellt.
                  {preview.missing_photos.length <= 5 && <> ({preview.missing_photos.join(', ')})</>}
                </span>
              </div>
            )}
            {preview.unknown_columns.length > 0 && (
              <div style={mutedText}>Wird ignoriert (unbekannte Felder): {preview.unknown_columns.join(', ')}</div>
            )}
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              <button type="button" className="btn btn-danger" style={{ flex: '1 1 160px', minHeight: 44 }} disabled={restoreBusy} onClick={doRestore}>
                {restoreBusy ? 'Wird wiederhergestellt…' : 'Wiederherstellen'}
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
                Abbrechen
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
              App neu laden
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
