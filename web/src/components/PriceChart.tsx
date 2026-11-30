import type { Observation } from '../api'
import { formatDate, formatMoney, isBuyable } from '../format'

const WIDTH = 600
const HEIGHT = 56
const PAD_Y = 8

interface Props {
  history: Observation[]
  /** The end of the time shown: the last check. */
  until: string
  /** In cents, 0 for none. */
  target: number
  currency: string
}

/** The price over time, as steps: dashed while it couldn't be bought, with
 *  the target as a line. */
export function PriceChart({ history, until, target, currency }: Props) {
  const priced = history.filter((o) => o.price && o.price.currency === currency)
  // A single price makes a flat line, which tells nothing yet.
  if (priced.length < 2) return null

  const start = Date.parse(history[0].at)
  const end = Math.max(Date.parse(until), start + 1)
  const cents = priced.map((o) => o.price!.cents)
  if (target > 0) cents.push(target)
  let low = Math.min(...cents)
  let high = Math.max(...cents)
  if (low === high) {
    low -= 100
    high += 100
  }
  const x = (iso: string) => ((Date.parse(iso) - start) / (end - start)) * WIDTH
  const y = (c: number) => PAD_Y + (1 - (c - low) / (high - low)) * (HEIGHT - 2 * PAD_Y)

  // One segment per observation with a price, until the next observation.
  const segments = history.flatMap((o, i) => {
    if (!o.price || o.price.currency !== currency) return []
    const next = history[i + 1]
    return [
      {
        x1: x(o.at),
        x2: next ? x(next.at) : WIDTH,
        y: y(o.price.cents),
        nextY: next?.price?.currency === currency ? y(next.price.cents) : null,
        buyable: isBuyable(o.availability),
      },
    ]
  })
  const lowest = priced.reduce((a, b) => (b.price!.cents < a.price!.cents ? b : a))

  return (
    <figure className="chart">
      <svg viewBox={`0 0 ${WIDTH} ${HEIGHT}`} preserveAspectRatio="none" role="img" aria-label="Price history">
        {target > 0 && <line className="chart-target" x1={0} x2={WIDTH} y1={y(target)} y2={y(target)} />}
        {segments.map((s, i) => (
          <g key={i} className={s.buyable ? 'chart-line' : 'chart-line off'}>
            <line x1={s.x1} x2={s.x2} y1={s.y} y2={s.y} />
            {s.nextY !== null && <line x1={s.x2} x2={s.x2} y1={s.y} y2={s.nextY} />}
          </g>
        ))}
      </svg>
      <figcaption className="chart-caption">
        <span>Since {formatDate(history[0].at)}</span>
        <span>
          Lowest {formatMoney(lowest.price)}, {formatDate(lowest.at)}
        </span>
      </figcaption>
    </figure>
  )
}
