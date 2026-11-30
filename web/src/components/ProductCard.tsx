import { CircleAlert, ExternalLink, Package, Pause, Pencil, Play, RotateCw, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { checkProduct, deleteProduct, updateProduct, type ApiError, type Problems, type Product } from '../api'
import {
  AVAILABILITY,
  formatAttributes,
  formatInterval,
  formatMoney,
  formatWhen,
  isAmazon,
  isBuyable,
  plural,
  PROBLEMS,
} from '../format'
import { PriceChart } from './PriceChart'
import { fromWatchDraft, toWatchDraft, type WatchDraft } from '../watch'
import { WatchFields } from './WatchFields'

interface Props {
  product: Product
  defaultInterval: number
  /** Whether products can be checked now: Telegram is set up. */
  canCheck: boolean
  onChanged: (product: Product) => void
  onDeleted: (product: Product) => void
}

export function ProductCard({ product: p, defaultInterval, canCheck, onChanged, onDeleted }: Props) {
  const [editing, setEditing] = useState<WatchDraft | null>(null)
  const [problems, setProblems] = useState<Problems>({})
  const [busy, setBusy] = useState<'check' | 'save' | 'pause' | 'delete' | null>(null)
  const [error, setError] = useState<string | null>(null)

  const run = async (what: NonNullable<typeof busy>, action: () => Promise<void>) => {
    setBusy(what)
    setError(null)
    try {
      await action()
    } catch (err) {
      const e = err as ApiError
      if (e.problems) setProblems(e.problems)
      setError(e.message)
    } finally {
      setBusy(null)
    }
  }

  const request = { watch: p.watch, intervalMinutes: p.intervalMinutes, paused: p.paused }

  const check = () => run('check', async () => onChanged(await checkProduct(p.id)))

  const togglePause = () =>
    run('pause', async () => onChanged(await updateProduct(p.id, { ...request, paused: !p.paused })))

  const save = () => {
    if (!editing) return
    const { req, problems: invalid } = fromWatchDraft(editing)
    setProblems(invalid)
    if (Object.keys(invalid).length > 0) return
    return run('save', async () => {
      onChanged(await updateProduct(p.id, req))
      setEditing(null)
    })
  }

  const remove = () => {
    if (!window.confirm(`Stop watching “${p.name}”? Its price history goes too.`)) return
    return run('delete', async () => {
      await deleteProduct(p.id)
      onDeleted(p)
    })
  }

  const st = p.state
  const failing = st.failures > 0
  // Of the price now, or of the last one known.
  const currency = st.price?.currency ?? p.history?.findLast((o) => o.price)?.price?.currency ?? 'EUR'
  const watching = [
    p.watch.stock && "it's back in stock",
    p.watch.price &&
      (p.watch.target ? `it costs ${formatMoney({ cents: p.watch.target, currency })} or less` : 'its price drops'),
  ]
    .filter(Boolean)
    .join(' or ')

  return (
    <article className={`card${p.paused ? ' paused' : ''}`}>
      <div className="card-image">
        {p.imageUrl ? (
          <img className="thumb" src={p.imageUrl} alt="" loading="lazy" />
        ) : (
          <div className="thumb thumb-missing">
            <Package size={28} aria-hidden />
          </div>
        )}
      </div>
      <div className="card-body">
        <h3 className="card-title">
          <a href={p.url} target="_blank" rel="noreferrer">
            {p.name || p.itemId}
          </a>
        </h3>
        <p className="details">
          <span className="shop">{p.shop}</span>
          {p.attributes.length > 0 && <> · {formatAttributes(p.attributes)}</>}
        </p>

        <p className="price-line">
          {st.price && <strong className="price">{formatMoney(st.price)}</strong>}
          <span className={`badge ${isBuyable(st.availability) ? 'ok' : 'off'}`}>
            {isAmazon(p.shop) && !st.price && st.availability === 'out_of_stock'
              ? 'Not sold by Amazon'
              : AVAILABILITY[st.availability]}
          </span>
          {st.seller && <span className="muted">sold by {st.seller}</span>}
        </p>

        {p.history && p.history.length > 0 && (
          <PriceChart history={p.history} until={st.checkedAt} target={p.watch.price ? p.watch.target : 0} currency={currency} />
        )}

        <p className="note">
          Tells you when {watching} · checks every {formatInterval(p.intervalMinutes || defaultInterval)}
        </p>

        {failing ? (
          <p className="problem" title={st.error}>
            <CircleAlert size={15} aria-hidden />
            <span>
              {st.problem ? PROBLEMS[st.problem] : st.error} {plural(st.failures, 'check')} failed since{' '}
              {formatWhen(st.failingSince ?? st.checkedAt)}. {!p.paused && `Next ${formatWhen(st.nextCheck)}.`}
            </span>
          </p>
        ) : (
          <p className="note">
            {p.paused ? 'Paused' : `Checked ${formatWhen(st.checkedAt)} · next ${formatWhen(st.nextCheck)}`}
          </p>
        )}

        {editing && (
          <div className="edit">
            <WatchFields
              draft={editing}
              onChange={(d) => {
                setEditing(d)
                setProblems({})
              }}
              problems={problems}
              price={st.price}
              amazon={isAmazon(p.shop)}
              defaultInterval={defaultInterval}
            />
            <div className="card-actions">
              <button type="button" className="btn" onClick={() => setEditing(null)}>
                Cancel
              </button>
              <button type="button" className="btn primary" disabled={busy !== null} onClick={save}>
                {busy === 'save' ? 'Saving…' : 'Save'}
              </button>
            </div>
          </div>
        )}

        {error && <p className="card-error">{error}</p>}

        {!editing && (
          <div className="card-actions">
            <button
              type="button"
              className="btn small"
              disabled={busy !== null || !canCheck}
              title={canCheck ? undefined : 'Set up Telegram first'}
              onClick={check}
            >
              <RotateCw size={14} aria-hidden className={busy === 'check' ? 'spin' : undefined} />
              {busy === 'check' ? 'Checking…' : 'Check now'}
            </button>
            <button
              type="button"
              className="btn small"
              disabled={busy !== null}
              onClick={() => {
                setEditing(toWatchDraft(request))
                setProblems({})
              }}
            >
              <Pencil size={14} aria-hidden /> Edit
            </button>
            <button type="button" className="btn small" disabled={busy !== null} onClick={togglePause}>
              {p.paused ? <Play size={14} aria-hidden /> : <Pause size={14} aria-hidden />}
              {p.paused ? 'Resume' : 'Pause'}
            </button>
            <button type="button" className="btn small danger" disabled={busy !== null} onClick={remove}>
              <Trash2 size={14} aria-hidden /> Delete
            </button>
            <a className="btn small link" href={p.url} target="_blank" rel="noreferrer">
              <ExternalLink size={14} aria-hidden /> {p.shop}
            </a>
          </div>
        )}
      </div>
    </article>
  )
}
