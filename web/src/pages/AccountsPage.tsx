import { useEffect, useMemo, useRef, useState } from 'react'
import {
  Check,
  Copy,
  Eye,
  EyeOff,
  KeyRound,
  Link2,
  Loader2,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  Upload,
  Eraser,
  Download,
  ExternalLink,
  StickyNote,
} from 'lucide-react'
import { AnimatePresence, motion } from 'motion/react'
import {
  api,
  ApiError,
  type Account,
  type ImportResult,
  type Provider,
  type ProviderKey,
} from '../api'
import { useToast } from '../components/ToastProvider'
import { PageHeader, EmptyState } from '../components/PageHeader'
import { AccountDialog } from './AccountDialog'
import { PasswordChangeDialog } from './PasswordChangeDialog'
import { copyText, formatDateTime, relativeTime } from '../utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Badge } from '@/components/ui/badge'
import { Checkbox } from '@/components/ui/checkbox'
import { Switch } from '@/components/ui/switch'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { Separator } from '@/components/ui/separator'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Pagination, PAGE_SIZE_OPTIONS } from '@/components/ui/pagination'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import Loader from '@/components/kokonutui/loader'

/** localStorage key so the chosen page size survives reloads. */
const PAGE_SIZE_KEY = 'gm.accounts.pageSize'
const DEFAULT_PAGE_SIZE = 10

function readPageSize(): number {
  const raw = Number(localStorage.getItem(PAGE_SIZE_KEY))
  return PAGE_SIZE_OPTIONS.includes(raw) ? raw : DEFAULT_PAGE_SIZE
}

/** Confirmation phrase required by the backend for the destructive clear. */
const CLEAR_PHRASE = '清空'

/** Import layout expected by a provider tab. */
export function formatFor(key: string): string {
  return key === 'gmail'
    ? '邮箱----密码----2FA密钥----应用专用密码'
    : '邮箱----密码'
}

export function AccountsPage() {
  const { toast } = useToast()
  const [rows, setRows] = useState<Account[]>([])
  const [total, setTotal] = useState(0)
  const [page, setPage] = useState(1)
  const [pageSize, setPageSize] = useState(readPageSize)
  const [query, setQuery] = useState('')
  const [searchInput, setSearchInput] = useState('')
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState<number[]>([])

  const [dialogOpen, setDialogOpen] = useState(false)
  const [editing, setEditing] = useState<Account | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<Account | null>(null)
  const [bulkDelete, setBulkDelete] = useState(false)
  const [clearOpen, setClearOpen] = useState(false)
  const [pwOpen, setPwOpen] = useState(false)
  const [clearInput, setClearInput] = useState('')
  const [clearBusy, setClearBusy] = useState(false)
  const [importOpen, setImportOpen] = useState(false)
  const [linkFor, setLinkFor] = useState<Account | null>(null)
  const [linkBusy, setLinkBusy] = useState(false)
  const [bulkLinkBusy, setBulkLinkBusy] = useState(false)
  const [noteOpen, setNoteOpen] = useState(false)
  const [noteScope, setNoteScope] = useState<'selected' | 'tab'>('selected')
  const [totpFor, setTotpFor] = useState<Account | null>(null)
  const [totp, setTotp] = useState<{ code: string; remaining: number } | null>(null)

  // Provider tabs: the account pool is split per mail service.
  const [providers, setProviders] = useState<Provider[]>([])
  const [activeProvider, setActiveProvider] = useState<ProviderKey>('gmail')
  const [activeTotals, setActiveTotals] = useState<Record<string, number>>({})

  const pageCount = Math.max(1, Math.ceil(total / pageSize))
  const current = providers.find((p) => p.key === activeProvider) ?? null
  const totalAll = providers.reduce((sum, p) => sum + (activeTotals[p.key] ?? 0), 0)

  /** Loads the provider catalogue (also refreshes the per-tab counters). */
  const loadProviders = async (keepActive = true) => {
    try {
      const res = await api.providers()
      const items = res.items ?? []
      setProviders(items)
      const counts: Record<string, number> = {}
      for (const p of items) counts[p.key] = p.count ?? 0
      setActiveTotals(counts)
      if (!keepActive || !items.some((p) => p.key === activeProvider)) {
        const first = items.find((p) => (counts[p.key] ?? 0) > 0) ?? items[0]
        if (first) setActiveProvider(first.key)
      }
    } catch {
      /* the tabs simply stay empty; the account list still works */
    }
  }

  // Only the newest request may write state: a slow response for page 1 must
  // never overwrite page 2 (that looked like "pagination does nothing").
  const loadSeq = useRef(0)

  const load = async (opts?: { silent?: boolean }) => {
    const seq = ++loadSeq.current
    if (!opts?.silent) setLoading(true)
    setError('')
    try {
      const res = await api.listAccounts(page, pageSize, query, activeProvider)
      if (seq !== loadSeq.current) return
      setRows(res.items ?? [])
      setTotal(res.total)
      setSelected((prev) => prev.filter((id) => (res.items ?? []).some((r) => r.id === id)))
    } catch (err) {
      if (seq !== loadSeq.current) return
      setError(err instanceof ApiError ? err.message : '加载失败')
    } finally {
      if (seq === loadSeq.current) setLoading(false)
    }
  }

  useEffect(() => {
    void loadProviders()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useEffect(() => {
    void load()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page, pageSize, query, activeProvider])

  // Remember the page size for the next visit.
  useEffect(() => {
    localStorage.setItem(PAGE_SIZE_KEY, String(pageSize))
  }, [pageSize])

  const changePageSize = (size: number) => {
    setPageSize(size)
    setPage(1)
  }

  // Switching tabs resets pagination and the selection of the previous tab.
  const switchProvider = (key: string) => {
    if (key === activeProvider) return
    setActiveProvider(key as ProviderKey)
    setPage(1)
    setSelected([])
  }

  // Debounced search. Only reacts to real typing: on mount it must not reset
  // the page, otherwise a quick "next page" click gets undone 350ms later.
  const firstSearchRun = useRef(true)
  useEffect(() => {
    if (firstSearchRun.current) {
      firstSearchRun.current = false
      return
    }
    const t = setTimeout(() => {
      setPage(1)
      setQuery(searchInput.trim())
    }, 350)
    return () => clearTimeout(t)
  }, [searchInput])

  // Keep the page in range when the last page loses its rows (deletes, clear).
  useEffect(() => {
    if (!loading && page > pageCount) setPage(pageCount)
  }, [loading, page, pageCount])

  useEffect(() => {
    if (!totpFor) return
    const tick = async () => {
      try {
        const res = await api.totp(totpFor.id)
        setTotp({ code: res.code, remaining: res.remaining })
      } catch (err) {
        toast(err instanceof ApiError ? err.message : '获取 2FA 失败', 'error')
        setTotpFor(null)
      }
    }
    void tick()
    const timer = setInterval(() => void tick(), 5000)
    return () => clearInterval(timer)
  }, [totpFor, toast])

  const allSelected = rows.length > 0 && rows.every((r) => selected.includes(r.id))

  const toggleAll = () => setSelected(allSelected ? [] : rows.map((r) => r.id))
  const toggleOne = (id: number) =>
    setSelected((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))

  const handleDelete = async () => {
    if (!deleteTarget) return
    try {
      await api.deleteAccount(deleteTarget.id)
      toast('账号已删除', 'success')
      setDeleteTarget(null)
      if (rows.length === 1 && page > 1) setPage(page - 1)
      else void load({ silent: true })
      void loadProviders()
    } catch (err) {
      toast(err instanceof ApiError ? err.message : '删除失败', 'error')
    }
  }

  const handleBulkDelete = async () => {
    try {
      const res = await api.deleteAccounts(selected)
      toast(`已删除 ${res.deleted} 个账号`, 'success')
      setSelected([])
      setBulkDelete(false)
      setPage(1)
      void load({ silent: true })
      void loadProviders()
    } catch (err) {
      toast(err instanceof ApiError ? err.message : '批量删除失败', 'error')
    }
  }

  /** Wipes the accounts of the active provider (and their links / watches). */
  const handleClearPool = async () => {
    if (clearInput.trim() !== CLEAR_PHRASE) {
      toast(`请输入「${CLEAR_PHRASE}」以确认`, 'warning')
      return
    }
    setClearBusy(true)
    try {
      const res = await api.clearAccounts(CLEAR_PHRASE, activeProvider)
      const label = current?.label ?? activeProvider
      toast(
        res.deleted ? `${label} 号池已清空，共删除 ${res.deleted} 个账号` : `${label} 号池已经是空的`,
        'success',
      )
      setClearOpen(false)
      setClearInput('')
      setSelected([])
      setPage(1)
      void load({ silent: true })
      void loadProviders()
    } catch (err) {
      toast(err instanceof ApiError ? err.message : '清空失败', 'error')
    } finally {
      setClearBusy(false)
    }
  }

  const copyValue = async (value: string, label: string) => {
    const ok = await copyText(value)
    toast(ok ? `${label} 已复制` : '复制失败', ok ? 'success' : 'error')
  }

  /**
   * Copies a credential straight from the server. List responses only carry
   * masks, so the plaintext must be requested explicitly.
   */
  const copySecretOf = async (row: Account, field: 'password' | 'appPassword' | 'primary') => {
    try {
      const s = await api.secret(row.id)
      const value = s[field] || ''
      if (!value) {
        toast('该字段未设置', 'warning')
        return
      }
      await copyValue(value, field === 'appPassword' ? '应用密码' : field === 'password' ? '密码' : '取件密码')
    } catch (err) {
      toast(err instanceof ApiError ? err.message : '获取密码失败', 'error')
    }
  }

  const exportSelected = () => {
    const a = document.createElement('a')
    a.href = api.exportUrl(selected.length ? selected : undefined)
    a.download = ''
    document.body.appendChild(a)
    a.click()
    document.body.removeChild(a)
    toast(selected.length ? `正在导出 ${selected.length} 个账号` : '正在导出全部账号', 'info')
  }

  /** Opens the dialog for one account's share link. */
  const openLink = async (row: Account) => {
    setLinkFor(row)
    setLinkBusy(true)
    try {
      const link = await api.accountLink(row.id)
      setLinkFor({ ...row, shareUrl: link.url } as Account & { shareUrl: string })
    } catch (err) {
      toast(err instanceof ApiError ? err.message : '生成链接失败', 'error')
      setLinkFor(null)
    } finally {
      setLinkBusy(false)
    }
  }

  /**
   * Generates (or reuses) fetch links and downloads them as a text file.
   * With nothing selected it exports every account in the pool.
   */
  const exportLinks = async () => {
    const ids = selected.length ? selected : undefined
    setBulkLinkBusy(true)
    try {
      // Ensure the links exist first so the text file is complete.
      await api.bulkLinks(ids ?? [])
      const a = document.createElement('a')
      a.href = api.exportLinksUrl(ids)
      a.download = ''
      document.body.appendChild(a)
      a.click()
      document.body.removeChild(a)
      toast(
        ids
          ? `已生成并导出 ${ids.length} 个取件链接`
          : `已生成并导出全部 ${total} 个账号的取件链接`,
        'success',
      )
    } catch (err) {
      toast(err instanceof ApiError ? err.message : '导出链接失败', 'error')
    } finally {
      setBulkLinkBusy(false)
    }
  }

  return (
    <div className="space-y-3">
      <PageHeader
        title="账号管理"
        subtitle={
          current
            ? `${current.hint} 导入格式：${formatFor(current.key)}`
            : '按服务商分标签管理账号'
        }
        meta={
          <>
            <Badge variant="muted">
              {current?.label ?? ''} {total} 条
            </Badge>
            {totalAll !== total && <Badge variant="outline">全部 {totalAll} 条</Badge>}
          </>
        }
        actions={
          <>
            <Button variant="outline" size="sm" onClick={() => setImportOpen(true)}>
              <Upload className="size-3.5" />
              导入
            </Button>
            <Button variant="outline" size="sm" onClick={exportSelected}>
              <Download className="size-3.5" />
              {selected.length ? `导出 (${selected.length})` : '导出全部'}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={bulkLinkBusy || total === 0}
              onClick={() => void exportLinks()}
            >
              {bulkLinkBusy ? <Loader2 className="size-3.5 animate-spin" /> : <Link2 className="size-3.5" />}
              {selected.length ? `取件链接 (${selected.length})` : '导出取件链接'}
            </Button>
            <Button
              variant="outline"
              size="sm"
              disabled={total === 0}
              onClick={() => {
                setNoteScope('tab')
                setNoteOpen(true)
              }}
            >
              <StickyNote className="size-3.5" />
              批量备注
            </Button>
            {(current?.key === 'gmx' || current?.key === 'mailcom') && (
              <Button
                variant="outline"
                size="sm"
                disabled={total === 0}
                onClick={() => setPwOpen(true)}
              >
                <KeyRound className="size-3.5" />
                {selected.length ? `批量改密 (${selected.length})` : '批量改密'}
              </Button>
            )}
            <Button
              variant="outline"
              size="sm"
              className="text-destructive hover:text-destructive"
              disabled={total === 0}
              onClick={() => {
                setClearInput('')
                setClearOpen(true)
              }}
            >
              <Eraser className="size-3.5" />
              清空号池
            </Button>
            <Button
              size="sm"
              onClick={() => {
                setEditing(null)
                setDialogOpen(true)
              }}
            >
              <Plus className="size-3.5" />
              新增账号
            </Button>
          </>
        }
      />

      {/* Provider tabs: one account pool per mail service. */}
      <div className="flex flex-wrap items-center gap-2">
        <Tabs value={activeProvider} onValueChange={switchProvider}>
          <TabsList className="flex-wrap">
            {providers.map((p) => (
              <TabsTrigger key={p.key} value={p.key}>
                {p.label}
                <span className="ml-1 rounded bg-background/70 px-1 text-[9.5px] tabular-nums text-muted-foreground">
                  {activeTotals[p.key] ?? 0}
                </span>
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
        {current?.imapProxy ? (
          <Badge variant="outline" className="font-mono text-[9.5px]">
            proxy {current.imapProxy}
          </Badge>
        ) : null}
      </div>

      <div className="overflow-hidden rounded-xl border border-border bg-card shadow-xs">
        <div className="flex flex-wrap items-center gap-2 border-b border-border px-3 py-2">
          <div className="relative w-full sm:max-w-[260px]">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground/60" />
            <Input
              value={searchInput}
              onChange={(e) => setSearchInput(e.target.value)}
              placeholder="搜索邮箱或备注"
              className="h-8 pl-8 text-xs sm:h-7"
            />
          </div>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button variant="ghost" size="icon-sm" onClick={() => void load()} aria-label="刷新">
                <RefreshCw className="size-3.5" />
              </Button>
            </TooltipTrigger>
            <TooltipContent>刷新</TooltipContent>
          </Tooltip>
          <div className="flex-1" />
          <AnimatePresence>
            {selected.length > 0 && (
              <motion.div
                initial={{ opacity: 0, x: 6 }}
                animate={{ opacity: 1, x: 0 }}
                exit={{ opacity: 0, x: 6 }}
                className="flex items-center gap-2"
              >
                <span className="text-[11px] text-muted-foreground">已选 {selected.length} 项</span>
                <Button
                  variant="outline"
                  size="xs"
                  disabled={bulkLinkBusy}
                  onClick={() => void exportLinks()}
                >
                  {bulkLinkBusy ? (
                    <Loader2 className="size-3 animate-spin" />
                  ) : (
                    <Link2 className="size-3" />
                  )}
                  导出所选链接
                </Button>
                <Button
                  variant="outline"
                  size="xs"
                  onClick={() => {
                    setNoteScope('selected')
                    setNoteOpen(true)
                  }}
                >
                  <StickyNote className="size-3" />
                  批量备注
                </Button>
                <Button variant="outline" size="xs" className="text-destructive" onClick={() => setBulkDelete(true)}>
                  <Trash2 className="size-3" />
                  批量删除
                </Button>
              </motion.div>
            )}
          </AnimatePresence>
        </div>

        {error && (
          <div className="border-b border-border bg-destructive/6 px-3 py-2 text-[11.5px] text-destructive">
            {error}
          </div>
        )}

        {/* Phones: one card per account instead of a 930px-wide table. */}
        <div className="divide-y divide-border md:hidden">
          {loading && rows.length === 0 && (
            <Loader title="正在加载账号…" subtitle="读取本地数据库" size="sm" className="gap-3 py-8" />
          )}
          {!loading && rows.length === 0 && (
            <EmptyState
              icon={<KeyRound className="size-6" />}
              title="暂无账号"
              hint="通过「导入」粘贴账号列表，或点击「新增账号」手动添加"
              action={
                <Button variant="outline" size="sm" onClick={() => setImportOpen(true)}>
                  导入账号
                </Button>
              }
            />
          )}
          {rows.map((row) => (
            <div
              key={row.id}
              data-state={selected.includes(row.id) ? 'selected' : undefined}
              className="px-3 py-2.5 data-[state=selected]:bg-primary/[0.055]"
            >
              <div className="flex items-start gap-2">
                <Checkbox
                  checked={selected.includes(row.id)}
                  onCheckedChange={() => toggleOne(row.id)}
                  aria-label={`选择 ${row.email}`}
                  className="mt-1"
                />
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1">
                    <span className="truncate text-[12.5px] font-medium">{row.email}</span>
                    <IconAction label="复制邮箱" onClick={() => void copyValue(row.email, '邮箱')}>
                      <Copy className="size-3" />
                    </IconAction>
                  </div>
                  {row.note && (
                    <p className="truncate text-[10px] text-muted-foreground">{row.note}</p>
                  )}
                  <div className="mt-1.5 grid grid-cols-2 gap-x-3 gap-y-1 text-[10.5px]">
                    <MobileField label="账号密码">
                      <SecretCell value={row.password} onCopy={() => void copySecretOf(row, 'password')} />
                    </MobileField>
                    <MobileField label={row.provider === 'gmail' ? '应用密码' : '取件密码'}>
                      <SecretCell
                        value={primarySecret(row)}
                        onCopy={() => void copySecretOf(row, 'primary')}
                      />
                    </MobileField>
                    <MobileField label="2FA">
                      {row.provider === 'gmail' && row.hasTotp ? (
                        <button
                          type="button"
                          onClick={() => {
                            setTotp(null)
                            setTotpFor(row)
                          }}
                          className="inline-flex items-center gap-1 text-[11px] text-primary"
                        >
                          <KeyRound className="size-3" />
                          查看
                        </button>
                      ) : (
                        <span className="text-muted-foreground/70">
                          {row.provider === 'gmail' ? '未配置' : '—'}
                        </span>
                      )}
                    </MobileField>
                    <MobileField label="最近取件">
                      <span className="whitespace-nowrap">{relativeTime(row.lastFetchAt)}</span>
                    </MobileField>
                  </div>
                  <div className="mt-1.5 flex items-center gap-2">
                    <FetchStatus account={row} />
                  </div>
                </div>
                <div className="flex shrink-0 items-center gap-0.5">
                  <IconAction
                    label="编辑"
                    onClick={() => {
                      setEditing(row)
                      setDialogOpen(true)
                    }}
                  >
                    <Pencil className="size-3.5" />
                  </IconAction>
                  <IconAction label="取件链接" onClick={() => void openLink(row)}>
                    <Link2 className="size-3.5" />
                  </IconAction>
                  <IconAction label="删除" danger onClick={() => setDeleteTarget(row)}>
                    <Trash2 className="size-3.5" />
                  </IconAction>
                </div>
              </div>
            </div>
          ))}
        </div>

        <Table className="hidden min-w-[930px] table-fixed md:table">
          <TableHeader>
            <TableRow className="hover:bg-transparent">
              <TableHead className="w-9">
                <Checkbox
                  checked={allSelected ? true : selected.length > 0 ? 'indeterminate' : false}
                  onCheckedChange={toggleAll}
                  disabled={rows.length === 0}
                  aria-label="全选"
                />
              </TableHead>
              <TableHead className="w-[210px]">邮箱</TableHead>
              <TableHead className="w-[130px]">账号密码</TableHead>
              <TableHead className="w-[116px]">2FA 密钥</TableHead>
              <TableHead className="w-[130px]">取件密码</TableHead>
              <TableHead className="w-[142px]">最近取件</TableHead>
              <TableHead className="w-[146px]">状态</TableHead>
              <TableHead className="w-[76px] text-right">操作</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading && rows.length === 0 && (
              <TableRow className="hover:bg-transparent">
                <TableCell colSpan={8} className="py-6">
                  <Loader title="正在加载账号…" subtitle="读取本地数据库" size="sm" className="gap-3 p-0" />
                </TableCell>
              </TableRow>
            )}
            {!loading && rows.length === 0 && (
              <TableRow className="hover:bg-transparent">
                <TableCell colSpan={8} className="p-0">
                  <EmptyState
                    icon={<KeyRound className="size-6" />}
                    title="暂无账号"
                    hint="通过「导入」粘贴账号列表，或点击「新增账号」手动添加"
                    action={
                      <Button variant="outline" size="sm" onClick={() => setImportOpen(true)}>
                        导入账号
                      </Button>
                    }
                  />
                </TableCell>
              </TableRow>
            )}
            {rows.map((row) => (
              <TableRow key={row.id} data-state={selected.includes(row.id) ? 'selected' : undefined}>
                <TableCell>
                  <Checkbox
                    checked={selected.includes(row.id)}
                    onCheckedChange={() => toggleOne(row.id)}
                    aria-label={`选择 ${row.email}`}
                  />
                </TableCell>
                <TableCell>
                  <div className="flex min-w-0 items-center gap-1">
                    <span className="truncate text-[12px] font-medium">{row.email}</span>
                    <IconAction label="复制邮箱" onClick={() => void copyValue(row.email, '邮箱')}>
                      <Copy className="size-3" />
                    </IconAction>
                  </div>
                  {row.note && (
                    <p className="truncate text-[10px] text-muted-foreground">{row.note}</p>
                  )}
                </TableCell>
                <TableCell>
                  <SecretCell value={row.password} onCopy={() => void copySecretOf(row, 'password')} />
                </TableCell>
                <TableCell>
                  {row.provider !== 'gmail' ? (
                    <span className="text-[11px] text-muted-foreground/50">—</span>
                  ) : row.hasTotp ? (
                    <button
                      type="button"
                      onClick={() => {
                        setTotp(null)
                        setTotpFor(row)
                      }}
                      className="inline-flex items-center gap-1 rounded-md px-1 py-0.5 text-[11px] text-primary transition-colors hover:bg-primary/8"
                    >
                      <KeyRound className="size-3" />
                      查看 2FA
                    </button>
                  ) : (
                    <span className="text-[11px] text-muted-foreground/70">未配置</span>
                  )}
                </TableCell>
                <TableCell>
                  <SecretCell
                    value={primarySecret(row)}
                    onCopy={() => void copySecretOf(row, 'primary')}
                  />
                </TableCell>
                <TableCell>
                  <p className="text-[11px] whitespace-nowrap">{relativeTime(row.lastFetchAt)}</p>
                  <p className="text-[9.5px] whitespace-nowrap text-muted-foreground/80">
                    {row.lastFetchAt ? formatDateTime(row.lastFetchAt) : '—'}
                  </p>
                </TableCell>
                <TableCell>
                  <FetchStatus account={row} />
                </TableCell>
                <TableCell className="text-right">
                  <div className="flex items-center justify-end gap-0.5">
                    <IconAction
                      label="编辑"
                      onClick={() => {
                        setEditing(row)
                        setDialogOpen(true)
                      }}
                    >
                      <Pencil className="size-3.5" />
                    </IconAction>
                    <IconAction label="取件链接" onClick={() => void openLink(row)}>
                      <Link2 className="size-3.5" />
                    </IconAction>
                    <IconAction label="删除" danger onClick={() => setDeleteTarget(row)}>
                      <Trash2 className="size-3.5" />
                    </IconAction>
                  </div>
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>

        <div className="flex flex-col items-center gap-2 border-t border-border px-3 py-2 sm:flex-row sm:justify-between">
          <span className="text-[10.5px] text-muted-foreground">
            第 {page} / {pageCount} 页
          </span>
          <Pagination
            page={page}
            pageCount={pageCount}
            onChange={setPage}
            pageSize={pageSize}
            onPageSizeChange={changePageSize}
            total={total}
          />
        </div>
      </div>

      <AccountDialog
        open={dialogOpen}
        account={editing}
        provider={current}
        onClose={() => setDialogOpen(false)}
        onSaved={() => {
          void load({ silent: true })
          void loadProviders()
        }}
      />

      <NoteDialog
        open={noteOpen}
        scope={noteScope}
        selectedCount={selected.length}
        provider={current}
        tabTotal={total}
        selectedIds={selected}
        onClose={() => setNoteOpen(false)}
        onDone={() => void load({ silent: true })}
      />

      <ImportDialog
        open={importOpen}
        provider={current}
        onClose={() => setImportOpen(false)}
        onDone={() => {
          setPage(1)
          void load({ silent: true })
          void loadProviders()
        }}
      />

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        title="删除账号"
        confirmLabel="删除"
        danger
        onClose={() => setDeleteTarget(null)}
        onConfirm={handleDelete}
      >
        确认删除 <strong>{deleteTarget?.email}</strong>？此操作不可撤销，账号凭据将从数据库中移除。
      </ConfirmDialog>

      <ConfirmDialog
        open={bulkDelete}
        title="批量删除"
        confirmLabel={`删除 ${selected.length} 个`}
        danger
        onClose={() => setBulkDelete(false)}
        onConfirm={handleBulkDelete}
      >
        确认删除选中的 {selected.length} 个账号？此操作不可撤销。
      </ConfirmDialog>

      <Dialog
        open={clearOpen}
        onOpenChange={(v) => {
          if (!v && !clearBusy) {
            setClearOpen(false)
            setClearInput('')
          }
        }}
      >
        <DialogContent className="sm:max-w-md" showCloseButton={!clearBusy}>
          <DialogHeader>
            <DialogTitle className="text-destructive">清空 {current?.label ?? ''} 号池</DialogTitle>
            <DialogDescription asChild>
              <div className="space-y-2 text-[11.5px] leading-relaxed text-muted-foreground">
                <p>
                  将删除 <strong className="text-foreground">{current?.label ?? ''}</strong> 标签下的
                  <strong className="text-foreground"> {total} </strong> 个账号，同时清理它们的
                  取件链接与定时轮询任务。此操作不可撤销，建议先导出备份。
                </p>
                <p>
                  请输入 <strong className="text-destructive">{CLEAR_PHRASE}</strong> 以确认：
                </p>
              </div>
            </DialogDescription>
          </DialogHeader>
          <div className="px-4">
            <Input
              autoFocus
              value={clearInput}
              onChange={(e) => setClearInput(e.target.value)}
              placeholder={CLEAR_PHRASE}
              disabled={clearBusy}
              onKeyDown={(e) => {
                if (e.key === 'Enter' && clearInput.trim() === CLEAR_PHRASE) void handleClearPool()
              }}
            />
          </div>
          <DialogFooter>
            <Button
              variant="outline"
              size="sm"
              disabled={clearBusy}
              onClick={() => {
                setClearOpen(false)
                setClearInput('')
              }}
            >
              取消
            </Button>
            <Button
              variant="destructive"
              size="sm"
              disabled={clearBusy || clearInput.trim() !== CLEAR_PHRASE}
              onClick={() => void handleClearPool()}
            >
              {clearBusy && <Loader2 className="size-3.5 animate-spin" />}
              {clearBusy ? '清空中…' : '确认清空'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <PasswordChangeDialog
        open={pwOpen}
        ids={selected}
        providerKey={current?.key ?? ''}
        providerLabel={current?.label ?? ''}
        tabTotal={total}
        onClose={() => setPwOpen(false)}
        onDone={() => void load({ silent: true })}
      />

      <TotpDialog account={totpFor} totp={totp} onClose={() => setTotpFor(null)} onCopy={copyValue} />

      <LinkDialog
        account={linkFor}
        busy={linkBusy}
        onClose={() => setLinkFor(null)}
        onCopy={copyValue}
        onRevoked={() => {
          setLinkFor(null)
          toast('链接已撤销', 'success')
        }}
        revoke={async (id) => {
          await api.revokeLink(id)
        }}
      />
    </div>
  )
}

/** Small labelled row used inside the mobile account cards. */
function MobileField({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex min-w-0 items-center gap-1">
      <span className="shrink-0 text-muted-foreground/70">{label}</span>
      <span className="min-w-0 truncate">{children}</span>
    </div>
  )
}

function IconAction({
  label,
  onClick,
  children,
  danger,
}: {
  label: string
  onClick: () => void
  children: React.ReactNode
  danger?: boolean
}) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          onClick={onClick}
          aria-label={label}
          className={
            danger
              ? 'rounded-md p-1 text-muted-foreground/70 transition-colors hover:bg-destructive/10 hover:text-destructive'
              : 'rounded-md p-1 text-muted-foreground/70 transition-colors hover:bg-accent hover:text-foreground'
          }
        >
          {children}
        </button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}

/** The credential a provider actually uses for authentication. */
function primarySecret(row: Account): string {
  if (row.provider === 'gmail') return row.appPassword
  if (row.provider === 'outlook' && row.hasPassword) return row.password
  if (row.provider === 'outlook' && row.hasGraphRefreshToken) return row.graphRefreshToken
  if (row.provider === 'outlook' && row.hasGraphToken) return row.graphToken
  return row.password
}

function SecretCell({ value, onCopy }: { value: string; onCopy: () => void }) {
  const masked = !value || value.startsWith('••')
  return (
    <div className="flex min-w-0 items-center gap-0.5">
      <span
        className={
          masked
            ? 'truncate text-[11px] text-muted-foreground/60'
            : 'max-w-[110px] truncate font-mono text-[10.5px]'
        }
      >
        {value || '未设置'}
      </span>
      {!masked && (
        <IconAction label="复制" onClick={onCopy}>
          <Copy className="size-2.5" />
        </IconAction>
      )}
    </div>
  )
}

function FetchStatus({ account }: { account: Account }) {
  if (!account.lastFetchAt) {
    return <span className="text-[10.5px] text-muted-foreground/70">未取件</span>
  }
  if (account.lastFetchStatus === 'error') {
    return (
      <Tooltip>
        <TooltipTrigger asChild>
          <Badge variant="destructive" className="cursor-help">
            取件失败
          </Badge>
        </TooltipTrigger>
        <TooltipContent className="max-w-[260px] text-[11px] leading-relaxed">
          {account.lastFetchError}
        </TooltipContent>
      </Tooltip>
    )
  }
  return (
    <div className="min-w-0">
      <Badge variant="success" className="mb-0.5">
        正常
      </Badge>
      {account.lastFetchSubject && (
        <p className="truncate text-[10px] text-muted-foreground">{account.lastFetchSubject}</p>
      )}
    </div>
  )
}

function ConfirmDialog({
  open,
  title,
  children,
  confirmLabel,
  danger,
  onClose,
  onConfirm,
}: {
  open: boolean
  title: string
  children: React.ReactNode
  confirmLabel: string
  danger?: boolean
  onClose: () => void
  onConfirm: () => void | Promise<void>
}) {
  const [busy, setBusy] = useState(false)
  return (
    <Dialog open={open} onOpenChange={(v) => !v && !busy && onClose()}>
      <DialogContent className="sm:max-w-sm" showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription asChild>
            <div className="text-[11.5px] leading-relaxed text-muted-foreground">{children}</div>
          </DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button variant="outline" size="sm" onClick={onClose} disabled={busy}>
            取消
          </Button>
          <Button
            size="sm"
            variant={danger ? 'destructive' : 'default'}
            disabled={busy}
            onClick={async () => {
              setBusy(true)
              try {
                await onConfirm()
              } finally {
                setBusy(false)
              }
            }}
          >
            {busy && <Loader2 className="size-3.5 animate-spin" />}
            {busy ? '处理中…' : confirmLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function TotpDialog({
  account,
  totp,
  onClose,
  onCopy,
}: {
  account: Account | null
  totp: { code: string; remaining: number } | null
  onClose: () => void
  onCopy: (value: string, label: string) => void
}) {
  return (
    <Dialog open={Boolean(account)} onOpenChange={(v) => !v && onClose()}>
      <DialogContent className="sm:max-w-xs">
        <DialogHeader>
          <DialogTitle>2FA 验证码</DialogTitle>
          <DialogDescription className="truncate">{account?.email}</DialogDescription>
        </DialogHeader>
        <div className="px-4 py-4">
          <div className="flex items-center gap-2.5">
            <AnimatePresence mode="popLayout" initial={false}>
              <motion.span
                key={totp?.code ?? 'empty'}
                initial={{ opacity: 0, y: -6 }}
                animate={{ opacity: 1, y: 0 }}
                exit={{ opacity: 0, y: 6 }}
                transition={{ duration: 0.16 }}
                className="font-mono text-[26px] leading-none font-semibold tracking-[0.12em] tabular-nums"
              >
                {totp ? `${totp.code.slice(0, 3)} ${totp.code.slice(3)}` : '—— ——'}
              </motion.span>
            </AnimatePresence>
            <Badge variant="outline">{totp ? `${totp.remaining}s` : '—'}</Badge>
            <IconAction label="复制验证码" onClick={() => totp && onCopy(totp.code, '验证码')}>
              <Copy className="size-3.5" />
            </IconAction>
          </div>
          <p className="mt-3 text-[10.5px] leading-relaxed text-muted-foreground">
            基于 TOTP (SHA1 / 30 秒 / 6 位) 实时计算，每 5 秒自动刷新。
          </p>
        </div>
        <DialogFooter>
          <Button variant="outline" size="sm" onClick={onClose}>
            关闭
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** Batch 备注 dialog: labels a selection, or every account of the active tab. */
function NoteDialog({
  open,
  scope,
  selectedCount,
  provider,
  tabTotal,
  selectedIds,
  onClose,
  onDone,
}: {
  open: boolean
  scope: 'selected' | 'tab'
  selectedCount: number
  provider: Provider | null
  tabTotal: number
  selectedIds: number[]
  onClose: () => void
  onDone: () => void
}) {
  const { toast } = useToast()
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    if (open) {
      setNote('')
      setError('')
    }
  }, [open])

  const target = scope === 'selected' ? selectedCount : tabTotal
  const targetLabel =
    scope === 'selected'
      ? `已选中的 ${selectedCount} 个账号`
      : `${provider?.label ?? ''} 标签下的全部 ${tabTotal} 个账号`

  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const res = await api.bulkNotes(
        scope === 'selected'
          ? { ids: selectedIds, note }
          : { provider: provider?.key ?? '', note },
      )
      toast(
        note.trim()
          ? `已为 ${res.updated} 个账号设置备注`
          : `已清空 ${res.updated} 个账号的备注`,
        'success',
      )
      onDone()
      onClose()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '设置备注失败')
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open={open} onOpenChange={(v) => !v && !busy && onClose()}>
      <DialogContent className="sm:max-w-md" showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>批量备注</DialogTitle>
          <DialogDescription>
            将为{targetLabel}写入同一条备注，留空则清空备注。
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-2 px-4 py-3">
          <Label htmlFor="bulk-note" className="text-[11px] text-muted-foreground">
            备注内容
          </Label>
          <Input
            id="bulk-note"
            autoFocus
            value={note}
            onChange={(e) => setNote(e.target.value)}
            disabled={busy}
            maxLength={500}
            placeholder="例如：2026-01 批次 / 客户A / 已充值"
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !busy) void submit()
            }}
          />
          <p className="text-[10px] text-muted-foreground/85">
            会覆盖这些账号原有的备注；{note.length}/500
          </p>
          {error && (
            <div className="rounded-md bg-destructive/8 px-2.5 py-1.5 text-[11.5px] text-destructive">
              {error}
            </div>
          )}
        </div>

        <DialogFooter>
          <Button variant="outline" size="sm" onClick={onClose} disabled={busy}>
            取消
          </Button>
          <Button size="sm" onClick={() => void submit()} disabled={busy || target === 0}>
            {busy && <Loader2 className="size-3.5 animate-spin" />}
            {busy ? '写入中…' : `应用到 ${target} 个账号`}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function ImportDialog({
  open,
  provider,
  onClose,
  onDone,
}: {
  open: boolean
  provider: Provider | null
  onClose: () => void
  onDone: () => void
}) {
  const { toast } = useToast()
  const [content, setContent] = useState('')
  const [overwrite, setOverwrite] = useState(false)
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<ImportResult | null>(null)
  const [error, setError] = useState('')
  const [autoDetect, setAutoDetect] = useState(false)
  const [note, setNote] = useState('')
  const fileRef = useRef<HTMLInputElement>(null)

  const isGmail = (provider?.key ?? 'gmail') === 'gmail'
  /** Empty when auto-detecting: the backend then infers the provider. */
  const forcedProvider = autoDetect ? '' : (provider?.key ?? '')

  useEffect(() => {
    if (open) {
      setContent('')
      setResult(null)
      setError('')
      setOverwrite(false)
      setAutoDetect(false)
      setNote('')
    }
  }, [open])

  const lineCount = useMemo(
    () => content.split('\n').filter((l) => l.trim() && !l.trim().startsWith('#')).length,
    [content],
  )

  const pickFile = async (file?: File) => {
    if (!file) return
    if (file.size > 8 * 1024 * 1024) {
      toast('文件过大（上限 8MB）', 'error')
      return
    }
    setContent(await file.text())
  }

  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      const res = await api.importAccounts(
        content,
        overwrite,
        forcedProvider || undefined,
        note.trim() || undefined,
      )
      setResult(res)
      toast(
        `导入完成：新增 ${res.created}，更新 ${res.updated}，跳过 ${res.skipped}，失败 ${res.failed}`,
        res.failed ? 'warning' : 'success',
      )
      onDone()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '导入失败')
    } finally {
      setBusy(false)
    }
  }

  const failures = result?.rows.filter((r) => r.status === 'failed') ?? []

  return (
    <Dialog open={open} onOpenChange={(v) => !v && !busy && onClose()}>
      <DialogContent className="sm:max-w-xl" showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>导入 {autoDetect ? '账号' : (provider?.label ?? '账号')}</DialogTitle>
          <DialogDescription>
            每行一个账号，支持粘贴或选择文件
            {provider && !autoDetect ? ` · 仅导入到 ${provider.label} 标签` : ' · 按邮箱域名自动归类'}
          </DialogDescription>
        </DialogHeader>

        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3">
          <div className="rounded-lg border border-border bg-muted/40 px-3 py-2 text-[10.5px] leading-relaxed text-muted-foreground">
            每行格式：
            <code className="rounded bg-background px-1 py-px font-mono">
              {isGmail && !autoDetect
                ? '邮箱----密码----2FA密钥----应用专用密码'
                : autoDetect
                  ? '邮箱----密码 或 邮箱----密码----2FA密钥----应用密码（Outlook：邮箱----密码----ClientID----RefreshToken）'
                  : provider?.key === 'outlook'
                    ? '邮箱----密码----ClientID----RefreshToken'
                    : '邮箱----密码'}
            </code>
            <br />
            {autoDetect
              ? '按域名自动识别 Gmail / Outlook / GMX / mail.com / WEB.DE，无法识别时归入 Gmail。'
              : isGmail
                ? 'Gmail 使用应用专用密码取件；2FA 列可留空。'
                : `${provider?.label} 使用账号密码取件，后台自动连接 ${provider?.host}。`}
            <br />
            分隔符支持 ---- / --- / -- 以及 Tab、竖线、逗号；空行与 # 开头的行会被忽略。
          </div>

          <div className="flex flex-wrap items-center gap-2.5">
            <Button variant="outline" size="xs" onClick={() => fileRef.current?.click()}>
              <Upload className="size-3" />
              选择文件
            </Button>
            <input
              ref={fileRef}
              type="file"
              accept=".txt,.csv,text/plain"
              hidden
              onChange={(e) => {
                void pickFile(e.target.files?.[0])
                e.target.value = ''
              }}
            />
            <div className="flex items-center gap-1.5">
              <Switch id="overwrite" checked={overwrite} onCheckedChange={setOverwrite} />
              <Label htmlFor="overwrite" className="text-[11px] font-normal text-muted-foreground">
                覆盖已存在账号
              </Label>
            </div>
            <div className="flex items-center gap-1.5">
              <Switch id="autodetect" checked={autoDetect} onCheckedChange={setAutoDetect} />
              <Label htmlFor="autodetect" className="text-[11px] font-normal text-muted-foreground">
                自动识别服务商
              </Label>
            </div>
            <div className="flex-1" />
            <span className="text-[10.5px] text-muted-foreground">待导入 {lineCount} 行</span>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <Label htmlFor="import-note" className="shrink-0 text-[11px] text-muted-foreground">
              统一备注
            </Label>
            <Input
              id="import-note"
              value={note}
              onChange={(e) => setNote(e.target.value)}
              disabled={busy}
              maxLength={500}
              placeholder="可选，本次导入的账号都会写入这条备注"
              className="h-7 min-w-[200px] flex-1 text-[11.5px]"
            />
          </div>

          <Textarea
            value={content}
            onChange={(e) => setContent(e.target.value)}
            rows={9}
            placeholder={
              isGmail && !autoDetect
                ? 'user@gmail.com----accountpass----JBSWY3DPEHPK3PXP----abcdefghijklmnop\nuser2@gmail.com----pass2--------abcdefghijklmnop'
                : autoDetect
                  ? 'someone@gmx.net----accountpass\nsomeone@mail.com----accountpass\nalice@gmail.com----pw----SECRET----apppass'
                  : 'someone@gmx.net----accountpass\nsomeone@gmx.us----accountpass'
            }
            className="max-h-64 min-h-36 font-mono text-[11px]"
          />

          {error && (
            <div className="rounded-md bg-destructive/8 px-2.5 py-1.5 text-[11.5px] text-destructive">
              {error}
            </div>
          )}

          {result && (
            <div className="overflow-hidden rounded-lg border border-border">
              <div className="flex flex-wrap gap-4 px-3 py-2">
                <Stat label="新增" value={result.created} tone="text-emerald-600 dark:text-emerald-400" />
                <Stat label="更新" value={result.updated} tone="text-primary" />
                <Stat label="跳过" value={result.skipped} tone="text-amber-600 dark:text-amber-400" />
                <Stat label="失败" value={result.failed} tone="text-destructive" />
              </div>
              {failures.length > 0 && (
                <>
                  <Separator />
                  <div className="max-h-36 overflow-auto">
                    {failures.map((f, i) => (
                      <div key={`${f.email}-${i}`} className="border-b border-border px-3 py-1.5 last:border-0">
                        <p className="font-mono text-[11px]">{f.email}</p>
                        <p className="text-[10px] text-destructive">{f.message}</p>
                      </div>
                    ))}
                  </div>
                </>
              )}
            </div>
          )}
        </div>

        <DialogFooter>
          <Button variant="outline" size="sm" onClick={onClose} disabled={busy}>
            {result ? '关闭' : '取消'}
          </Button>
          <Button size="sm" onClick={submit} disabled={busy || lineCount === 0}>
            {busy && <Loader2 className="size-3.5 animate-spin" />}
            {busy ? '导入中…' : '开始导入'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

/** Shows a single account's public fetch link with copy / open / revoke. */
function LinkDialog({
  account,
  busy,
  onClose,
  onCopy,
  onRevoked,
  revoke,
}: {
  account: (Account & { shareUrl?: string }) | null
  busy: boolean
  onClose: () => void
  onCopy: (value: string, label: string) => void
  onRevoked: () => void
  revoke: (id: number) => Promise<void>
}) {
  const [confirmRevoke, setConfirmRevoke] = useState(false)
  const [revoking, setRevoking] = useState(false)
  const url = account?.shareUrl ?? ''

  useEffect(() => {
    if (!account) {
      setConfirmRevoke(false)
      setRevoking(false)
    }
  }, [account])

  return (
    <Dialog open={Boolean(account)} onOpenChange={(v) => !v && !revoking && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>取件链接</DialogTitle>
          <DialogDescription className="truncate">{account?.email}</DialogDescription>
        </DialogHeader>

        <div className="space-y-3 px-4 py-3">
          <p className="text-[11px] leading-relaxed text-muted-foreground">
            任何人持有该链接即可在无需登录的情况下查看此账号的最新 10 封邮件（含垃圾箱）。请谨慎分享。
          </p>

          <div className="rounded-lg border border-border bg-muted/40 p-2">
            <p className="mb-1.5 text-[10px] font-semibold tracking-wider text-muted-foreground uppercase">
              链接
            </p>
            {busy ? (
              <div className="flex items-center gap-2 py-1 text-[11.5px] text-muted-foreground">
                <Loader2 className="size-3.5 animate-spin" />
                正在生成…
              </div>
            ) : (
              <p className="font-mono text-[10.5px] leading-relaxed break-all select-all">{url}</p>
            )}
          </div>

          <div className="flex flex-wrap gap-2">
            <Button
              variant="outline"
              size="xs"
              disabled={!url}
              onClick={() => onCopy(url, '取件链接')}
            >
              <Copy className="size-3" />
              复制链接
            </Button>
            <Button variant="outline" size="xs" disabled={!url} asChild>
              <a href={url || '#'} target="_blank" rel="noopener noreferrer">
                <ExternalLink className="size-3" />
                打开
              </a>
            </Button>
            {confirmRevoke ? (
              <Button
                size="xs"
                variant="destructive"
                disabled={revoking}
                onClick={async () => {
                  if (!account) return
                  setRevoking(true)
                  try {
                    await revoke(account.id)
                    onRevoked()
                  } finally {
                    setRevoking(false)
                  }
                }}
              >
                {revoking ? <Loader2 className="size-3 animate-spin" /> : <Trash2 className="size-3" />}
                确认撤销
              </Button>
            ) : (
              <Button size="xs" variant="ghost" onClick={() => setConfirmRevoke(true)}>
                撤销链接
              </Button>
            )}
          </div>

          <p className="text-[10px] leading-relaxed text-muted-foreground/80">
            撤销后旧链接立即失效，再次点击链接图标会生成新的链接。
          </p>
        </div>

        <DialogFooter>
          <Button variant="outline" size="sm" onClick={onClose} disabled={revoking}>
            关闭
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function Stat({ label, value, tone }: { label: string; value: number; tone: string }) {
  return (
    <div className="flex items-baseline gap-1">
      <span className="text-[10.5px] text-muted-foreground">{label}</span>
      <span className={`text-[12.5px] font-semibold ${tone}`}>{value}</span>
    </div>
  )
}

/** Toggle used inside the account form. */
export function SecretToggle({ shown, onToggle }: { shown: boolean; onToggle: () => void }) {
  return (
    <button
      type="button"
      onClick={onToggle}
      className="rounded p-1 text-muted-foreground/70 transition-colors hover:text-foreground"
      aria-label={shown ? '隐藏' : '显示'}
    >
      {shown ? <EyeOff className="size-3.5" /> : <Eye className="size-3.5" />}
    </button>
  )
}

/** Small check mark used to confirm a successful copy. */
export function CopyCheck() {
  return <Check className="size-3" />
}
