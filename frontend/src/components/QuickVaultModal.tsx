import { FormEvent, ReactNode, useState } from 'react'
import { Check, ShoppingBag, X } from 'lucide-react'
import { CONDITIONS, currencySymbol, type Currency } from '../types'
import { t } from '../i18n'
import type { CustomPatch } from '../api'
import { CustomFieldInputs } from './CustomFields'
import { buildCustomPatch, useCustomFields, type CustomDraftValue } from '../customFields'

export interface QuickVaultValues {
  purchase_price?: number
  purchase_source: string
  media_condition: string
  sleeve_condition: string
  folders: string[]
  // Eigene Felder (nur in aside), nur angefasste Felder
  custom_values_patch?: CustomPatch
}

interface Props {
  heading: string
  title: string
  artist: string
  defaultCurrency: Currency
  customFolders: string[]
  initialPrice?: number | null
  initialFolders: string[]
  busy: boolean
  onCancel: () => void
  onConfirm: (values: QuickVaultValues) => void
  // Hinweis auf vorhandene Exemplare (nur Hinweis, blockiert nie)
  hint?: ReactNode
}

export function QuickVaultModal({
  heading,
  title,
  artist,
  defaultCurrency,
  customFolders,
  initialPrice,
  initialFolders,
  busy,
  onCancel,
  onConfirm,
  hint,
}: Props) {
  const [paid, setPaid] = useState(
    initialPrice !== undefined && initialPrice !== null ? String(initialPrice) : ''
  )
  const [source, setSource] = useState('')
  // Kein vorausgewählter Zustand: ohne Auswahl bleibt er leer.
  const [mediaCond, setMediaCond] = useState('')
  const [sleeveCond, setSleeveCond] = useState('')
  const [folders, setFolders] = useState<string[]>(initialFolders)
  const customFields = useCustomFields().fields
  const [customDraft, setCustomDraft] = useState<Record<string, CustomDraftValue>>({})

  const toggleCircle = (name: string) => {
    setFolders((prev) => (prev.includes(name) ? prev.filter((x) => x !== name) : [...prev, name]))
  }

  function handleSubmit(e: FormEvent) {
    e.preventDefault()
    const pp = paid.trim() !== '' ? parseFloat(paid) : undefined
    onConfirm({
      purchase_price: pp !== undefined && !Number.isNaN(pp) ? pp : undefined,
      purchase_source: source.trim(),
      media_condition: mediaCond,
      sleeve_condition: sleeveCond,
      folders,
      custom_values_patch: buildCustomPatch(customFields, {}, customDraft),
    })
  }

  return (
    <div className="modal-backdrop" style={{ zIndex: 110 }} onClick={onCancel}>
      <div className="modal-panel" style={{ maxWidth: 500 }} onClick={(e) => e.stopPropagation()}>
        <div className="modal-header">
          <h2 style={{ fontSize: '1rem', fontWeight: 700, display: 'flex', alignItems: 'center', gap: 8 }}>
            <ShoppingBag size={17} color="#f59e0b" /> {heading}
          </h2>
          <button type="button" onClick={onCancel} aria-label={t('common.close')}>
            <X size={20} />
          </button>
        </div>
        <form onSubmit={handleSubmit} className="modal-body" style={{ gap: 12 }}>
          {hint}
          <div>
            <div style={{ fontWeight: 700 }}>{title}</div>
            <div style={{ fontSize: '0.86rem', color: 'var(--accent)' }}>{artist}</div>
          </div>
          <div className="form-grid form-grid-2">
            <div className="field">
              <label>{t('record.f.pricePaid', { cur: currencySymbol(defaultCurrency) })}</label>
              <input
                className="input"
                type="number"
                step="0.01"
                placeholder={`${currencySymbol(defaultCurrency)}0.00`}
                value={paid}
                onChange={(e) => setPaid(e.target.value)}
              />
            </div>
            <div className="field">
              <label>{t('record.f.boughtFromLabel')}</label>
              <input
                className="input"
                placeholder={t('record.boughtFromPlaceholder')}
                value={source}
                onChange={(e) => setSource(e.target.value)}
              />
            </div>
          </div>
          <div className="field">
            <label>{t('field.media_condition')}</label>
            <div style={{ display: 'flex', gap: 5, flexWrap: 'wrap' }}>
              {CONDITIONS.map((c) => (
                <button
                  key={c}
                  type="button"
                  className={`pill ${mediaCond === c ? 'active' : ''}`}
                  style={{ padding: '4px 9px', fontSize: '0.76rem' }}
                  onClick={() => setMediaCond(mediaCond === c ? '' : c)}
                >
                  {c}
                </button>
              ))}
            </div>
          </div>
          <div className="field">
            <label>{t('field.sleeve_condition')}</label>
            <div style={{ display: 'flex', gap: 5, flexWrap: 'wrap' }}>
              {CONDITIONS.map((c) => (
                <button
                  key={c}
                  type="button"
                  className={`pill ${sleeveCond === c ? 'active' : ''}`}
                  style={{ padding: '4px 9px', fontSize: '0.76rem' }}
                  onClick={() => setSleeveCond(sleeveCond === c ? '' : c)}
                >
                  {c}
                </button>
              ))}
            </div>
          </div>
          {customFolders.length > 0 && (
            <div className="field">
              <label>{t('filters.groups')}</label>
              <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                {customFolders.map((f) => {
                  const active = folders.includes(f)
                  return (
                    <button
                      key={f}
                      type="button"
                      className="pill"
                      style={
                        active
                          ? {
                              background: 'rgba(168, 85, 247, 0.22)',
                              borderColor: 'rgba(192, 132, 252, 0.65)',
                              color: '#e9d5ff',
                              fontWeight: 700,
                            }
                          : undefined
                      }
                      onClick={() => toggleCircle(f)}
                    >
                      {f}
                    </button>
                  )
                })}
              </div>
            </div>
          )}
          <CustomFieldInputs fields={customFields} draft={customDraft} onChange={(id, v) => setCustomDraft((d) => ({ ...d, [id]: v }))} />
          <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8, paddingTop: 4 }}>
            <button type="button" className="btn btn-secondary btn-sm" onClick={onCancel}>
              {t('common.cancel')}
            </button>
            <button type="submit" className="btn btn-primary btn-sm" disabled={busy}>
              <Check size={14} /> {busy ? t('common.saving') : t('add.addToCollection')}
            </button>
          </div>
        </form>
      </div>
    </div>
  )
}
