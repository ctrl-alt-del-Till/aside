import { BarChart3, Disc3, Heart, LayoutGrid, Library, Plus, Settings, Shield } from 'lucide-react'
import type { ReactNode } from 'react'
import { useDisplayPrefs } from '../../displayPrefs'
import { t, tp } from '../../i18n'
import { formatMoney, type PortfolioStats, type User } from '../../types'

export type ViewTab = 'collection' | 'wantlist' | 'portfolio' | 'settings' | 'admin'

// Seitenleiste ab 900 px Breite.
export function Sidebar({
  activeTab,
  onTab,
  onAdd,
  wantlistCount,
  showCoverWall,
  onCoverWall,
  user,
  stats,
}: {
  activeTab: ViewTab
  onTab: (tab: ViewTab) => void
  onAdd: () => void
  wantlistCount: number
  showCoverWall: boolean
  onCoverWall: () => void
  user: User
  stats: PortfolioStats | null
}) {
  const navItem = (tab: ViewTab, icon: ReactNode, label: string, extra?: ReactNode) => (
    <button
      type="button"
      className={`nav-item ${activeTab === tab ? 'active' : ''}`}
      aria-current={activeTab === tab ? 'page' : undefined}
      onClick={() => onTab(tab)}
    >
      {icon} {label}
      {extra}
    </button>
  )
  return (
    <aside className="sidebar" aria-label={t('nav.main')}>
      <div className="brand">
        <div className="brand-icon">
          <Disc3 size={20} aria-hidden="true" />
        </div>
        {t('app.name')}
      </div>

      <button type="button" className="btn sidebar-add" onClick={onAdd}>
        <Plus size={18} aria-hidden="true" /> {t('nav.scanAdd')}
      </button>

      {navItem('collection', <Library size={18} aria-hidden="true" />, t('nav.collection'))}
      {navItem(
        'wantlist',
        <Heart size={18} aria-hidden="true" />,
        t('nav.wantlist'),
        wantlistCount > 0 ? <span className="nav-count">{wantlistCount}</span> : null,
      )}
      {navItem('portfolio', <BarChart3 size={18} aria-hidden="true" />, t('nav.stats'))}
      {showCoverWall && (
        <button type="button" className="nav-item" onClick={onCoverWall}>
          <LayoutGrid size={18} aria-hidden="true" /> {t('nav.coverWall')}
        </button>
      )}
      {navItem('settings', <Settings size={18} aria-hidden="true" />, t('nav.settings'))}
      {user.is_admin && navItem('admin', <Shield size={18} aria-hidden="true" />, t('nav.admin'))}

      <div className="sidebar-footer">
        <div style={{ fontSize: '0.84rem', fontWeight: 600 }}>{user.username}</div>
        <div style={{ fontSize: '0.76rem', color: 'var(--text-muted)' }}>
          {stats ? `${tp('collection.items', stats.total_items)} · ${formatMoney(stats.total_estimated_value, stats.currency)}` : user.email}
        </div>
      </div>
    </aside>
  )
}

// Untere Leiste am Handy: Sammlung, Wantlist, Hinzufügen, Statistik,
// Einstellungen. Nur Symbole, Text darunter mit der Anzeige-Einstellung.
export function BottomNav({ activeTab, onTab, onAdd }: { activeTab: ViewTab; onTab: (tab: ViewTab) => void; onAdd: () => void }) {
  const { navLabels } = useDisplayPrefs()
  const item = (tab: ViewTab, label: string, short: string, icon: ReactNode) => (
    <button
      type="button"
      aria-label={label}
      aria-current={activeTab === tab ? 'page' : undefined}
      className={activeTab === tab ? 'active' : ''}
      onClick={() => onTab(tab)}
    >
      {icon}
      <span className="nav-label" aria-hidden="true">{short}</span>
    </button>
  )
  return (
    <nav className={`bottom-nav${navLabels ? ' with-labels' : ''}`} aria-label={t('nav.main')}>
      {item('collection', t('nav.collection'), t('nav.collection'), <Library size={22} aria-hidden="true" />)}
      {item('wantlist', t('nav.wantlist'), t('nav.wantlist'), <Heart size={22} aria-hidden="true" />)}
      <button type="button" className="add-tab" aria-label={t('nav.scanAdd')} onClick={onAdd}>
        <span className="add-pill">
          <Plus size={24} strokeWidth={2.4} aria-hidden="true" />
        </span>
      </button>
      {item('portfolio', t('nav.stats'), t('nav.statsShort'), <BarChart3 size={22} aria-hidden="true" />)}
      {item('settings', t('nav.settings'), t('nav.settingsShort'), <Settings size={22} aria-hidden="true" />)}
    </nav>
  )
}
