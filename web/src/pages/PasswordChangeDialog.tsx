import { useEffect, useMemo, useRef, useState } from 'react'
import { KeyRound, Loader2, Play, Square, TriangleAlert } from 'lucide-react'
import { api, ApiError, type PasswordChangeJob, type PasswordChangeItem } from '../api'
import { useToast } from '../components/ToastProvider'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Badge } from '@/components/ui/badge'
import { Textarea } from '@/components/ui/textarea'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'

const STATUS_LABEL: Record<PasswordChangeItem['status'], string> = {
  queued: '排队中',
  running: '改密中',
  ok: '成功',
  pending: '待确认',
  failed: '失败',
}

const STATUS_TONE: Record<PasswordChangeItem['status'], 'muted' | 'default' | 'success' | 'warning' | 'destructive'> = {
  queued: 'muted',
  running: 'default',
  ok: 'success',
  pending: 'warning',
  failed: 'destructive',
}

interface PasswordChangeDialogProps {
  open: boolean
  /** Selected account ids; empty = the whole current provider tab. */
  ids: number[]
  providerKey: string
  providerLabel: string
  tabTotal: number
  onClose: () => void
  /** Called once when a job finishes, so the list can reload. */
  onDone: () => void
}

/** Batch password change for GMX / mail.com accounts (web account centre). */
export function PasswordChangeDialog({
  open,
  ids,
  providerKey,
  providerLabel,
  tabTotal,
  onClose,
  onDone,
}: PasswordChangeDialogProps) {
  const { toast } = useToast()
  const [suffix, setSuffix] = useState('!Aa9')
  const [threads, setThreads] = useState('1')
  const [delay, setDelay] = useState('5')
  const [timeout, setTimeoutSecs] = useState('40')
  const [retries, setRetries] = useState('2')
  const [proxies, setProxies] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [job, setJob] = useState<PasswordChangeJob | null>(null)
  const [canceling, setCanceling] = useState(false)
  const timer = useRef<number | null>(null)
  const finishedRef = useRef(false)

  const targetCount = ids.length > 0 ? ids.length : tabTotal
  const targetLabel = ids.length > 0 ? `已选 ${ids.length} 个账号` : `${providerLabel} 标签下全部 ${tabTotal} 个账号`

  // Reset when the dialog opens.
  useEffect(() => {
    if (!open) return
    setError('')
    setJob(null)
    setCanceling(false)
    finishedRef.current = false
    setBusy(false)
  }, [open])

  // Stop polling when the dialog closes or unmounts.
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

  const poll = (id: string) => {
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
          onDone()
        }
      } catch (err) {
        setError(err instanceof ApiError ? err.message : '查询任务状态失败')
      }
    }, 1500)
  }

  const start = async () => {
    setError('')
    const payload = {
      ids: ids.length ? ids : undefined,
      provider: ids.length ? undefined : providerKey,
      suffix: suffix.trim() || '!Aa9',
      threads: Number(threads) || 1,
      delaySeconds: Number(delay) || 5,
      timeoutSeconds: Number(timeout) || 40,
      retries: Number(retries) || 0,
      proxies: proxyLines,
    }
    setBusy(true)
    try {
      const res = await api.startPasswordChange(payload)
      const first = await api.passwordChangeJob(res.id)
      setJob(first)
      if (first.state === 'running') poll(res.id)
      else {
        finishedRef.current = true
        onDone()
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

  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!v && !busy) onClose()
      }}
    >
      <DialogContent className="sm:max-w-2xl" showCloseButton={!running && !busy}>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-1.5">
            <KeyRound className="size-3.5" />
            批量改密 · {providerLabel}
          </DialogTitle>
          <DialogDescription>
            通过 {providerLabel} 网页账号中心逐个登录并修改密码（新密码 = 原密码 + 后缀），改完立即用新密码回验。
            范围：{targetLabel}。
          </DialogDescription>
        </DialogHeader>

        {!job && (
          <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3">
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
              <div className="space-y-1">
                <Label htmlFor="pw-suffix" className="text-[11px] text-muted-foreground">
                  新密码后缀
                </Label>
                <Input
                  id="pw-suffix"
                  value={suffix}
                  onChange={(e) => setSuffix(e.target.value)}
                  disabled={busy}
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
                  disabled={busy}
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
                  disabled={busy}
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
                  disabled={busy}
                  className="font-mono text-[11.5px]"
                />
              </div>
            </div>

            <p className="text-[10px] leading-relaxed text-muted-foreground/85">
              每个账号约 4 次请求（登录 → 改密页 → 提交 → 新密码回验），间隔越大越不容易触发风控；
              改密成功后会把数据库里的密码更新为新密码。原密码错误的账号不会重试。
            </p>

            <div className="space-y-1">
              <Label htmlFor="pw-proxies" className="text-[11px] text-muted-foreground">
                代理列表（可选，每行一个，按账号顺序轮询）
              </Label>
              <Textarea
                id="pw-proxies"
                value={proxies}
                onChange={(e) => setProxies(e.target.value)}
                disabled={busy}
                rows={3}
                placeholder={'socks5://user:pass@1.2.3.4:1080\nhttp://user:pass@5.6.7.8:8080'}
                className="font-mono text-[11px]"
              />
              <p className="text-[10px] text-muted-foreground/85">
                支持 host:port、user:pass@host:port、host:port:user:pass、socks5://…；留空直连。
                {proxyLines.length > 0 ? ` 当前 ${proxyLines.length} 个代理。` : ''}
              </p>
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
                value={timeout}
                onChange={(e) => setTimeoutSecs(e.target.value)}
                disabled={busy}
                className="w-[120px] font-mono text-[11.5px]"
              />
            </div>

            {error && (
              <div className="flex items-start gap-1.5 rounded-md bg-destructive/8 px-2.5 py-1.5 text-[11.5px] text-destructive">
                <TriangleAlert className="mt-px size-3 shrink-0" />
                {error}
              </div>
            )}
          </div>
        )}

        {job && (
          <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3">
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant={job.state === 'done' ? 'success' : job.state === 'canceled' ? 'warning' : 'default'}>
                {job.state === 'done' ? '已完成' : job.state === 'canceled' ? '已取消' : '进行中'}
              </Badge>
              <span className="text-[11.5px] tabular-nums text-muted-foreground">
                {job.done} / {job.total} · 成功 {job.ok} · 待确认 {job.pending} · 失败 {job.failed}
              </span>
            </div>

            <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
              <div
                className="h-full rounded-full bg-primary transition-all"
                style={{ width: `${percent}%` }}
              />
            </div>

            <div className="max-h-[320px] overflow-y-auto rounded-lg border border-border">
              <table className="w-full text-[11px]">
                <thead className="sticky top-0 bg-muted/60 text-muted-foreground">
                  <tr>
                    <th className="px-2 py-1.5 text-left font-medium">账号</th>
                    <th className="w-[68px] px-2 py-1.5 text-left font-medium">状态</th>
                    <th className="px-2 py-1.5 text-left font-medium">说明</th>
                  </tr>
                </thead>
                <tbody>
                  {job.items.map((it) => (
                    <tr key={it.accountId} className="border-t border-border/60">
                      <td className="max-w-[220px] truncate px-2 py-1 font-mono text-[10.5px]">{it.email}</td>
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

            {error && (
              <div className="rounded-md bg-destructive/8 px-2.5 py-1.5 text-[11.5px] text-destructive">
                {error}
              </div>
            )}
          </div>
        )}

        <DialogFooter>
          {running ? (
            <Button variant="outline" size="sm" onClick={() => void cancel()} disabled={canceling}>
              {canceling ? <Loader2 className="size-3.5 animate-spin" /> : <Square className="size-3" />}
              取消任务
            </Button>
          ) : (
            <Button variant="outline" size="sm" onClick={onClose} disabled={busy}>
              {job ? '关闭' : '取消'}
            </Button>
          )}
          {!job && (
            <Button size="sm" onClick={() => void start()} disabled={busy || targetCount === 0}>
              {busy ? <Loader2 className="size-3.5 animate-spin" /> : <Play className="size-3.5" />}
              {busy ? '启动中…' : `开始改密（${targetCount} 个）`}
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
