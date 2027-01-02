import { Disc3, Heart, LayoutGrid, Library, ScanBarcode, Settings, Shield, TrendingUp } from 'lucide-react'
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
  return (
    <aside className="sidebar">
      <div className="brand">
        <div className="brand-icon">
          <Disc3 size={20} />
        </div>
        {t('app.name')}
      </div>

      <button className="btn btn-primary" style={{ marginBottom: 12 }} onClick={onAdd}>
        <ScanBarcode size={18} /> {t('nav.scanAdd')}
      </button>

      <button
        className={`nav-item ${activeTab === 'collection' ? 'active' : ''}`}
        onClick={() => onTab('collection')}
      >
        <Library size={18} /> {t('nav.collection')}
      </button>
      <button
        className={`nav-item ${activeTab === 'wantlist' ? 'active' : ''}`}
        onClick={() => onTab('wantlist')}
      >
        <Heart size={18} /> {t('nav.wantlist')}
        {wantlistCount > 0 && (
          <span style={{ marginLeft: 'auto', fontSize: '0.74rem', opacity: 0.78 }}>{wantlistCount}</span>
        )}
      </button>
      <button
        className={`nav-item ${activeTab === 'portfolio' ? 'active' : ''}`}
        onClick={() => onTab('portfolio')}
      >
        <TrendingUp size={18} /> {t('nav.stats')}
      </button>
      {showCoverWall && (
        <button
          className="nav-item"
          onClick={onCoverWall}
        >
          <LayoutGrid size={18} /> {t('nav.coverWall')}
        </button>
      )}
      <button
        className={`nav-item ${activeTab === 'settings' ? 'active' : ''}`}
        onClick={() => onTab('settings')}
      >
        <Settings size={18} /> {t('nav.settings')}
      </button>
      {user.is_admin && (
        <button
          className={`nav-item ${activeTab === 'admin' ? 'active' : ''}`}
          onClick={() => onTab('admin')}
        >
          <Shield size={18} /> {t('nav.admin')}
        </button>
      )}

      <div className="sidebar-footer">
        <div style={{ fontSize: '0.84rem', fontWeight: 600 }}>{user.username}</div>
        <div style={{ fontSize: '0.76rem', color: 'var(--text-dim)' }}>
          {stats ? `${tp('collection.items', stats.total_items)} · ${formatMoney(stats.total_estimated_value, stats.currency)}` : user.email}
        </div>
      </div>
    </aside>
  )
}

// Untere Leiste am Handy.
export function BottomNav({ activeTab, onTab, onAdd }: { activeTab: ViewTab; onTab: (tab: ViewTab) => void; onAdd: () => void }) {
  return (
    <nav className="bottom-nav">
      <button aria-label={t('nav.collection')} className={activeTab === 'collection' ? 'active' : ''} onClick={() => onTab('collection')}>
        <Library size={21} />
        <span>{t('nav.collection')}</span>
      </button>
      <button aria-label={t('nav.wantlist')} className={activeTab === 'wantlist' ? 'active' : ''} onClick={() => onTab('wantlist')}>
        <Heart size={21} />
        <span>{t('nav.wantlist')}</span>
      </button>
      <button className="scan-tab" aria-label={t('nav.scanAdd')} onClick={onAdd}>
        <div className="scan-pill">
          <ScanBarcode size={22} />
        </div>
      </button>
      <button aria-label={t('nav.stats')} className={activeTab === 'portfolio' ? 'active' : ''} onClick={() => onTab('portfolio')}>
        <TrendingUp size={21} />
        <span>{t('nav.statsShort')}</span>
      </button>
      <button aria-label={t('nav.settings')} className={activeTab === 'settings' ? 'active' : ''} onClick={() => onTab('settings')}>
        <Settings size={21} />
        <span>{t('nav.settingsShort')}</span>
      </button>
    </nav>
  )
}
