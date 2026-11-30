import { CircleAlert, Plus, Search, X } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { addProduct, ApiError, previewProduct, type Item, type Preview, type Problems, type Product } from '../api'
import { AVAILABILITY, formatAttributes, formatMoney, isAmazon, isBuyable, offerThatCounts } from '../format'
import { TextField } from './fields'
import { fromWatchDraft, NEW_WATCH, type WatchDraft } from '../watch'
import { WatchFields } from './WatchFields'

interface Props {
  defaultInterval: number
  onAdded: (product: Product) => void
}

/** Tests a product page, then watches the variant chosen on it. */
export function AddProduct({ defaultInterval, onAdded }: Props) {
  const [url, setUrl] = useState('')
  // The page tested, at the address it was tested at.
  const [preview, setPreview] = useState<{ url: string; page: Preview } | null>(null)
  // The variant chosen, as its own page shows it when the page tested
  // only names it.
  const [item, setItem] = useState<Item | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [urlProblem, setUrlProblem] = useState<string | undefined>()
  const [draft, setDraft] = useState<WatchDraft>(NEW_WATCH)
  const [problems, setProblems] = useState<Problems>({})
  const [adding, setAdding] = useState(false)

  const reset = () => {
    setUrl('')
    setPreview(null)
    setItem(null)
    setError(null)
    setDraft(NEW_WATCH)
    setProblems({})
  }

  const test = async (ev: FormEvent) => {
    ev.preventDefault()
    setLoading(true)
    setError(null)
    setUrlProblem(undefined)
    setPreview(null)
    setItem(null)
    setDraft(NEW_WATCH)
    setProblems({})
    try {
      const page = await previewProduct(url.trim())
      setPreview({ url: url.trim(), page })
      setItem(page.selected >= 0 ? page.items[page.selected] : null)
    } catch (err) {
      const e = err as ApiError
      if (e.problems?.url) setUrlProblem(e.problems.url)
      else setError(e.message)
    } finally {
      setLoading(false)
    }
  }

  const choose = async (chosen: Item) => {
    setError(null)
    if (!chosen.partial) {
      setItem(chosen)
      return
    }
    setItem(chosen)
    setLoading(true)
    try {
      const page = await previewProduct(chosen.url)
      const read = page.items.find((it) => it.id === chosen.id && !it.partial)
      if (read) setItem(read)
      else setError('The page of this variant shows another one.')
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setLoading(false)
    }
  }

  const watch = async () => {
    if (!preview || !item) return
    const { req, problems: invalid } = fromWatchDraft(draft)
    setProblems(invalid)
    if (Object.keys(invalid).length > 0) return
    setAdding(true)
    setError(null)
    try {
      const product = await addProduct(preview.url, item.id, req)
      reset()
      onAdded(product)
    } catch (err) {
      const e = err as ApiError
      if (e.problems) setProblems(e.problems)
      setError(e.message)
    } finally {
      setAdding(false)
    }
  }

  const page = preview?.page
  const amazon = page ? isAmazon(page.shop) : false
  const read = item && !item.partial ? item : null
  const offer = read ? offerThatCounts(read.offers, draft.otherSellers) : null

  return (
    <section className="add" aria-labelledby="add-title">
      <form className="add-form" onSubmit={test} noValidate>
        <h2 id="add-title">Watch a product</h2>
        <div className="add-row">
          <TextField
            label="Address of the product page"
            type="url"
            inputMode="url"
            placeholder="https://www.amazon.es/dp/…"
            value={url}
            problem={urlProblem}
            hint="Of the exact variant: colour, size… If it leaves the choice open, you choose next."
            onChange={(value) => {
              setUrl(value)
              setUrlProblem(undefined)
            }}
          />
          <button type="submit" className="btn primary" disabled={loading || url.trim() === ''}>
            <Search size={16} aria-hidden /> {loading && !page ? 'Reading…' : 'Test'}
          </button>
        </div>
      </form>

      {error && (
        <p className="add-error" role="status">
          <CircleAlert size={16} aria-hidden /> {error}
        </p>
      )}

      {page && (
        <div className="preview">
          {page.items.length > 1 && (
            <fieldset className="variants">
              <legend>{page.selected < 0 ? 'Choose the variant to watch' : 'Variant'}</legend>
              <div className="variant-list">
                {page.items.map((it) => (
                  <label key={it.id} className={`variant${item?.id === it.id ? ' chosen' : ''}`}>
                    <input
                      type="radio"
                      name="variant"
                      checked={item?.id === it.id}
                      disabled={loading}
                      onChange={() => choose(it)}
                    />
                    <span>{it.attributes.map((a) => a.value).join(' · ') || it.name || it.id}</span>
                    {!it.partial && it.offers[0] && (
                      <span className="muted">{formatMoney(it.offers[0].price)}</span>
                    )}
                  </label>
                ))}
              </div>
            </fieldset>
          )}

          {item && !read && <p className="muted">Reading the page of this variant…</p>}

          {read && (
            <>
              <div className="preview-item">
                {read.imageUrl && <img className="preview-image" src={read.imageUrl} alt="" />}
                <div className="preview-text">
                  <a className="preview-name" href={read.url} target="_blank" rel="noreferrer">
                    {read.name || read.id}
                  </a>
                  {read.attributes.length > 0 && <p className="muted">{formatAttributes(read.attributes)}</p>}
                  <p className="preview-offer">
                    {offer ? (
                      <>
                        <strong>{formatMoney(offer.price)}</strong>{' '}
                        <span className={isBuyable(offer.availability) ? 'ok' : 'off'}>
                          {AVAILABILITY[offer.availability]}
                        </span>
                        {offer.seller && <span className="muted"> · sold by {offer.seller}</span>}
                      </>
                    ) : (
                      <span className="off">
                        {amazon ? `${storeName(page.shop)} doesn't sell it now` : 'Nobody sells it now'}
                      </span>
                    )}
                  </p>
                  {amazon && read.offers.some((o) => o.seller) && (
                    <ul className="offers">
                      {read.offers.map((o, i) => (
                        <li key={i}>
                          {o.seller || storeName(page.shop)}: {formatMoney(o.price)} · {AVAILABILITY[o.availability]}
                        </li>
                      ))}
                      {!read.offers.some((o) => !o.seller) && <li>{storeName(page.shop)}: doesn't sell it</li>}
                    </ul>
                  )}
                  <p className="muted small">
                    Read on {page.shop}
                    {amazon && ': only offers sold and shipped by Amazon count'}.
                  </p>
                </div>
              </div>

              <WatchFields
                draft={draft}
                onChange={(d) => {
                  setDraft(d)
                  setProblems({})
                }}
                problems={problems}
                price={offer?.price ?? null}
                amazon={amazon}
                defaultInterval={defaultInterval}
              />
              <div className="add-actions">
                <button type="button" className="btn" onClick={reset}>
                  <X size={16} aria-hidden /> Cancel
                </button>
                <button type="button" className="btn primary" disabled={adding} onClick={watch}>
                  <Plus size={16} aria-hidden /> {adding ? 'Adding…' : 'Watch it'}
                </button>
              </div>
            </>
          )}
        </div>
      )}
    </section>
  )
}

/** "Amazon.es" for amazon.es. */
const storeName = (shop: string) => shop.charAt(0).toUpperCase() + shop.slice(1)
