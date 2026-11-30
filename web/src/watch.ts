import type { Problems, WatchRequest } from './api'
import { centsToText, parseAmount } from './format'

/** What is set of a product, as typed: the target price stays text until
 *  saved. */
export interface WatchDraft {
  stock: boolean
  price: boolean
  target: string
  otherSellers: boolean
  /** 0 for the default of the settings. */
  intervalMinutes: number
  paused: boolean
}

export const toWatchDraft = (req: WatchRequest): WatchDraft => ({
  ...req.watch,
  target: centsToText(req.watch.target),
  intervalMinutes: req.intervalMinutes,
  paused: req.paused,
})

export const NEW_WATCH: WatchDraft = {
  stock: true,
  price: true,
  target: '',
  otherSellers: false,
  intervalMinutes: 0,
  paused: false,
}

/** The request d stands for, and what keeps it from being sent, if
 *  anything. The server checks the rest. */
export function fromWatchDraft(d: WatchDraft): { req: WatchRequest; problems: Problems } {
  const problems: Problems = {}
  let target = 0
  if (d.price && d.target.trim() !== '') {
    const cents = parseAmount(d.target)
    if (cents === null || cents <= 0) problems['watch.target'] = 'Enter a price, like 2199.99, or leave it empty'
    else target = cents
  }
  if (!d.stock && !d.price) problems.watch = 'Choose what to be told about'
  return {
    req: {
      watch: { stock: d.stock, price: d.price, target, otherSellers: d.otherSellers },
      intervalMinutes: d.intervalMinutes,
      paused: d.paused,
    },
    problems,
  }
}
