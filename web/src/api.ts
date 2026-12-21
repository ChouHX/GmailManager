export type ProviderKey = 'gmail' | 'outlook' | 'gmx' | 'mailcom' | 'webde'

export interface Provider {
  key: ProviderKey
  label: string
  short: string
  host: string
  port: number
  passwordLabel: string
  hint: string
  count: number
  imapProxy: string
}

export interface Account {
  id: number
  email: string
  provider: ProviderKey | string
  imapHost: string
  imapPort: number
  password: string
  totpSecret: string
  appPassword: string
  /** Microsoft Graph credentials (Outlook only). */
  graphToken: string
  graphClientId: string
  graphRefreshToken: string
  note: string
  hasPassword: boolean
  hasTotp: boolean
  hasAppPassword: boolean
  hasGraphToken: boolean
  hasGraphRefreshToken: boolean
  lastFetchAt: number
  lastFetchStatus: '' | 'ok' | 'error'
  lastFetchError: string
  lastFetchSubject: string
  lastFetchFrom: string
  lastFetchDate: number
  lastFetchSeen: boolean
  createdAt: number
  updatedAt: number
}

export interface AccountPage {
  items: Account[]
  total: number
  page: number
  pageSize: number
}

export interface Stats {
  total: number
  withAppPassword: number
  fetchOk: number
  fetchFailed: number
  fetchedToday: number
}

export interface PasswordChangeInput {
  /** Selected account ids. Empty means every account of `provider`. */
  ids?: number[]
  provider?: string
  /** New password = old password + suffix. */
  suffix: string
  threads: number
  delaySeconds: number
  timeoutSeconds: number
  retries: number
  /** One proxy per line is parsed on the client; empty = direct. */
  proxies: string[]
}

export type PasswordChangeItemStatus = 'queued' | 'running' | 'ok' | 'pending' | 'failed'

export interface PasswordChangeItem {
  accountId: number
  email: string
  status: PasswordChangeItemStatus
  message: string
  detail?: string
}

export interface PasswordChangeJobSummary {
  id: string
  state: 'running' | 'done' | 'canceled'
  provider: string
  total: number
  done: number
  ok: number
  pending: number
  failed: number
  startedAt: number
  finishedAt: number
}

export interface PasswordChangeJob {
  id: string
  state: 'running' | 'done' | 'canceled'
  provider: string
  total: number
  done: number
  ok: number
  pending: number
  failed: number
  items: PasswordChangeItem[]
  startedAt: number
  finishedAt: number
}

export interface AccountInput {
  email: string
  provider?: string
  password: string
  totpSecret: string
  appPassword: string
  /** Microsoft Graph credentials for Outlook accounts (optional). */
  graphToken?: string
  graphClientId?: string
  graphRefreshToken?: string
  note: string
  imapHost?: string
  imapPort?: number
}

export interface MessageSummary {
  uid: number
  mailbox: string
  subject: string
  from: string
  fromName: string
  to: string
  date: number
  size: number
  seen: boolean
  flags: string[] | null
  snippet?: string
  messageId?: string
  /** Provider-native message id (Microsoft Graph). */
  remoteId?: string
  hasAttachment: boolean
  folderLabel: string
  /** 6-digit verification codes found in the subject / snippet / body. */
  codes?: string[]
}

export interface Attachment {
  filename: string
  mimeType: string
  size: number
  partPath: string
}

export interface MessageDetail extends MessageSummary {
  text: string
  html: string
  rawHtml: boolean
  attachments: Attachment[] | null
  codes?: string[]
}

export interface FetchResult {
  accountId: number
  email: string
  ok: boolean
  error?: string
  messages: MessageSummary[] | null
  fetchedAt: number
  durationMs: number
  provider?: string
  host?: string
}

export interface FetchLink {
  accountId: number
  email: string
  token: string
  url: string
  createdAt: number
  lastUsedAt: number
  useCount: number
}

export interface ImportResult {
  created: number
  updated: number
  skipped: number
  failed: number
  rows: { email: string; provider?: string; status: string; message: string }[]
}

export class ApiError extends Error {
  status: number
  constructor(message: string, status: number) {
    super(message)
    this.status = status
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, {
    credentials: 'same-origin',
    headers: init?.body ? { 'Content-Type': 'application/json' } : undefined,
    ...init,
  })

  const text = await res.text()
  let data: unknown = null
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      data = text
    }
  }

  if (!res.ok) {
    const message =
      data && typeof data === 'object' && 'error' in (data as Record<string, unknown>)
        ? String((data as Record<string, unknown>).error)
        : `请求失败 (${res.status})`
    throw new ApiError(message, res.status)
  }
  return data as T
}

const json = (body: unknown): RequestInit => ({ method: 'POST', body: JSON.stringify(body) })

export const api = {
  login: (username: string, password: string) =>
    request<{ username: string; defaultPasswordInUse: boolean }>('/api/auth/login', json({ username, password })),
  logout: () => request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),
  me: () => request<{ username: string; defaultPasswordInUse: boolean }>('/api/auth/me'),

  stats: () => request<Stats>('/api/stats'),

  listAccounts: (page: number, pageSize: number, q: string, provider?: string) =>
    request<AccountPage>(
      `/api/accounts?page=${page}&pageSize=${pageSize}&q=${encodeURIComponent(q)}` +
        (provider ? `&provider=${encodeURIComponent(provider)}` : ''),
    ),
  createAccount: (input: AccountInput) => request<{ id: number }>('/api/accounts', json(input)),
  updateAccount: (id: number, input: AccountInput) =>
    request<{ ok: boolean }>(`/api/accounts/${id}`, { ...json(input), method: 'PUT' }),
  deleteAccount: (id: number) => request<{ ok: boolean }>(`/api/accounts/${id}`, { method: 'DELETE' }),
  deleteAccounts: (ids: number[]) => request<{ deleted: number }>('/api/accounts/batch-delete', json({ ids })),
  /** Wipes the whole account pool (accounts, share links and watch tasks). */
  clearAccounts: (confirm: string, provider?: string) =>
    request<{ deleted: number }>('/api/accounts/clear', json({ confirm, provider })),
  importAccounts: (content: string, overwrite: boolean, provider?: string, note?: string) =>
    request<ImportResult>('/api/accounts/import', json({ content, overwrite, provider, note })),
  /**
   * Batch note (备注). Pass `ids` for a selection, or `provider` to label a
   * whole tab. An empty note clears it.
   */
  bulkNotes: (input: { ids?: number[]; provider?: string; note: string }) =>
    request<{ updated: number }>('/api/accounts/notes', json(input)),
  /** Starts a GMX / mail.com batch password change job. */
  startPasswordChange: (input: PasswordChangeInput) =>
    request<{ id: string; total: number }>('/api/password-change', json(input)),
  /** Recent jobs, newest first — used to restore progress after a tab switch. */
  passwordChangeJobs: () => request<{ items: PasswordChangeJobSummary[] }>('/api/password-change'),
  passwordChangeJob: (id: string) => request<PasswordChangeJob>(`/api/password-change/${id}`),
  cancelPasswordChange: (id: string) =>
    request<{ ok: boolean }>(`/api/password-change/${id}/cancel`, { method: 'POST' }),
  providers: () => request<{ items: Provider[] }>('/api/providers'),
  exportUrl: (ids?: number[]) =>
    ids && ids.length ? `/api/accounts/export?ids=${ids.join(',')}` : '/api/accounts/export',
  verifyAccount: (id: number) =>
    request<{ ok: boolean; message: string }>(`/api/accounts/${id}/verify`, { method: 'POST' }),
  totp: (id: number) => request<{ code: string; remaining: number; period: number }>(`/api/accounts/${id}/totp`),
  /** Decrypted credential of one account, used for copy / reveal on demand. */
  secret: (id: number) =>
    request<{
      email: string
      provider: string
      password: string
      appPassword: string
      primary: string
    }>(`/api/accounts/${id}/secret`),

  accountLink: (id: number) => request<FetchLink>(`/api/accounts/${id}/link`),
  revokeLink: (id: number) =>
    request<{ ok: boolean }>(`/api/accounts/${id}/link/revoke`, { method: 'POST' }),
  /** Pass an empty array to generate/reuse links for the whole pool. */
  bulkLinks: (ids: number[]) => request<{ links: FetchLink[] }>('/api/accounts/links', json({ ids })),
  exportLinksUrl: (ids?: number[]) =>
    ids && ids.length ? `/api/accounts/links/export?ids=${ids.join(',')}` : '/api/accounts/links/export',

  fetchAccount: (id: number, limit = 10, folder = 'auto') =>
    request<FetchResult>(`/api/fetch/${id}?limit=${limit}&folder=${folder}`),
  fetchBatch: (ids: number[], limit = 1, folder = 'auto') =>
    request<{ results: FetchResult[] }>('/api/fetch/batch', json({ ids, limit, folder })),
  listWatches: () => request<{ items: Watch[]; status?: WatchStatus }>('/api/watches'),
  createWatch: (input: WatchInput) => request<{ id: number }>('/api/watches', json(input)),
  updateWatch: (id: number, input: WatchInput) =>
    request<{ ok: boolean }>(`/api/watches/${id}`, { ...json(input), method: 'PUT' }),
  deleteWatch: (id: number) => request<{ ok: boolean }>(`/api/watches/${id}`, { method: 'DELETE' }),
  toggleWatch: (id: number) =>
    request<{ ok: boolean; enabled: boolean }>(`/api/watches/${id}/toggle`, { method: 'POST' }),
  runWatch: (id: number) => request<WatchRunResult>(`/api/watches/${id}/run`, { method: 'POST' }),
  testWebhook: (url: string) =>
    request<{ ok: boolean; message: string }>('/api/watches/webhook-test', json({ url })),

  message: (id: number, mailbox: string, uid: number, remoteId?: string) =>
    request<MessageDetail>(
      `/api/fetch/${id}/message?mailbox=${encodeURIComponent(mailbox)}&uid=${uid}` +
        (remoteId ? `&mid=${encodeURIComponent(remoteId)}` : ''),
    ),
}

// ---------- watch tasks (scheduled polling + Discord webhook) ----------

export interface Watch {
  id: number
  accountId: number
  /** Provider category key (gmail / gmx / mailcom / webde); empty = whole pool. */
  provider: string
  email: string
  name: string
  enabled: boolean
  subject: string
  from: string
  folder: string
  intervalSeconds: number
  webhookUrl: string
  lastRunAt: number
  lastStatus: '' | 'ok' | 'error' | 'disabled'
  lastError: string
  lastHitAt: number
  lastHitCount: number
  totalHits: number
  lastNotifiedAt: number
  lastDurationMs: number
  createdAt: number
  updatedAt: number
}

export interface WatchStatus {
  startedAt: string
  lastTick: string
  active: number
}

export interface WatchInput {
  accountId: number
  provider: string
  name: string
  enabled: boolean
  subject: string
  from: string
  folder: string
  intervalSeconds: number
  webhookUrl: string
}

export interface WatchRunResult {
  task: Watch
  ok: boolean
  error?: string
  fetched: number
  hits: MessageSummary[]
  notified: boolean
  notifyError?: string
  durationMs: number
}
