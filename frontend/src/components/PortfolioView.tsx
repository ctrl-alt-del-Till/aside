import { useMemo, useState } from 'react'
import { Disc3, Download, FileText, LayoutGrid, RefreshCw, TrendingDown, TrendingUp } from 'lucide-react'
import { api, saveFile } from '../api'
import { features } from '../features'
import { formatBadge, formatMoney, type CollectionItem, type PortfolioStats } from '../types'
import { CoverWallModal } from './CoverWallModal'
import { fmtDate, getLocale, t } from '../i18n'

export interface RefreshStatus {
  running: boolean
  total: number
  processed: number
  updated: number
  failed: number
  last_item?: string
}

interface Props {
  stats: PortfolioStats | null
  items: CollectionItem[]
  ownerName: string
  customFolders?: string[]
  discogsConnected: boolean
  refreshStatus: RefreshStatus | null
  onRefreshAll: () => void
  onSelectRecord: (item: CollectionItem) => void
}

function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

export function PortfolioView({ stats, items, ownerName, customFolders = [], discogsConnected, refreshStatus, onRefreshAll, onSelectRecord }: Props) {
  const [coverWallOpen, setCoverWallOpen] = useState(false)

  const insights = useMemo(() => {
    let spunItems = 0
    let totalSpins = 0
    const decades = new Map<string, number>()
    const labels = new Map<string, number>()
    const countries = new Map<string, number>()

    for (const it of items) {
      if (it.play_count && it.play_count > 0) {
        spunItems++
        totalSpins += it.play_count
      }
      const yr = it.original_year && it.original_year > 1940 ? it.original_year : it.release_year
      if (yr && yr > 1940) {
        const dec = `${Math.floor(yr / 10) * 10}s`
        decades.set(dec, (decades.get(dec) || 0) + 1)
      }
      const lbl = (it.label || '').trim()
      if (lbl && lbl.toLowerCase() !== 'not on label') {
        labels.set(lbl, (labels.get(lbl) || 0) + 1)
      }
      const ctry = (it.country || '').trim()
      if (ctry) {
        countries.set(ctry, (countries.get(ctry) || 0) + 1)
      }
    }

    const decadeList = Array.from(decades.entries()).sort((a, b) => a[0].localeCompare(b[0]))
    const maxDecade = decadeList.reduce((m, [, c]) => Math.max(m, c), 1)
    const topLabels = Array.from(labels.entries()).sort((a, b) => b[1] - a[1]).slice(0, 8)
    const topCountries = Array.from(countries.entries()).sort((a, b) => b[1] - a[1]).slice(0, 8)
    const spunPct = items.length > 0 ? Math.round((spunItems / items.length) * 100) : 0

    return { spunItems, totalSpins, spunPct, decadeList, maxDecade, topLabels, topCountries }
  }, [items])

  if (!stats) {
    return <div className="empty-state">{t('stats.loading')}</div>
  }

  function handleInsurancePDF() {
    if (!stats) return
    const win = window.open('', '_blank')
    if (!win) return

    const sorted = [...items].sort((a, b) => (b.estimated_value ?? -1) - (a.estimated_value ?? -1))
    const signedItems = sorted.filter((x) => x.is_signed)
    const signedTotal = signedItems.reduce((acc, x) => acc + (x.estimated_value ?? 0), 0)
    const dateStr = fmtDate(new Date(), { year: 'numeric', month: 'long', day: 'numeric' })

    const rowsHtml = sorted
      .map(
        (it, idx) => `
        <tr>
          <td class="num">${idx + 1}</td>
          <td><strong>${escapeHtml(it.artist)}</strong></td>
          <td>${escapeHtml(it.title)}${it.is_signed ? ` <span class="signed">${escapeHtml(t('ins.signed'))}${it.signed_by ? `: ${escapeHtml(it.signed_by)}` : ''}</span>` : ''}</td>
          <td>${escapeHtml(formatBadge(it))}</td>
          <td>${it.release_year || '—'}</td>
          <td class="mono">${escapeHtml(it.catalog_number || '—')}</td>
          <td>${escapeHtml([it.media_condition, it.sleeve_condition].filter(Boolean).join('/') || '—')}</td>
          <td class="num">${escapeHtml(formatMoney(it.purchase_price, it.purchase_currency))}</td>
          <td class="num"><strong>${escapeHtml(formatMoney(it.estimated_value, it.value_currency))}</strong></td>
        </tr>`
      )
      .join('')

    const html = `<!doctype html>
<html lang="${getLocale()}">
<head>
  <meta charset="utf-8" />
  <title>${escapeHtml(t('ins.docTitle', { owner: ownerName }))}</title>
  <style>
    * { box-sizing: border-box; }
    body { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, sans-serif; color: #111827; margin: 24px; font-size: 11px; line-height: 1.4; }
    header { display: flex; justify-content: space-between; align-items: flex-end; border-bottom: 2px solid #111827; padding-bottom: 12px; margin-bottom: 18px; }
    h1 { margin: 0; font-size: 20px; letter-spacing: -0.02em; }
    .sub { color: #4b5563; font-size: 12px; margin-top: 2px; }
    .meta { text-align: right; color: #4b5563; font-size: 11px; }
    .kpis { display: grid; grid-template-columns: repeat(4, 1fr); gap: 10px; margin-bottom: 18px; }
    .kpi { border: 1px solid #d1d5db; border-radius: 8px; padding: 10px 12px; background: #f9fafb; }
    .kpi-label { font-size: 9px; text-transform: uppercase; letter-spacing: 0.06em; color: #6b7280; font-weight: 700; }
    .kpi-val { font-size: 17px; font-weight: 800; margin-top: 3px; color: #111827; }
    .kpi-sub { font-size: 10px; color: #6b7280; margin-top: 2px; }
    table { width: 100%; border-collapse: collapse; margin-top: 8px; }
    th, td { border-bottom: 1px solid #e5e7eb; padding: 5px 6px; text-align: left; vertical-align: top; }
    th { background: #f3f4f6; font-size: 9px; text-transform: uppercase; letter-spacing: 0.05em; color: #374151; font-weight: 700; }
    .num { text-align: right; white-space: nowrap; }
    .mono { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 10px; }
    .signed { display: inline-block; background: #fef3c7; border: 1px solid #f59e0b; color: #92400e; font-size: 8.5px; font-weight: 700; padding: 0 4px; border-radius: 4px; margin-left: 4px; }
    .note { margin-top: 14px; font-size: 10px; color: #6b7280; }
    .no-print { margin-bottom: 14px; }
    .print-btn { background: #111827; color: #fff; border: none; padding: 8px 14px; border-radius: 6px; font-weight: 600; cursor: pointer; font-size: 12px; }
    @media print {
      .no-print { display: none; }
      body { margin: 10mm; }
      tr { page-break-inside: avoid; }
    }
  </style>
</head>
<body>
  <div class="no-print">
    <button class="print-btn" onclick="window.print()">${escapeHtml(t('ins.print'))}</button>
  </div>
  <header>
    <div>
      <h1>${escapeHtml(t('ins.title'))}</h1>
      <div class="sub">${escapeHtml(t('ins.owner'))} <strong>${escapeHtml(ownerName)}</strong></div>
    </div>
    <div class="meta">
      <div>${escapeHtml(t('ins.generated', { date: dateStr }))}</div>
      <div>${escapeHtml(t('ins.currency', { cur: stats.currency }))}</div>
    </div>
  </header>

  <div class="kpis">
    <div class="kpi">
      <div class="kpi-label">${escapeHtml(t('ins.totalItems'))}</div>
      <div class="kpi-val">${stats.total_items}</div>
      <div class="kpi-sub">${escapeHtml(t('mediaOne.vinyl'))}: ${stats.by_media_type.vinyl || 0} · CD: ${stats.by_media_type.cd || 0}</div>
    </div>
    <div class="kpi">
      <div class="kpi-label">${escapeHtml(t('ins.replacement'))}</div>
      <div class="kpi-val">${escapeHtml(formatMoney(stats.total_estimated_value, stats.currency))}</div>
      <div class="kpi-sub">${escapeHtml(t('ins.valuedOf', { n: stats.valued_items, total: stats.total_items }))}</div>
    </div>
    <div class="kpi">
      <div class="kpi-label">${escapeHtml(t('ins.invested'))}</div>
      <div class="kpi-val">${escapeHtml(formatMoney(stats.total_invested, stats.currency))}</div>
      <div class="kpi-sub">${escapeHtml(t('ins.withPrice', { n: stats.priced_items }))}</div>
    </div>
    <div class="kpi">
      <div class="kpi-label">${escapeHtml(t('ins.signedLabel'))}</div>
      <div class="kpi-val">${signedItems.length}</div>
      <div class="kpi-sub">${escapeHtml(t('add.est', { v: formatMoney(signedTotal, stats.currency) }))}</div>
    </div>
  </div>

  <table>
    <thead>
      <tr>
        <th class="num">#</th>
        <th>${escapeHtml(t('field.artist'))}</th>
        <th>${escapeHtml(t('field.title'))}</th>
        <th>${escapeHtml(t('field.release_format'))}</th>
        <th>${escapeHtml(t('field.year'))}</th>
        <th>${escapeHtml(t('field.catalog_number'))}</th>
        <th>${escapeHtml(t('ins.grade'))}</th>
        <th class="num">${escapeHtml(t('record.paidLabel'))}</th>
        <th class="num">${escapeHtml(t('record.estValue'))}</th>
      </tr>
    </thead>
    <tbody>
      ${rowsHtml}
    </tbody>
  </table>

  <div class="note">
    ${escapeHtml(t('ins.note'))}
  </div>
</body>
</html>`

    win.document.open()
    win.document.write(html)
    win.document.close()
    setTimeout(() => win.print(), 250)
  }

  const plPos = stats.total_profit_loss >= 0

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: 12 }}>
        <div>
          <h2 style={{ fontSize: '1.35rem', fontWeight: 700, marginBottom: 4 }}>{t('nav.stats')}</h2>
          <p style={{ color: 'var(--text-muted)', fontSize: '0.88rem' }}>
            {t('stats.summary', { total: stats.total_items, priced: stats.priced_items, valued: stats.valued_items })}
          </p>
        </div>
        <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
          {features.legacyDiscogsSync && discogsConnected && (
            <button
              className="btn btn-primary btn-sm"
              disabled={Boolean(refreshStatus?.running)}
              onClick={onRefreshAll}
            >
              <RefreshCw size={15} />
              {refreshStatus?.running
                ? `Syncing ${refreshStatus.processed} / ${refreshStatus.total}…`
                : 'Sync Prices & Tracklists'}
            </button>
          )}
          <button
            className="btn btn-secondary btn-sm"
            onClick={() => setCoverWallOpen(true)}
            title={t('cw.title')}
          >
            <LayoutGrid size={15} /> {t('nav.coverWall')}
          </button>
          <button
            className="btn btn-secondary btn-sm"
            onClick={handleInsurancePDF}
            title={t('stats.insuranceTitle')}
          >
            <FileText size={15} /> {t('stats.insurance')}
          </button>
          <button
            className="btn btn-secondary btn-sm"
            onClick={() => api.exportCollection('csv').then(saveFile).catch(() => {})}
            title={t('stats.csvTitle')}
          >
            <Download size={15} /> {t('stats.csv')}
          </button>
          <button
            className="btn btn-secondary btn-sm"
            onClick={() => api.exportCollection('json').then(saveFile).catch(() => {})}
            title={t('stats.jsonTitle')}
          >
            <Download size={15} /> {t('backup.exportJson')}
          </button>
        </div>
      </div>

      {refreshStatus?.running && (
        <div className="card" style={{ padding: 14, display: 'flex', flexDirection: 'column', gap: 8 }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', fontSize: '0.84rem' }}>
            <span>
              Updating valuations from Discogs… ({refreshStatus.processed} / {refreshStatus.total})
            </span>
            <span style={{ color: 'var(--accent)', fontWeight: 600 }}>
              {refreshStatus.updated} updated
            </span>
          </div>
          <div style={{ height: 6, background: 'var(--bg-input)', borderRadius: 999, overflow: 'hidden' }}>
            <div
              style={{
                height: '100%',
                width: `${refreshStatus.total > 0 ? Math.round((refreshStatus.processed / refreshStatus.total) * 100) : 0}%`,
                background: 'linear-gradient(90deg, #f59e0b, #ea580c)',
                transition: 'width 0.3s ease',
              }}
            />
          </div>
          {refreshStatus.last_item && (
            <div style={{ fontSize: '0.78rem', color: 'var(--text-dim)' }}>
              Latest: {refreshStatus.last_item}
            </div>
          )}
        </div>
      )}

      <div className="stats-grid">
        {features.profitLoss && (
        <div className="stat-card">
          <div className="stat-label">Total Spent</div>
          <div className="stat-value">{formatMoney(stats.total_invested, stats.currency)}</div>
        </div>
        )}
        <div className="stat-card">
          <div className="stat-label">{t('stats.marketValue')}</div>
          <div className="stat-value" style={{ color: 'var(--accent)' }}>
            {formatMoney(stats.total_estimated_value, stats.currency)}
          </div>
        </div>
        {features.profitLoss && (
        <div className="stat-card">
          <div className="stat-label">Net Profit / Loss</div>
          <div
            className="stat-value"
            style={{ color: plPos ? 'var(--green)' : '#f87171', display: 'flex', alignItems: 'center', gap: 6 }}
          >
            {plPos ? <TrendingUp size={20} /> : <TrendingDown size={20} />}
            {plPos ? '+' : ''}
            {formatMoney(stats.total_profit_loss, stats.currency)}
          </div>
        </div>
        )}
        {features.profitLoss && (
        <div className="stat-card">
          <div className="stat-label">Return %</div>
          <div className="stat-value" style={{ color: plPos ? 'var(--green)' : '#f87171' }}>
            {plPos ? '+' : ''}
            {stats.total_profit_loss_pct.toFixed(1)}%
          </div>
        </div>
        )}
      </div>

      <div className="card">
        <h3 style={{ fontSize: '0.96rem', fontWeight: 700, marginBottom: 12 }}>{t('stats.byMedia')}</h3>
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(4, 1fr)', gap: 10 }}>
          {[
            { key: 'vinyl', label: t('media.vinyl') },
            { key: 'cd', label: t('media.cd') },
            { key: 'cassette', label: t('media.cassette') },
            { key: 'other', label: t('media.other') },
          ].map((m) => (
            <div
              key={m.key}
              style={{
                background: 'var(--bg-input)',
                border: '1px solid var(--border)',
                borderRadius: 10,
                padding: 12,
                textAlign: 'center',
              }}
            >
              <div style={{ fontSize: '1.3rem', fontWeight: 700 }}>{stats.by_media_type[m.key] || 0}</div>
              <div style={{ fontSize: '0.78rem', color: 'var(--text-muted)' }}>{m.label}</div>
            </div>
          ))}
        </div>
      </div>

      <div className="form-grid form-grid-2">
        <div className="card">
          <h3 style={{ fontSize: '0.96rem', fontWeight: 700, marginBottom: 12 }}>{t('stats.mostValuable')}</h3>
          {stats.top_valuable.length === 0 ? (
            <p style={{ color: 'var(--text-dim)', fontSize: '0.86rem' }}>{t('stats.noValued')}</p>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              {stats.top_valuable.map((it) => (
                <button
                  key={it.id}
                  type="button"
                  className="record-row"
                  style={{ background: 'var(--bg-input)' }}
                  onClick={() => onSelectRecord(it)}
                >
                  <div className="record-row-thumb" style={{ width: 42, height: 42 }}>
                    {it.thumb_url || it.cover_url ? (
                      <img src={it.thumb_url || it.cover_url} alt="" style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                    ) : (
                      <Disc3 size={20} color="#6b7280" />
                    )}
                  </div>
                  <div style={{ minWidth: 0, flex: 1 }}>
                    <div className="record-title">{it.title}</div>
                    <div className="record-artist">{it.artist}</div>
                  </div>
                  <div style={{ fontWeight: 700, color: 'var(--accent)' }}>
                    {formatMoney(it.estimated_value, it.value_currency)}
                  </div>
                </button>
              ))}
            </div>
          )}
        </div>

        {features.profitLoss && (
        <div className="card">
          <h3 style={{ fontSize: '0.96rem', fontWeight: 700, marginBottom: 12 }}>Top Gainers</h3>
          {stats.top_gainers.length === 0 ? (
            <p style={{ color: 'var(--text-dim)', fontSize: '0.86rem' }}>
              Add both purchase price and valuation to see P&amp;L leaders.
            </p>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              {stats.top_gainers.map((it) => {
                const pos = (it.profit_loss ?? 0) >= 0
                return (
                  <button
                    key={it.id}
                    type="button"
                    className="record-row"
                    style={{ background: 'var(--bg-input)' }}
                    onClick={() => onSelectRecord(it)}
                  >
                    <div className="record-row-thumb" style={{ width: 42, height: 42 }}>
                      {it.thumb_url || it.cover_url ? (
                        <img src={it.thumb_url || it.cover_url} alt="" style={{ width: '100%', height: '100%', objectFit: 'cover' }} />
                      ) : (
                        <Disc3 size={20} color="#6b7280" />
                      )}
                    </div>
                    <div style={{ minWidth: 0, flex: 1 }}>
                      <div className="record-title">{it.title}</div>
                      <div className="record-artist">{it.artist}</div>
                    </div>
                    <span className={`pl-badge ${pos ? 'pl-pos' : 'pl-neg'}`}>
                      {pos ? '+' : ''}
                      {formatMoney(it.profit_loss, it.value_currency)}
                    </span>
                  </button>
                )
              })}
            </div>
          )}
        </div>
        )}
      </div>

      {/* Collection Insights: Listening Progress + Decade Breakdown */}
      {items.length > 0 && (
        <div className="form-grid form-grid-2">
          <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
              <h3 style={{ fontSize: '0.96rem', fontWeight: 700 }}>{t('stats.listening')}</h3>
              <span style={{ fontSize: '0.84rem', fontWeight: 700, color: 'var(--accent)' }}>
                {t('stats.spunPct', { n: insights.spunPct })}
              </span>
            </div>
            <div style={{ height: 10, background: 'var(--bg-input)', borderRadius: 999, overflow: 'hidden', border: '1px solid var(--border)' }}>
              <div
                style={{
                  height: '100%',
                  width: `${insights.spunPct}%`,
                  background: 'linear-gradient(90deg, #f59e0b, #10b981)',
                  borderRadius: 999,
                }}
              />
            </div>
            <div style={{ display: 'grid', gridTemplateColumns: 'repeat(3, 1fr)', gap: 8, textAlign: 'center' }}>
              <div style={{ background: 'var(--bg-input)', padding: '10px 8px', borderRadius: 10, border: '1px solid var(--border)' }}>
                <div style={{ fontSize: '1.15rem', fontWeight: 700 }}>{insights.spunItems}</div>
                <div style={{ fontSize: '0.72rem', color: 'var(--text-muted)' }}>{t('stats.spun')}</div>
              </div>
              <div style={{ background: 'var(--bg-input)', padding: '10px 8px', borderRadius: 10, border: '1px solid var(--border)' }}>
                <div style={{ fontSize: '1.15rem', fontWeight: 700 }}>{items.length - insights.spunItems}</div>
                <div style={{ fontSize: '0.72rem', color: 'var(--text-muted)' }}>{t('filters.neverSpun')}</div>
              </div>
              <div style={{ background: 'var(--bg-input)', padding: '10px 8px', borderRadius: 10, border: '1px solid var(--border)' }}>
                <div style={{ fontSize: '1.15rem', fontWeight: 700, color: 'var(--accent)' }}>{insights.totalSpins}</div>
                <div style={{ fontSize: '0.72rem', color: 'var(--text-muted)' }}>{t('stats.totalSpins')}</div>
              </div>
            </div>
          </div>

          <div className="card" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
            <h3 style={{ fontSize: '0.96rem', fontWeight: 700 }}>{t('stats.byDecade')}</h3>
            {insights.decadeList.length === 0 ? (
              <p style={{ color: 'var(--text-dim)', fontSize: '0.84rem' }}>{t('stats.noYears')}</p>
            ) : (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 7 }}>
                {insights.decadeList.map(([dec, cnt]) => (
                  <div key={dec} style={{ display: 'flex', alignItems: 'center', gap: 10, fontSize: '0.82rem' }}>
                    <span style={{ width: 44, color: 'var(--text-muted)', fontWeight: 600, flexShrink: 0 }}>{dec}</span>
                    <div style={{ flex: 1, height: 10, background: 'var(--bg-input)', borderRadius: 999, overflow: 'hidden' }}>
                      <div
                        style={{
                          height: '100%',
                          width: `${Math.max(4, Math.round((cnt / insights.maxDecade) * 100))}%`,
                          background: 'linear-gradient(90deg, #f59e0b, #fbbf24)',
                          borderRadius: 999,
                        }}
                      />
                    </div>
                    <span style={{ width: 34, textAlign: 'right', fontWeight: 700, flexShrink: 0 }}>{cnt}</span>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>
      )}

      {/* Top Labels & Countries */}
      {(insights.topLabels.length > 0 || insights.topCountries.length > 0) && (
        <div className="form-grid form-grid-2">
          <div className="card">
            <h3 style={{ fontSize: '0.96rem', fontWeight: 700, marginBottom: 10 }}>{t('stats.topLabels')}</h3>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              {insights.topLabels.map(([lbl, cnt]) => (
                <div
                  key={lbl}
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    padding: '6px 10px',
                    borderRadius: 8,
                    background: 'var(--bg-input)',
                    fontSize: '0.84rem',
                  }}
                >
                  <span style={{ fontWeight: 600, overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>{lbl}</span>
                  <span style={{ color: 'var(--accent)', fontWeight: 700, flexShrink: 0, marginLeft: 8 }}>{cnt}</span>
                </div>
              ))}
            </div>
          </div>

          <div className="card">
            <h3 style={{ fontSize: '0.96rem', fontWeight: 700, marginBottom: 10 }}>{t('stats.topCountries')}</h3>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              {insights.topCountries.map(([ctry, cnt]) => (
                <div
                  key={ctry}
                  style={{
                    display: 'flex',
                    justifyContent: 'space-between',
                    alignItems: 'center',
                    padding: '6px 10px',
                    borderRadius: 8,
                    background: 'var(--bg-input)',
                    fontSize: '0.84rem',
                  }}
                >
                  <span style={{ fontWeight: 600 }}>{ctry}</span>
                  <span style={{ color: 'var(--accent)', fontWeight: 700, flexShrink: 0, marginLeft: 8 }}>{cnt}</span>
                </div>
              ))}
            </div>
          </div>
        </div>
      )}

      {coverWallOpen && (
        <CoverWallModal
          items={items}
          ownerName={ownerName}
          customFolders={customFolders}
          onClose={() => setCoverWallOpen(false)}
        />
      )}
    </div>
  )
}
