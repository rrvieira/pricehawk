/** Mirrors shop.Availability in the Go code. */
export type Availability = 'in_stock' | 'pre_order' | 'out_of_stock'

/** Mirrors product.Problem in the Go code. */
export type Problem = 'blocked' | 'unreadable' | 'variant' | 'gone' | 'unreachable'

export interface Money {
  /** Hundredths of the currency. */
  cents: number
  /** ISO 4217 code, e.g. EUR. */
  currency: string
}

/** A trait that sets a variant apart, e.g. Cor: Preto. */
export interface Attribute {
  name: string
  value: string
}

/** What to be told about a product. */
export interface Watch {
  /** When it can be bought again. */
  stock: boolean
  /** When its price drops: to target or below, or by any amount when 0. */
  price: boolean
  /** In cents. */
  target: number
  /** Also count Amazon's other stores, e.g. Amazon UK on amazon.es. */
  otherSellers: boolean
}

export interface ProductState {
  /** Null when unknown, as when nobody that counts sells it. */
  price: Money | null
  availability: Availability
  /** Who sells it, when not the shop itself. */
  seller: string
  readAt: string
  checkedAt: string
  nextCheck: string
  /** The checks in a row that failed, since when, and why the last did. */
  failures: number
  failingSince?: string
  problem?: Problem
  error?: string
}

export interface Observation {
  at: string
  price: Money | null
  availability: Availability
}

export interface Product {
  id: number
  /** The exact variant watched. */
  url: string
  /** E.g. amazon.es. */
  shop: string
  itemId: string
  name: string
  imageUrl: string
  attributes: Attribute[]
  watch: Watch
  /** 0 for the default of the settings. */
  intervalMinutes: number
  paused: boolean
  state: ProductState
  /** Oldest first: a row whenever the price or availability changed. Only
   *  in the list of products. */
  history?: Observation[]
  createdAt: string
}

export interface Offer {
  price: Money | null
  availability: Availability
  /** Empty for the shop itself. */
  seller: string
}

/** A variant of a product, as a page shows it. */
export interface Item {
  id: string
  name: string
  url: string
  imageUrl: string
  attributes: Attribute[]
  /** Best first: the buyable ones, cheapest first. */
  offers: Offer[]
  /** The page names the variant without showing its offers: previewing its
   *  url does. */
  partial: boolean
}

export interface Preview {
  shop: string
  /** The index of the variant the link chose, or -1. */
  selected: number
  items: Item[]
}

/** What the checker is up to. */
export interface Status {
  /** False until Telegram is set up: nothing is checked until then. */
  configured: boolean
  checking: boolean
  /** When the next product is due. */
  next?: string
}

/** Mirrors settings.Settings in the Go code. */
export interface Settings {
  telegram: {
    /** Always empty as received. Left empty, the saved one is kept. */
    token: string
    chatId: string
    /** Empty for none. */
    topicId: string
    /** Where alerts link to. */
    pageUrl: string
  }
  intervalMinutes: number
}

/** What is missing or invalid, by field: its path, e.g. "telegram.chatId". */
export type Problems = Record<string, string>

export interface SettingsState {
  /** Without the bot token. */
  settings: Settings
  secrets: Record<'telegram.token', boolean>
  /** What keeps the saved settings from being used. */
  problems: Problems
}

export interface Chat {
  id: number
  name: string
  type: 'private' | 'group' | 'supergroup' | 'channel'
  topics: { id: number; name: string }[]
}

export class ApiError extends Error {
  status: number
  /** What is wrong with what was sent, by field, if that is why. */
  problems?: Problems
  /** Why a product page could not be read, if that is why. */
  problem?: Problem

  constructor(status: number, message: string, problems?: Problems, problem?: Problem) {
    super(message)
    this.status = status
    this.problems = problems
    this.problem = problem
  }
}

interface RequestOptions {
  signal?: AbortSignal
  /** Sent as JSON. */
  body?: unknown
}

async function request<T>(method: string, url: string, { signal, body }: RequestOptions = {}): Promise<T> {
  const init: RequestInit = { method, signal }
  if (body !== undefined) {
    init.headers = { 'Content-Type': 'application/json' }
    init.body = JSON.stringify(body)
  }
  const res = await fetch(url, init)
  if (!res.ok) {
    const text = await res.text()
    let message = text.trim() || res.statusText
    let problems: Problems | undefined
    let problem: Problem | undefined
    try {
      const data = JSON.parse(text) as { error?: string; problems?: Problems; problem?: Problem }
      message = data.error ?? message
      problems = data.problems
      problem = data.problem
    } catch {
      // Not a JSON error, e.g. from a proxy: keep the text.
    }
    throw new ApiError(res.status, message, problems, problem)
  }
  return (res.status === 204 ? undefined : await res.json()) as T
}

export const fetchStatus = (signal?: AbortSignal) => request<Status>('GET', '/api/status', { signal })

export const fetchProducts = (signal: AbortSignal) =>
  request<{ products: Product[] }>('GET', '/api/products', { signal }).then((r) => r.products)

/** Reads a product page, which tells whether pricehawk can follow it. */
export const previewProduct = (url: string, signal?: AbortSignal) =>
  request<Preview>('POST', '/api/products/preview', { body: { url }, signal })

/** What is set of a product. */
export interface WatchRequest {
  watch: Watch
  intervalMinutes: number
  paused: boolean
}

export const addProduct = (url: string, itemId: string, req: WatchRequest) =>
  request<Product>('POST', '/api/products', { body: { url, itemId, ...req } })

export const updateProduct = (id: number, req: WatchRequest) =>
  request<Product>('PUT', `/api/products/${id}`, { body: req })

export const deleteProduct = (id: number) => request<void>('DELETE', `/api/products/${id}`)

/** Checks a product now, and resolves with it once checked. */
export const checkProduct = (id: number) => request<Product>('POST', `/api/products/${id}/check`)

export const fetchSettings = (signal?: AbortSignal) => request<SettingsState>('GET', '/api/settings', { signal })

/** Saves the settings. Fails with problems when some are missing or
 *  invalid. */
export const saveSettings = (settings: Settings) => request<SettingsState>('PUT', '/api/settings', { body: settings })

/** Sends a test message as telegram says; an empty token stands for the
 *  saved one. */
export const testTelegram = (telegram: Settings['telegram']) =>
  request<void>('POST', '/api/settings/telegram/test', { body: telegram })

/** Lists the chats the bot got messages from lately; an empty token stands
 *  for the saved one. */
export const fetchChats = (token: string) =>
  request<{ chats: Chat[] }>('POST', '/api/settings/telegram/chats', { body: { token } }).then((r) => r.chats)
