import type { Attribute, Availability, Money, Offer, Problem } from './api'

const currencies = new Map<string, Intl.NumberFormat>()

/** €2,337.00, as the Telegram alerts write it. */
export function formatMoney(m: Money | null | undefined): string {
  if (!m) return ''
  let f = currencies.get(m.currency)
  if (!f) {
    f = new Intl.NumberFormat('en-GB', { style: 'currency', currency: m.currency })
    currencies.set(m.currency, f)
  }
  return f.format(m.cents / 100)
}

/** An amount of cents as typed: 2200 → "2200", 219999 → "2199.99". */
export function centsToText(cents: number): string {
  if (!cents) return ''
  return cents % 100 === 0 ? String(cents / 100) : (cents / 100).toFixed(2)
}

/** Reads an amount as people type it, in cents: "2200", "2199.99",
 *  "2.199,99" or "2 199,99". Returns null when it is no amount. */
export function parseAmount(text: string): number | null {
  const s = text.replace(/[\s €$£]/g, '')
  if (!/^\d[\d.,]*$/.test(s)) return null
  const last = Math.max(s.lastIndexOf('.'), s.lastIndexOf(','))
  let whole = s
  let fraction = ''
  if (last >= 0) {
    const after = s.length - last - 1
    const both = s.includes('.') && s.includes(',')
    if (both || after === 1 || after === 2) {
      whole = s.slice(0, last)
      fraction = s.slice(last + 1)
    } else if (after !== 3 && after !== 0) {
      return null
    }
  }
  whole = whole.replace(/[.,]/g, '')
  if (!/^\d+$/.test(whole) || !/^\d*$/.test(fraction)) return null
  return Number(whole) * 100 + Number(fraction.padEnd(2, '0') || 0)
}

export const AVAILABILITY: Record<Availability, string> = {
  in_stock: 'In stock',
  pre_order: 'Pre-order',
  out_of_stock: 'Out of stock',
}

export const isBuyable = (a: Availability) => a === 'in_stock' || a === 'pre_order'

/** Why a product can't be checked, for people. */
export const PROBLEMS: Record<Problem, string> = {
  blocked: 'The shop blocked pricehawk, taking it for a bot.',
  unreadable: 'No price or stock found on the page: the shop may have changed it.',
  variant: 'The variant watched is no longer on the page.',
  gone: 'The page no longer exists.',
  unreachable: "The shop can't be reached.",
}

/** "Cor: Preto · Tamanho: 1 TB". */
export const formatAttributes = (attrs: Attribute[]) => attrs.map((a) => `${a.name}: ${a.value}`).join(' · ')

/** The offer of offers that counts: the best one of the shop itself, or of
 *  anyone listed with otherSellers. Mirrors product.Read in the Go code. */
export function offerThatCounts(offers: Offer[], otherSellers: boolean): Offer | null {
  return offers.find((o) => o.seller === '' || otherSellers) ?? null
}

/** Whether pricehawk reads Amazon's other stores on the pages of shop. */
export const isAmazon = (shop: string) => /^amazon\./.test(shop)

/** The intervals offered, in minutes. */
export const INTERVALS = [15, 30, 60, 180, 360, 720, 1440]

/** 15 → "15 minutes", 60 → "hour", 180 → "3 hours", 1440 → "day". */
export function formatInterval(minutes: number): string {
  if (minutes % 1440 === 0) return minutes === 1440 ? 'day' : `${minutes / 1440} days`
  if (minutes % 60 === 0) return minutes === 60 ? 'hour' : `${minutes / 60} hours`
  return `${minutes} minutes`
}

const sameYear = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short' })
const otherYear = new Intl.DateTimeFormat('en-GB', { day: 'numeric', month: 'short', year: 'numeric' })
const timeOfDay = new Intl.DateTimeFormat('en-GB', { hour: '2-digit', minute: '2-digit' })

/** "18 Nov", or "18 Nov 2025" when not this year. */
export function formatDate(iso: string): string {
  const date = new Date(iso)
  return (date.getFullYear() === new Date().getFullYear() ? sameYear : otherYear).format(date)
}

/** "today at 09:00", "yesterday at 21:00", "tomorrow at 09:00" or
 *  "18 Nov at 09:00". */
export function formatWhen(iso: string): string {
  const date = new Date(iso)
  const days = Math.round((startOfDay(date) - startOfDay(new Date())) / 86_400_000)
  const day = days === 0 ? 'today' : days === -1 ? 'yesterday' : days === 1 ? 'tomorrow' : formatDate(iso)
  return `${day} at ${timeOfDay.format(date)}`
}

function startOfDay(date: Date): number {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate()).getTime()
}

export function plural(count: number, word: string, pluralWord = `${word}s`): string {
  return `${count.toLocaleString('en')} ${count === 1 ? word : pluralWord}`
}
