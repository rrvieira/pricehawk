import { CircleAlert, Search, Send, Undo2 } from 'lucide-react'
import { useEffect, useState, type FormEvent } from 'react'
import {
  ApiError,
  fetchChats,
  fetchSettings,
  saveSettings,
  testTelegram,
  type Chat,
  type Problems,
  type Settings,
  type SettingsState,
} from '../api'
import { formatInterval, INTERVALS } from '../format'
import { SecretField, SelectField, TextField } from './fields'

type Telegram = Settings['telegram']

const sameURL = (a: string, b: string) => a.trim().replace(/\/+$/, '') === b

interface Props {
  /** Called once the settings are saved. */
  onSaved: (state: SettingsState) => void
  /** Called with whether there are changes not saved yet. */
  onDirtyChange: (dirty: boolean) => void
}

/** Where the alerts go, and how often products are checked. */
export function SettingsPage({ onSaved, onDirtyChange }: Props) {
  const [saved, setSaved] = useState<SettingsState | null>(null)
  const [draft, setDraft] = useState<Settings | null>(null)
  const [problems, setProblems] = useState<Problems>({})
  const [loadError, setLoadError] = useState<string | null>(null)
  const [loads, setLoads] = useState(0)
  const [saving, setSaving] = useState(false)
  const [saveError, setSaveError] = useState<string | null>(null)

  useEffect(() => {
    const ctrl = new AbortController()
    fetchSettings(ctrl.signal)
      .then((state) => {
        setSaved(state)
        setDraft(state.settings)
        setProblems(state.problems)
        setLoadError(null)
      })
      .catch((err: Error) => {
        if (!ctrl.signal.aborted) setLoadError(err.message)
      })
    return () => ctrl.abort()
  }, [loads])

  const dirty = saved !== null && draft !== null && JSON.stringify(draft) !== JSON.stringify(saved.settings)
  useEffect(() => onDirtyChange(dirty), [dirty, onDirtyChange])
  useEffect(() => () => onDirtyChange(false), [onDirtyChange])
  useEffect(() => {
    if (!dirty) return
    const onBeforeUnload = (ev: BeforeUnloadEvent) => ev.preventDefault()
    window.addEventListener('beforeunload', onBeforeUnload)
    return () => window.removeEventListener('beforeunload', onBeforeUnload)
  }, [dirty])

  if (!saved || !draft) {
    return loadError ? (
      <div className="state">
        <CircleAlert size={40} />
        <h2>Couldn't load the settings</h2>
        <p>{loadError}</p>
        <div className="state-actions">
          <button type="button" className="btn" onClick={() => setLoads((n) => n + 1)}>
            Retry
          </button>
        </div>
      </div>
    ) : null
  }

  const forget = (...fields: string[]) =>
    setProblems((p) => {
      const rest = { ...p }
      for (const f of fields) delete rest[f]
      return rest
    })

  const setTelegram = (change: Partial<Telegram>) => {
    setDraft((d) => d && { ...d, telegram: { ...d.telegram, ...change } })
    forget(...Object.keys(change).map((k) => `telegram.${k}`))
  }

  /** The props of the text field of a Telegram setting. */
  const field = (key: keyof Telegram) => ({
    value: draft.telegram[key],
    problem: problems[`telegram.${key}`],
    onChange: (value: string) => setTelegram({ [key]: value }),
  })

  const save = async (ev: FormEvent) => {
    ev.preventDefault()
    setSaveError(null)
    setSaving(true)
    try {
      const state = await saveSettings(draft)
      setSaved(state)
      setDraft(state.settings)
      setProblems(state.problems)
      onSaved(state)
    } catch (err) {
      const e = err as ApiError
      if (e.problems) {
        setProblems(e.problems)
        setSaveError(`${e.message}.`)
      } else {
        setSaveError(`Couldn't save: ${e.message}`)
      }
    } finally {
      setSaving(false)
    }
  }

  const discard = () => {
    setDraft(saved.settings)
    setProblems(saved.problems)
    setSaveError(null)
  }

  const origin = window.location.origin
  const tokenSaved = saved.secrets['telegram.token']

  return (
    <form className="settings" onSubmit={save} noValidate>
      {Object.keys(saved.problems).length > 0 && (
        <div className="notice error" role="status">
          <span>Pricehawk checks nothing until the settings marked below are complete.</span>
        </div>
      )}

      <section className="settings-section" aria-labelledby="settings-telegram">
        <h2 id="settings-telegram">Telegram</h2>
        <p className="section-hint">
          The alerts come from a bot of yours:{' '}
          <a href="https://t.me/BotFather" target="_blank" rel="noreferrer">
            @BotFather
          </a>{' '}
          creates it and gives its token. Add it to a group to have the alerts there, apart from other chats.
        </p>
        <div className="fields">
          <SecretField label="Bot token" saved={tokenSaved} {...field('token')} />
          <ChatFinder
            token={draft.telegram.token}
            tokenSaved={tokenSaved}
            onPick={(chatId, topicId) => setTelegram({ chatId, topicId })}
          />
          <div className="columns">
            <TextField
              label="Chat ID"
              inputMode="numeric"
              placeholder="-1001234567890"
              hint="Numeric. A group's starts with -100."
              {...field('chatId')}
            />
            <TextField
              label="Topic ID"
              inputMode="numeric"
              placeholder="None"
              hint="For a group with topics, to have the alerts in one."
              {...field('topicId')}
            />
          </div>
          <TextField
            label="Address of this page"
            type="url"
            placeholder={origin}
            hint="The alerts link to it, so it must work where you read them. Empty: they link to the shops only."
            action={
              !sameURL(draft.telegram.pageUrl, origin) && (
                <button type="button" className="link-btn" onClick={() => setTelegram({ pageUrl: origin })}>
                  Use {origin}
                </button>
              )
            }
            {...field('pageUrl')}
          />
          <TestMessage telegram={draft.telegram} onProblems={(p) => setProblems((cur) => ({ ...cur, ...p }))} />
        </div>
      </section>

      <section className="settings-section" aria-labelledby="settings-checks">
        <h2 id="settings-checks">Checks</h2>
        <p className="section-hint">
          How often each product is checked, unless set otherwise for it. Shops take pages read too often for a bot's.
        </p>
        <div className="fields">
          <SelectField
            label="Check every"
            className="short"
            value={draft.intervalMinutes}
            options={INTERVALS.map((m) => ({ value: m, label: formatInterval(m) }))}
            problem={problems.intervalMinutes}
            onChange={(intervalMinutes) => {
              setDraft({ ...draft, intervalMinutes })
              forget('intervalMinutes')
            }}
          />
        </div>
      </section>

      <div className="save-bar">
        <span className={`save-status${saveError ? ' failed' : ''}`} role="status">
          {saveError ?? (dirty ? 'Unsaved changes' : '')}
        </span>
        <button type="button" className="btn" disabled={!dirty || saving} onClick={discard}>
          <Undo2 size={16} aria-hidden /> Discard
        </button>
        <button type="submit" className="btn primary" disabled={!dirty || saving}>
          {saving ? 'Saving…' : 'Save'}
        </button>
      </div>
    </form>
  )
}

interface ChatFinderProps {
  token: string
  tokenSaved: boolean
  onPick: (chatId: string, topicId: string) => void
}

/** Lists the chats the bot got messages from lately, to pick one. */
function ChatFinder({ token, tokenSaved, onPick }: ChatFinderProps) {
  const [chats, setChats] = useState<Chat[] | null>(null)
  const [finding, setFinding] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const find = async () => {
    setFinding(true)
    setError(null)
    try {
      setChats(await fetchChats(token))
    } catch (err) {
      const e = err as ApiError
      setError(e.problems ? 'Enter the bot token first.' : e.message)
      setChats(null)
    } finally {
      setFinding(false)
    }
  }

  return (
    <div className="chat-finder">
      <div className="connection">
        <button type="button" className="btn small" disabled={finding || (!token && !tokenSaved)} onClick={find}>
          <Search size={14} aria-hidden /> {finding ? 'Looking…' : 'Find the chat'}
        </button>
        <span className="field-note">
          Send the bot a message first, or <code>/start</code> in the group or topic.
        </span>
      </div>
      {error && <p className="connection-failed">{error}</p>}
      {chats &&
        (chats.length === 0 ? (
          <p className="field-note">No messages to the bot lately: send it one, then look again.</p>
        ) : (
          <ul className="chats">
            {chats.flatMap((c) => [
              <li key={c.id}>
                <button type="button" className="link-btn" onClick={() => onPick(String(c.id), '')}>
                  {c.name || c.id}
                </button>{' '}
                <span className="muted">
                  {c.type} · {c.id}
                </span>
              </li>,
              ...c.topics.map((t) => (
                <li key={`${c.id}/${t.id}`} className="topic">
                  <button type="button" className="link-btn" onClick={() => onPick(String(c.id), String(t.id))}>
                    {c.name} › {t.name || `topic ${t.id}`}
                  </button>{' '}
                  <span className="muted">topic {t.id}</span>
                </li>
              )),
            ])}
          </ul>
        ))}
    </div>
  )
}

/** Sends a test message as the settings typed say. */
function TestMessage({ telegram, onProblems }: { telegram: Telegram; onProblems: (p: Problems) => void }) {
  const [sending, setSending] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; text: string; for: string } | null>(null)
  const key = JSON.stringify(telegram)

  const send = async () => {
    setSending(true)
    setResult(null)
    try {
      await testTelegram(telegram)
      setResult({ ok: true, text: 'Sent: check the chat.', for: key })
    } catch (err) {
      const e = err as ApiError
      if (e.problems) onProblems(e.problems)
      setResult({ ok: false, text: e.problems ? Object.values(e.problems).join(' ') : e.message, for: key })
    } finally {
      setSending(false)
    }
  }

  // A change of the settings makes the last test moot.
  const shown = result?.for === key ? result : null
  return (
    <div className="connection">
      <button type="button" className="btn small" disabled={sending} onClick={send}>
        <Send size={14} aria-hidden /> {sending ? 'Sending…' : 'Send a test message'}
      </button>
      {shown && (
        <span className={shown.ok ? 'connection-ok' : 'connection-failed'} role="status">
          {shown.text}
        </span>
      )}
    </div>
  )
}
