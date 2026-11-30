import { Bird, CircleAlert, ListChecks, RotateCw, SettingsIcon, X, type LucideIcon } from 'lucide-react'
import { useCallback, useEffect, useRef, useState, type MouseEvent, type ReactNode } from 'react'
import { fetchProducts, fetchSettings, fetchStatus, type Product, type Status } from './api'
import { AddProduct } from './components/AddProduct'
import { ProductCard } from './components/ProductCard'
import { SettingsPage } from './components/SettingsPage'
import { formatWhen, plural } from './format'

type Tab = 'products' | 'settings'

/** The browser URL is the tab shown; Telegram links to the products. */
const TABS: { tab: Tab; path: string; label: string; icon: LucideIcon }[] = [
  { tab: 'products', path: '/', label: 'Products', icon: ListChecks },
  { tab: 'settings', path: '/settings', label: 'Settings', icon: SettingsIcon },
]

function readTab(): Tab {
  const path = window.location.pathname.replace(/\/+$/, '') || '/'
  return TABS.find((t) => t.path === path)?.tab ?? 'products'
}

interface Notice {
  text: string
  failed?: boolean
}

const NOTICE_MS = 8000

/** How often the list is reloaded while the page is shown: checks happen on
 *  their own. */
const RELOAD_MS = 60_000

/** True for a click the app should handle itself, rather than letting the
 *  browser open the link in a new tab or window. */
const isPlainClick = (ev: MouseEvent) => ev.button === 0 && !ev.metaKey && !ev.ctrlKey && !ev.shiftKey && !ev.altKey

/** Those failing first, then the rest as added. */
const byAttention = (a: Product, b: Product) =>
  Number(b.state.failures > 0 && !b.paused) - Number(a.state.failures > 0 && !a.paused) || a.id - b.id

export default function App() {
  const [tab, setTab] = useState(readTab)
  const [products, setProducts] = useState<Product[] | null>(null)
  const [error, setError] = useState<Error | null>(null)
  const [reloads, setReloads] = useState(0)
  const [status, setStatus] = useState<Status | null>(null)
  const [defaultInterval, setDefaultInterval] = useState(60)
  const [notice, setNotice] = useState<Notice | null>(null)
  // Whether the settings shown have changes not saved yet.
  const settingsDirty = useRef(false)
  const onSettingsDirty = useCallback((dirty: boolean) => {
    settingsDirty.current = dirty
  }, [])

  const open = useCallback((next: Tab) => {
    if (next !== 'settings' && settingsDirty.current && !window.confirm('Discard the changes to the settings?')) return
    const path = TABS.find((t) => t.tab === next)!.path
    if (window.location.pathname !== path) history.pushState(null, '', path)
    setTab(next)
    window.scrollTo(0, 0)
  }, [])

  const reload = useCallback(() => setReloads((n) => n + 1), [])

  useEffect(() => {
    const onPopState = () => setTab(readTab())
    // Checks happen while the page sits in a tab: catch up on return.
    const onVisible = () => {
      if (document.visibilityState === 'visible') reload()
    }
    const timer = setInterval(() => {
      if (document.visibilityState === 'visible') reload()
    }, RELOAD_MS)
    window.addEventListener('popstate', onPopState)
    document.addEventListener('visibilitychange', onVisible)
    return () => {
      clearInterval(timer)
      window.removeEventListener('popstate', onPopState)
      document.removeEventListener('visibilitychange', onVisible)
    }
  }, [reload])

  useEffect(() => {
    const ctrl = new AbortController()
    fetchStatus(ctrl.signal)
      .then(setStatus)
      .catch(() => {
        // The products failing too says what went wrong.
      })
    fetchSettings(ctrl.signal)
      .then((s) => setDefaultInterval(s.settings.intervalMinutes))
      .catch(() => {})
    fetchProducts(ctrl.signal)
      .then((data) => {
        setProducts(data)
        setError(null)
      })
      .catch((err: Error) => {
        if (!ctrl.signal.aborted) setError(err)
      })
    return () => ctrl.abort()
  }, [reloads])

  useEffect(() => {
    if (!notice) return
    const timer = setTimeout(() => setNotice(null), NOTICE_MS)
    return () => clearTimeout(timer)
  }, [notice])

  const failing = (products ?? []).filter((p) => p.state.failures > 0 && !p.paused)
  useEffect(() => {
    document.title = failing.length > 0 ? `(${failing.length}) Pricehawk` : 'Pricehawk'
  }, [failing.length])

  const changed = (p: Product) => {
    // The reply has no history: the list reload brings it, with the check.
    setProducts((cur) => cur?.map((q) => (q.id === p.id ? { ...p, history: q.history } : q)) ?? null)
    reload()
  }

  let content: ReactNode
  if (tab === 'settings') {
    content = (
      <SettingsPage
        onDirtyChange={onSettingsDirty}
        onSaved={(state) => {
          setDefaultInterval(state.settings.intervalMinutes)
          setNotice({ text: 'Settings saved.' })
          reload()
        }}
      />
    )
  } else {
    content = (
      <>
        <AddProduct
          defaultInterval={defaultInterval}
          onAdded={(p) => {
            setNotice({ text: `Watching “${p.name}”.` })
            reload()
          }}
        />
        {!products && error ? (
          <State icon={<CircleAlert size={40} />} title="Couldn't load the products">
            <p>{error.message}</p>
            <div className="state-actions">
              <button type="button" className="btn" onClick={reload}>
                <RotateCw size={16} aria-hidden /> Retry
              </button>
            </div>
          </State>
        ) : products && products.length === 0 ? (
          <State icon={<Bird size={40} />} title="Nothing watched yet">
            <p>Paste the address of a product page above: its price and stock are checked from then on.</p>
          </State>
        ) : (
          <div className="cards">
            {[...(products ?? [])].sort(byAttention).map((p) => (
              <ProductCard
                key={p.id}
                product={p}
                defaultInterval={defaultInterval}
                canCheck={status?.configured !== false}
                onChanged={changed}
                onDeleted={(gone) => {
                  setProducts((cur) => cur?.filter((q) => q.id !== gone.id) ?? null)
                  setNotice({ text: `Stopped watching “${gone.name}”.` })
                }}
              />
            ))}
          </div>
        )}
      </>
    )
  }

  return (
    <div className="app">
      <header className="topbar">
        <a
          className="brand"
          href="/"
          onClick={(ev) => {
            if (isPlainClick(ev)) {
              ev.preventDefault()
              open('products')
            }
          }}
        >
          <Bird size={22} aria-hidden />
          <span>Pricehawk</span>
        </a>
        <nav className="tabs" aria-label="Pages">
          {TABS.map(({ tab: t, path, label, icon: Icon }) => (
            <a
              key={t}
              href={path}
              className="tab"
              aria-current={tab === t ? 'page' : undefined}
              onClick={(ev) => {
                if (isPlainClick(ev)) {
                  ev.preventDefault()
                  open(t)
                }
              }}
            >
              <Icon size={16} aria-hidden />
              <span className="tab-label">{label}</span>
              {t === 'products' && failing.length > 0 && <span className="count alert">{failing.length}</span>}
            </a>
          ))}
        </nav>
      </header>

      <StatusBar status={status} products={products} onSetUp={tab === 'settings' ? undefined : () => open('settings')} />

      {notice && (
        <div className={`notice${notice.failed ? ' error' : ''}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="icon-btn" aria-label="Dismiss" onClick={() => setNotice(null)}>
            <X size={16} />
          </button>
        </div>
      )}
      {products && error && tab !== 'settings' && (
        <div className="notice error" role="status">
          <span>Couldn't refresh: {error.message}</span>
        </div>
      )}

      <main>{content}</main>
    </div>
  )
}

interface StatusBarProps {
  status: Status | null
  products: Product[] | null
  /** Opens the settings, while Telegram isn't set up, unless they are shown. */
  onSetUp?: () => void
}

/** Whether products are checked, and when the next is. */
function StatusBar({ status, products, onSetUp }: StatusBarProps) {
  if (!status) return null
  if (!status.configured) {
    // The settings say it already.
    if (!onSetUp) return null
    return (
      <div className="statusbar">
        <span className="status-text failed">Nothing is checked until Telegram is set up, to send the alerts</span>
        {onSetUp && (
          <button type="button" className="btn small" onClick={onSetUp}>
            <SettingsIcon size={14} aria-hidden /> Settings
          </button>
        )}
      </div>
    )
  }
  const watched = (products ?? []).filter((p) => !p.paused).length
  let text = status.checking ? 'Checking…' : `Watching ${plural(watched, 'product')}`
  if (!status.checking && status.next) text += ` · next check ${formatWhen(status.next)}`
  return (
    <div className="statusbar">
      <span className="status-text">{text}</span>
    </div>
  )
}

function State({ icon, title, children }: { icon: ReactNode; title: string; children?: ReactNode }) {
  return (
    <div className="state">
      {icon}
      <h2>{title}</h2>
      {children}
    </div>
  )
}
