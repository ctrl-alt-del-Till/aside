import { LOCALES, setLocale, t, useI18n, type Locale } from '../i18n'

// Sprachwahl: Deutsch / English. onChange speichert die Wahl zusätzlich im Konto.
export function LanguageSwitch({ onChange, compact }: { onChange?: (l: Locale) => void; compact?: boolean }) {
  const { locale } = useI18n()
  return (
    <div role="group" aria-label={t('lang.label')} style={{ display: 'inline-flex', gap: 6 }}>
      {LOCALES.map((l) => (
        <button
          key={l}
          type="button"
          lang={l}
          className={`pill ${locale === l ? 'active' : ''}`}
          aria-pressed={locale === l}
          style={{ padding: compact ? '4px 10px' : '6px 12px', fontSize: compact ? '0.78rem' : '0.84rem', minHeight: compact ? 32 : 40 }}
          onClick={() => {
            setLocale(l)
            onChange?.(l)
          }}
        >
          {t(l === 'de' ? 'lang.de' : 'lang.en')}
        </button>
      ))}
    </div>
  )
}
