import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  KeyRound,
  Loader2,
  Play,
  RefreshCw,
  Square,
  TriangleAlert,
  Users,
} from 'lucide-react'
import {
  api,
  ApiError,
  type Account,
  type PasswordChangeJob,
  type PasswordChangeItem,
  type Provider,
} from '../api'
import { useToast } from '../components/ToastProvider'
import { PageHeader, EmptyState } from '../components/PageHeader'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import Loader from '@/components/kokonutui/loader'

const STATUS_LABEL: Record<PasswordChangeItem['status'], string> = {
  queued: '排队中',
  running: '改密中',
  ok: '成功',
  pending: '待确认',
  failed: '失败',
}

const STATUS_TONE: Record<
  PasswordChangeItem['status'],
  'muted' | 'default' | 'success' | 'warning' | 'destructive'
> = {
  queued: 'muted',
  running: 'default',
  ok: 'success',
  pending: 'warning',
  failed: 'destructive',
}

const PROVIDER_LABEL: Record<string, string> = { gmx: 'GMX', mailcom: 'Mail.com' }

/** Batch password change for GMX / mail.com over their web account centre. */
export function PasswordPage() {
  const { toast } = useToast()
  const [providers, setProviders] = useState<Provider[]>([])
  const [providerKey, setProviderKey] = useState('gmx')
  const [accounts, setAccounts] = useState<Account[]>([])
  const [selected, setSelected] = useState<number[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  const [suffix, setSuffix] = useState('!Aa9')
  const [threads, setThreads] = useState('1')
  const [delay, setDelay] = useState('5')
  const [timeoutSecs, setTimeoutSecs] = useState('40')
  const [retries, setRetries] = useState('2')
  const [proxies, setProxies] = useState('')

  const [busy, setBusy] = useState(false)
  const [job, setJob] = useState<PasswordChangeJob | null>(null)
  const [canceling, setCanceling] = useState(false)
  const timer = useRef<number | null>(null)
  const finishedRef = useRef(false)

  const loadProviders = useCallback(async () => {
    try {
      const res = await api.providers()
      setProviders((res.items ?? []).filter((p) => p.key === 'gmx' || p.key === 'mailcom'))
    } catch {
      setProviders([])
    }
  }, [])

  /** Load every account of the current provider (all pages). */
  const loadAccounts = useCallback(async () => {
    setLoading(true)
    setError('')
    try {
      const out: Account[] = []
      for (let page = 1; page <= 20; page++) {
        const res = await api.listAccounts(page, 200, '', providerKey)
        out.push(...(res.items ?? []))
        if (out.length >= res.total || (res.items ?? []).length === 0) break
      }
      setAccounts(out)
      setSelected((prev) => prev.filter((id) => out.some((a) => a.id === id)))
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '加载账号失败')
    } finally {
      setLoading(false)
    }
  }, [providerKey])

  useEffect(() => {
    void loadProviders()
  }, [loadProviders])

  // Restore the latest job on mount: jobs run in a server goroutine, so after
  // a tab switch or a page reload the progress is still there.
  useEffect(() => {
    let alive = true
    void (async () => {
      try {
        const res = await api.passwordChangeJobs()
        if (!alive) return
        const list = res.items ?? []
        // A running job always wins. A finished one is only restored when it
        // ended recently (within 30 minutes) so the page does not show stale
        // results from days ago.
        const recent = list.filter(
          (j) => j.state === 'running' || (j.finishedAt && Date.now() / 1000 - j.finishedAt < 1800),
        )
        const pick = recent.find((j) => j.state === 'running') ?? recent[0]
        if (!pick) return
        const detail = await api.passwordChangeJob(pick.id)
        if (!alive) return
        setJob(detail)
        if (detail.state === 'running') {
          finishedRef.current = false
          poll(detail.id)
        } else {
          // Already finished while away: show the result without re-toasting.
          finishedRef.current = true
        }
      } catch {
        // No job history yet: nothing to restore.
      }
    })()
    return () => {
      alive = false
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useEffect(() => {
    setSelected([])
    void loadAccounts()
  }, [loadAccounts])

  useEffect(
    () => () => {
      if (timer.current) window.clearTimeout(timer.current)
    },
    [],
  )

  const proxyLines = useMemo(
    () =>
      proxies
        .split('\n')
        .map((l) => l.trim())
        .filter((l) => l && !l.startsWith('#')),
    [proxies],
  )

  const hasSID = useMemo(() => proxyLines.some((l) => /sid-[A-Za-z0-9]+/.test(l)), [proxyLines])

  const allSelected = accounts.length > 0 && accounts.every((a) => selected.includes(a.id))
  const toggleAll = () => setSelected(allSelected ? [] : accounts.map((a) => a.id))
  const toggleOne = (id: number) =>
    setSelected((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))

  const poll = (id: string) => {
    if (timer.current) window.clearTimeout(timer.current)
    timer.current = window.setTimeout(async () => {
      try {
        const next = await api.passwordChangeJob(id)
        setJob(next)
        if (next.state === 'running') {
          poll(id)
        } else if (!finishedRef.current) {
          finishedRef.current = true
          toast(
            next.state === 'canceled'
              ? `改密已取消：成功 ${next.ok} · 待确认 ${next.pending} · 失败 ${next.failed}`
              : `改密完成：成功 ${next.ok} · 待确认 ${next.pending} · 失败 ${next.failed}`,
            next.failed > 0 ? 'warning' : 'success',
          )
          // New passwords are stored server-side; reload the account list.
          void loadAccounts()
        }
      } catch (err) {
        setError(err instanceof ApiError ? err.message : '查询任务状态失败')
      }
    }, 1500)
  }

  const start = async () => {
    setError('')
    finishedRef.current = false
    if (timer.current) window.clearTimeout(timer.current)
    setBusy(true)
    try {
      const res = await api.startPasswordChange({
        ids: selected.length ? selected : undefined,
        provider: selected.length ? undefined : providerKey,
        suffix: suffix.trim() || '!Aa9',
        threads: Number(threads) || 1,
        delaySeconds: Number(delay) || 5,
        timeoutSeconds: Number(timeoutSecs) || 40,
        retries: Number(retries) || 0,
        proxies: proxyLines,
      })
      const first = await api.passwordChangeJob(res.id)
      setJob(first)
      if (first.state === 'running') poll(res.id)
      else {
        finishedRef.current = true
        void loadAccounts()
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '启动改密失败')
    } finally {
      setBusy(false)
    }
  }

  const cancel = async () => {
    if (!job) return
    setCanceling(true)
    try {
      await api.cancelPasswordChange(job.id)
      toast('已请求取消，正在等待当前账号结束', 'info')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '取消失败')
    } finally {
      setCanceling(false)
    }
  }

  const running = job?.state === 'running'
  const percent = job && job.total > 0 ? Math.round((job.done / job.total) * 100) : 0
  const target = selected.length || accounts.length
  const label = PROVIDER_LABEL[providerKey] ?? providerKey

  return (
    <div className="space-y-3">
      <PageHeader
        title="批量改密"
        subtitle={`通过 ${label} 网页账号中心逐个登录并修改密码（新密码 = 原密码 + 后缀），改完立即用新密码回验`}
        meta={
          <>
            <Badge variant="muted">{accounts.length} 个账号</Badge>
            {selected.length > 0 && <Badge variant="default">已选 {selected.length}</Badge>}
            {hasSID && <Badge variant="success">sid 自动轮换</Badge>}
          </>
        }
        actions={
          <>
            <Button variant="outline" size="sm" onClick={() => void loadAccounts()} disabled={loading}>
              <RefreshCw className={loading ? 'size-3 animate-spin' : 'size-3'} />
              刷新
            </Button>
          </>
        }
      />

      <div className="flex flex-wrap items-center gap-2">
        <Tabs value={providerKey} onValueChange={setProviderKey}>
          <TabsList>
            {(providers.length
              ? providers
              : [
                  { key: 'gmx', label: 'GMX', count: 0 } as Provider,
                  { key: 'mailcom', label: 'Mail.com', count: 0 } as Provider,
                ]
            ).map((p) => (
              <TabsTrigger key={p.key} value={p.key}>
                {p.label}
                <span className="ml-1 rounded bg-background/70 px-1 text-[9.5px] tabular-nums text-muted-foreground">
                  {p.count ?? 0}
                </span>
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
        <span className="text-[11px] text-muted-foreground">
          仅支持 GMX 与 Mail.com；未勾选时改当前标签全部账号
        </span>
      </div>

      {error && (
        <div className="flex items-start gap-1.5 rounded-lg border border-destructive/30 bg-destructive/8 px-3 py-2 text-[11.5px] text-destructive">
          <TriangleAlert className="mt-px size-3 shrink-0" />
          {error}
        </div>
      )}

      <div className="grid grid-cols-1 gap-3 xl:grid-cols-[minmax(0,1fr)_360px]">
        {/* Account picker */}
        <div className="overflow-hidden rounded-xl border border-border bg-card shadow-xs">
          <div className="flex flex-wrap items-center gap-2 border-b border-border px-3 py-2">
            <span className="text-[11px] text-muted-foreground">
              已选 {selected.length} / {accounts.length}
            </span>
            <div className="flex-1" />
            <Button variant="outline" size="xs" onClick={toggleAll} disabled={accounts.length === 0}>
              {allSelected ? '取消全选' : '全选'}
            </Button>
          </div>
          {loading && accounts.length === 0 ? (
            <div className="grid place-items-center py-14">
              <Loader title="正在加载账号…" size="sm" />
            </div>
          ) : accounts.length === 0 ? (
            <EmptyState
              icon={<Users className="size-6" />}
              title={`${label} 标签下暂无账号`}
              hint="请先在「账号管理」里导入对应服务商的账号"
            />
          ) : (
            <div className="max-h-[460px] overflow-auto">
              <Table>
                <TableHeader>
                  <TableRow>
                    <TableHead className="w-[36px]" />
                    <TableHead>邮箱</TableHead>
                    <TableHead className="w-[110px]">状态</TableHead>
                    <TableHead className="w-[130px]">上次改密</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {accounts.map((a) => (
                    <TableRow key={a.id} data-state={selected.includes(a.id) ? 'selected' : undefined}>
                      <TableCell>
                        <Checkbox
                          checked={selected.includes(a.id)}
                          onCheckedChange={() => toggleOne(a.id)}
                          aria-label={`选择 ${a.email}`}
                        />
                      </TableCell>
                      <TableCell className="max-w-[280px] truncate font-mono text-[11.5px]">
                        {a.email}
                      </TableCell>
                      <TableCell>
                        {a.hasPassword ? (
                          <Badge variant="success">有密码</Badge>
                        ) : (
                          <Badge variant="destructive">无密码</Badge>
                        )}
                      </TableCell>
                      <TableCell className="text-[10.5px] text-muted-foreground">
                        {a.lastFetchAt ? a.lastFetchStatus || '—' : '—'}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            </div>
          )}
        </div>

        {/* Settings + job */}
        <div className="space-y-3">
          <div className="space-y-3 rounded-xl border border-border bg-card p-3 shadow-xs">
            <div className="grid grid-cols-2 gap-3">
              <div className="space-y-1">
                <Label htmlFor="pw-suffix" className="text-[11px] text-muted-foreground">
                  新密码后缀
                </Label>
                <Input
                  id="pw-suffix"
                  value={suffix}
                  onChange={(e) => setSuffix(e.target.value)}
                  disabled={busy || running}
                  className="font-mono text-[11.5px]"
                  placeholder="!Aa9"
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="pw-threads" className="text-[11px] text-muted-foreground">
                  并发数 (1-8)
                </Label>
                <Input
                  id="pw-threads"
                  type="number"
                  min={1}
                  max={8}
                  value={threads}
                  onChange={(e) => setThreads(e.target.value)}
                  disabled={busy || running}
                  className="font-mono text-[11.5px]"
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="pw-delay" className="text-[11px] text-muted-foreground">
                  请求间隔（秒）
                </Label>
                <Input
                  id="pw-delay"
                  type="number"
                  min={0}
                  step={0.5}
                  value={delay}
                  onChange={(e) => setDelay(e.target.value)}
                  disabled={busy || running}
                  className="font-mono text-[11.5px]"
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="pw-retries" className="text-[11px] text-muted-foreground">
                  失败重试
                </Label>
                <Input
                  id="pw-retries"
                  type="number"
                  min={0}
                  max={5}
                  value={retries}
                  onChange={(e) => setRetries(e.target.value)}
                  disabled={busy || running}
                  className="font-mono text-[11.5px]"
                />
              </div>
              <div className="space-y-1">
                <Label htmlFor="pw-timeout" className="text-[11px] text-muted-foreground">
                  单请求超时（秒）
                </Label>
                <Input
                  id="pw-timeout"
                  type="number"
                  min={5}
                  max={300}
                  value={timeoutSecs}
                  onChange={(e) => setTimeoutSecs(e.target.value)}
                  disabled={busy || running}
                  className="font-mono text-[11.5px]"
                />
              </div>
            </div>

            <div className="space-y-1">
              <Label htmlFor="pw-proxies" className="text-[11px] text-muted-foreground">
                代理列表（可选，每行一个）
              </Label>
              <Textarea
                id="pw-proxies"
                value={proxies}
                onChange={(e) => setProxies(e.target.value)}
                disabled={busy || running}
                rows={3}
                placeholder={'socks5://-region-HK-sid-MWqZCv4V-t-5:@host:3000\nhttp://user:pass@1.2.3.4:8080'}
                className="font-mono text-[10.5px]"
              />
              <p className="text-[10px] leading-relaxed text-muted-foreground/85">
                含 <code className="font-mono">sid-xxx</code> 的动态住宅代理：每个账号 / 每次重试自动换新 sid
                （同一条代理即可轮换 IP）。否则按账号顺序轮询。留空直连。
              </p>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              {running ? (
                <Button variant="outline" size="sm" onClick={() => void cancel()} disabled={canceling}>
                  {canceling ? <Loader2 className="size-3.5 animate-spin" /> : <Square className="size-3" />}
                  取消任务
                </Button>
              ) : (
                <Button size="sm" onClick={() => void start()} disabled={busy || target === 0}>
                  {busy ? <Loader2 className="size-3.5 animate-spin" /> : <Play className="size-3.5" />}
                  {busy ? '启动中…' : `开始改密（${target} 个）`}
                </Button>
              )}
              <span className="text-[10.5px] text-muted-foreground">
                {selected.length ? `范围：已选 ${selected.length} 个账号` : `范围：${label} 全部 ${accounts.length} 个账号`}
              </span>
            </div>
          </div>

          {job && (
            <div className="space-y-2 rounded-xl border border-border bg-card p-3 shadow-xs">
              <div className="flex flex-wrap items-center gap-2">
                <Badge
                  variant={job.state === 'done' ? 'success' : job.state === 'canceled' ? 'warning' : 'default'}
                >
                  {job.state === 'done' ? '已完成' : job.state === 'canceled' ? '已取消' : '进行中'}
                </Badge>
                <span className="text-[11px] tabular-nums text-muted-foreground">
                  {job.done} / {job.total} · 成功 {job.ok} · 待确认 {job.pending} · 失败 {job.failed}
                </span>
                <div className="flex-1" />
                {!running && (
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    onClick={() => setJob(null)}
                    aria-label="关闭任务面板"
                  >
                    ×
                  </Button>
                )}
              </div>
              <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                <div className="h-full rounded-full bg-primary transition-all" style={{ width: `${percent}%` }} />
              </div>
              <div className="max-h-[260px] overflow-auto rounded-lg border border-border">
                <table className="w-full text-[11px]">
                  <thead className="sticky top-0 bg-muted/60 text-muted-foreground">
                    <tr>
                      <th className="px-2 py-1.5 text-left font-medium">账号</th>
                      <th className="w-[64px] px-2 py-1.5 text-left font-medium">状态</th>
                      <th className="px-2 py-1.5 text-left font-medium">说明</th>
                    </tr>
                  </thead>
                  <tbody>
                    {job.items.map((it) => (
                      <tr key={it.accountId} className="border-t border-border/60">
                        <td className="max-w-[150px] truncate px-2 py-1 font-mono text-[10px]">{it.email}</td>
                        <td className="px-2 py-1">
                          <Badge variant={STATUS_TONE[it.status]} className="text-[9.5px]">
                            {it.status === 'running' && <Loader2 className="size-2.5 animate-spin" />}
                            {STATUS_LABEL[it.status]}
                          </Badge>
                        </td>
                        <td className="px-2 py-1 text-muted-foreground">
                          {it.message || (it.status === 'queued' ? '等待中' : '')}
                          {it.detail ? <span className="ml-1 opacity-60">({it.detail})</span> : null}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              <p className="text-[10px] text-muted-foreground/85">
                <KeyRound className="mr-1 inline size-2.5" />
                成功或「待确认」的账号，数据库密码会更新为新密码。
              </p>
            </div>
          )}
        </div>
      </div>
    </div>
  )
}
