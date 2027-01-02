import { MoreHorizontal } from 'lucide-react'
import { useState } from 'react'
import { t, useI18n } from '../../i18n'
import { Chip } from './Chip'
import { PageHeader } from './PageHeader'
import { Row } from './Row'
import { Segmented } from './Segmented'
import { Sheet } from './Sheet'
import { SwitchRow } from './Switch'
import { UndoNotice } from './UndoNotice'

// Testseite der Bausteine (/?bausteine). Nur für die Browsertests: zeigt jeden
// Baustein einmal und schaltet dafür zwischen dunkel und hell um. In der App
// bleibt hell bis zum Ende von O4 gesperrt; diese Seite ist nirgends verlinkt
// und wird nur bei Aufruf geladen.
export default function Gallery() {
  useI18n()
  const [scheme, setScheme] = useState<'dark' | 'light'>(
    document.documentElement.dataset.theme === 'light' ? 'light' : 'dark',
  )
  const [on, setOn] = useState(false)
  const [sheet, setSheet] = useState(false)
  const [notice, setNotice] = useState(false)
  const [chips, setChips] = useState([t('media.vinyl'), t('filters.signed'), t('gallery.longName')])

  const pick = (v: 'dark' | 'light') => {
    document.documentElement.dataset.theme = v
    setScheme(v)
  }

  return (
    <main className="main-content" data-testid="gallery">
      <PageHeader
        title={t('gallery.title')}
        meta={t('gallery.meta')}
        back={{ label: t('nav.settings'), onClick: () => window.history.back() }}
        actions={
          <button type="button" className="ui-icon-btn" aria-label={t('common.more')}>
            <MoreHorizontal size={22} aria-hidden="true" />
          </button>
        }
      />
      <h2 className="ui-section-title">{t('theme.label')}</h2>
      <Segmented
        label={t('theme.label')}
        testId="gallery-scheme"
        value={scheme}
        onChange={pick}
        options={[
          { value: 'dark', label: t('theme.dark') },
          { value: 'light', label: t('theme.light') },
        ]}
      />
      <div className="ui-chip-row" style={{ marginTop: 12 }} data-testid="gallery-chips">
        {chips.map((c) => (
          <Chip key={c} label={c} onRemove={() => setChips((prev) => prev.filter((x) => x !== c))} />
        ))}
      </div>
      <div className="ui-list">
        <Row label={t('gallery.openSheet')} chevron onClick={() => setSheet(true)} testId="gallery-open-sheet" />
        <Row label={t('gallery.longName')} value={t('gallery.rowValue')} />
        <SwitchRow
          label={t('filters.signed')}
          description={t('gallery.switchDesc')}
          checked={on}
          onChange={setOn}
          testId="gallery-switch"
        />
        <Row label={t('gallery.showNotice')} onClick={() => setNotice(true)} testId="gallery-show-notice" />
        <Row label={t('common.delete')} danger onClick={() => {}} />
      </div>
      {/* Genug Inhalt, damit die Seite hinter dem Blatt scrollen könnte */}
      <div className="ui-list" data-testid="gallery-filler">
        {Array.from({ length: 24 }, (_, i) => (
          <Row key={i} label={`${t('gallery.rowValue')} ${i + 1}`} value={String(i + 1)} />
        ))}
      </div>
      {sheet && (
        <Sheet
          title={t('gallery.sheetTitle')}
          onClose={() => setSheet(false)}
          testId="gallery-sheet"
          footer={
            <button type="button" className="ui-btn ui-btn-primary" style={{ flex: 1 }} onClick={() => setSheet(false)}>
              {t('common.done')}
            </button>
          }
        >
          <label className="ui-field">
            {t('gallery.fieldTop')}
            <input className="ui-input" data-autofocus data-testid="gallery-field-top" />
          </label>
          {Array.from({ length: 10 }, (_, i) => (
            <Row key={i} label={`${t('gallery.rowValue')} ${i + 1}`} onClick={() => {}} chevron />
          ))}
          <label className="ui-field">
            {t('gallery.fieldBottom')}
            <input className="ui-input" data-testid="gallery-field-bottom" />
          </label>
        </Sheet>
      )}
      {notice && (
        <UndoNotice
          testId="gallery-notice"
          message={t('gallery.notice')}
          actionLabel={t('cf.undo')}
          onAction={() => setNotice(false)}
          onClose={() => setNotice(false)}
        />
      )}
    </main>
  )
}
