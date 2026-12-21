import { useEffect, useMemo, useState } from 'react'
import { Copy, Eye, EyeOff, KeyRound, Loader2, ShieldCheck } from 'lucide-react'
import { api, ApiError, type Account, type AccountInput, type Provider } from '../api'
import { useToast } from '../components/ToastProvider'
import { copyText } from '../utils'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Badge } from '@/components/ui/badge'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'

const EMPTY: AccountInput = {
  email: '',
  password: '',
  totpSecret: '',
  appPassword: '',
  graphToken: '',
  graphClientId: '',
  graphRefreshToken: '',
  note: '',
  imapHost: '',
  imapPort: 0,
}
const MASK = '••••••••'

const PROVIDER_LABELS: Record<string, string> = {
  gmail: 'Gmail',
  outlook: 'Outlook',
  gmx: 'GMX',
  mailcom: 'Mail.com',
  webde: 'WEB.DE',
}

interface AccountDialogProps {
  open: boolean
  account: Account | null
  /** Provider of the tab the dialog was opened from. */
  provider: Provider | null
  onClose: () => void
  onSaved: () => void
}

export function AccountDialog({ open, account, provider, onClose, onSaved }: AccountDialogProps) {
  const { toast } = useToast()
  const [form, setForm] = useState<AccountInput>(EMPTY)
  const [show, setShow] = useState({
    password: false,
    totp: false,
    app: false,
    graph: false,
    clientId: false,
    refresh: false,
  })
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [verify, setVerify] = useState<{ state: 'idle' | 'busy' | 'ok' | 'fail'; message: string }>({
    state: 'idle',
    message: '',
  })

  const editing = Boolean(account)
  // The provider decides which credential field is required.
  const providerKey = account?.provider ?? provider?.key ?? 'gmail'
  const isGmail = providerKey === 'gmail'
  const isOutlook = providerKey === 'outlook'
  const [showAdvanced, setShowAdvanced] = useState(false)

  useEffect(() => {
    if (!open) return
    setError('')
    setShowAdvanced(false)
    setVerify({ state: 'idle', message: '' })
    setShow({ password: false, totp: false, app: false, graph: false, clientId: false, refresh: false })
    if (account) {
      setForm({
        email: account.email,
        provider: account.provider,
        password: account.hasPassword ? MASK : '',
        totpSecret: account.hasTotp ? MASK : '',
        appPassword: account.hasAppPassword ? MASK : '',
        graphToken: account.hasGraphToken ? MASK : '',
        graphClientId: account.graphClientId ? MASK : '',
        graphRefreshToken: account.hasGraphRefreshToken ? MASK : '',
        note: account.note,
        imapHost: account.imapHost ?? '',
        imapPort: account.imapPort ?? 0,
      })
      setShowAdvanced(Boolean(account.imapHost))
    } else {
      setForm({ ...EMPTY, provider: provider?.key ?? 'gmail' })
    }
  }, [open, account, provider])

  const set = (key: keyof AccountInput) => (e: React.ChangeEvent<HTMLInputElement>) =>
    setForm((prev) => ({ ...prev, [key]: e.target.value }))

  const emailValid = useMemo(() => /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(form.email.trim()), [form.email])
  // Gmail needs the app password on creation; the other providers need the
  // account password. When editing, an already stored value is enough.
  const hasCredential = isGmail
    ? Boolean(form.appPassword.trim() && form.appPassword !== MASK)
    : Boolean(
        (form.password.trim() && form.password !== MASK) ||
          (form.appPassword.trim() && form.appPassword !== MASK) ||
          (isOutlook &&
            ((form.graphToken?.trim() && form.graphToken !== MASK) ||
              (form.graphClientId?.trim() && form.graphClientId !== MASK &&
                form.graphRefreshToken?.trim() && form.graphRefreshToken !== MASK))),
      )
  const canSave = emailValid && (editing || hasCredential)

  const submit = async () => {
    setBusy(true)
    setError('')
    try {
      if (account) {
        await api.updateAccount(account.id, form)
        toast('账号已更新', 'success')
      } else {
        await api.createAccount(form)
        toast('账号已新增', 'success')
      }
      onSaved()
      onClose()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : '保存失败')
    } finally {
      setBusy(false)
    }
  }

  const runVerify = async () => {
    if (!account) return
    setVerify({ state: 'busy', message: '' })
    try {
      const res = await api.verifyAccount(account.id)
      setVerify({ state: res.ok ? 'ok' : 'fail', message: res.message })
    } catch (err) {
      setVerify({ state: 'fail', message: err instanceof ApiError ? err.message : '验证失败' })
    }
  }

  const copy = async (value: string, label: string) => {
    if (!value || value === MASK) return
    const ok = await copyText(value)
    toast(ok ? `${label} 已复制` : '复制失败', ok ? 'success' : 'error')
  }

  return (
    <Dialog open={open} onOpenChange={(v) => !v && !busy && onClose()}>
      <DialogContent className="sm:max-w-lg" showCloseButton={!busy}>
        <DialogHeader>
          <DialogTitle>{editing ? '编辑账号' : '新增账号'}</DialogTitle>
          <DialogDescription>
            {editing
              ? '留空或保持掩码表示不修改对应字段'
              : isGmail
                ? '填写 Gmail 账号与应用专用密码'
                : `填写 ${provider?.label ?? providerKey} 账号与密码`}
          </DialogDescription>
        </DialogHeader>

        <div className="min-h-0 flex-1 space-y-3 overflow-y-auto px-4 py-3">
          <div className="flex items-center gap-2 rounded-lg border border-border bg-muted/30 px-2.5 py-1.5">
            <span className="text-[10px] text-muted-foreground">服务商</span>
            <Badge variant="outline" className="text-[10px]">
              {account?.provider
                ? (PROVIDER_LABELS[account.provider] ?? account.provider)
                : (provider?.label ?? providerKey)}
            </Badge>
            <span className="min-w-0 flex-1 truncate text-right font-mono text-[9.5px] text-muted-foreground/80">
              {isGmail ? 'imap.gmail.com' : (provider?.host ?? '')}
            </span>
          </div>

          <div className="space-y-1">
            <Label htmlFor="email" className="text-[11px] text-muted-foreground">
              邮箱地址
            </Label>
            <Input
              id="email"
              value={form.email}
              onChange={set('email')}
              placeholder={isGmail ? 'example@gmail.com' : 'example@gmx.net'}
              disabled={busy}
              aria-invalid={Boolean(form.email) && !emailValid}
            />
            {Boolean(form.email) && !emailValid && (
              <p className="text-[10.5px] text-destructive">邮箱格式不正确</p>
            )}
          </div>

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <SecretField
              id="password"
              label={isGmail ? '账号密码' : '账号密码（IMAP 登录用）'}
              value={form.password}
              onChange={set('password')}
              visible={show.password}
              onToggle={() => setShow((s) => ({ ...s, password: !s.password }))}
              onCopy={() => copy(form.password, '密码')}
              disabled={busy}
              hint={
                isGmail
                  ? editing
                    ? '保持掩码则不修改'
                    : '可选'
                  : editing
                    ? '保持掩码则不修改'
                    : 'IMAP 取件必需'
              }
            />
            <SecretField
              id="totp"
              label="2FA 密钥"
              value={form.totpSecret}
              onChange={set('totpSecret')}
              visible={show.totp}
              onToggle={() => setShow((s) => ({ ...s, totp: !s.totp }))}
              onCopy={() => copy(form.totpSecret, '2FA 密钥')}
              disabled={busy}
              hint="Base32，可粘贴 otpauth:// 链接"
            />
          </div>

          <SecretField
            id="app"
            label="应用专用密码 (App Password)"
            value={form.appPassword}
            onChange={set('appPassword')}
            visible={show.app}
            onToggle={() => setShow((s) => ({ ...s, app: !s.app }))}
            onCopy={() => copy(form.appPassword, '应用专用密码')}
            disabled={busy}
            hint={
              isGmail
                ? editing
                  ? '保持掩码则不修改；16 位，空格会被自动移除'
                  : 'Google 账号 16 位应用专用密码，IMAP 取件必需'
                : '该类邮箱通常无需应用专用密码，可留空'
            }
          />

          <div className="space-y-1">
            <button
              type="button"
              onClick={() => setShowAdvanced((v) => !v)}
              className="text-[10.5px] text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
            >
              {showAdvanced ? '收起自定义 IMAP 服务器' : '自定义 IMAP 服务器（可选）'}
            </button>
            {showAdvanced && (
              <div className="grid grid-cols-3 gap-2">
                <Input
                  id="imapHost"
                  value={form.imapHost ?? ''}
                  onChange={set('imapHost')}
                  placeholder={isGmail ? 'imap.gmail.com' : (provider?.host ?? 'imap.example.com')}
                  disabled={busy}
                  className="col-span-2 font-mono text-[11.5px]"
                />
                <Input
                  id="imapPort"
                  value={form.imapPort ? String(form.imapPort) : ''}
                  onChange={(e) =>
                    setForm((prev) => ({ ...prev, imapPort: Number(e.target.value) || 0 }))
                  }
                  placeholder="993"
                  inputMode="numeric"
                  disabled={busy}
                  className="font-mono text-[11.5px]"
                />
                <p className="col-span-3 text-[10px] text-muted-foreground/80">
                  留空则使用服务商默认地址；GMX 会按域名自动在 imap.gmx.net / imap.gmx.com 之间选择。
                </p>
              </div>
            )}
          </div>

          {isOutlook && (
            <div className="space-y-2 rounded-lg border border-border bg-muted/25 p-2.5">
              <p className="text-[10.5px] font-medium text-muted-foreground">
                Outlook OAuth（Client ID + Refresh Token，IMAP XOAUTH2）
              </p>
              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                <SecretField
                  id="graph-client"
                  label="Client ID"
                  value={form.graphClientId ?? ''}
                  onChange={set('graphClientId')}
                  visible={show.clientId}
                  onToggle={() => setShow((s) => ({ ...s, clientId: !s.clientId }))}
                  onCopy={() => copy(form.graphClientId ?? '', 'Client ID')}
                  disabled={busy}
                  hint="Azure 应用注册的应用程序(客户端) ID"
                />
                <SecretField
                  id="graph-refresh"
                  label="Refresh Token"
                  value={form.graphRefreshToken ?? ''}
                  onChange={set('graphRefreshToken')}
                  visible={show.refresh}
                  onToggle={() => setShow((s) => ({ ...s, refresh: !s.refresh }))}
                  onCopy={() => copy(form.graphRefreshToken ?? '', 'Refresh Token')}
                  disabled={busy}
                  hint="用于换取 IMAP 访问令牌，过期自动刷新"
                />
              </div>
              <SecretField
                id="graph"
                label="Graph 访问令牌（可选，走 Microsoft Graph 取件）"
                value={form.graphToken ?? ''}
                onChange={set('graphToken')}
                visible={show.graph}
                onToggle={() => setShow((s) => ({ ...s, graph: !s.graph }))}
                onCopy={() => copy(form.graphToken ?? '', 'Graph 令牌')}
                disabled={busy}
                hint={
                  editing
                    ? '保持掩码则不修改；Client ID + Refresh Token 走 IMAP XOAUTH2，仅填访问令牌走 Graph'
                    : '推荐 Client ID + Refresh Token（IMAP XOAUTH2）；都没有时用 IMAP 账号密码/应用密码'
                }
              />
            </div>
          )}

          <div className="space-y-1">
            <Label htmlFor="note" className="text-[11px] text-muted-foreground">
              备注
            </Label>
            <Input
              id="note"
              value={form.note}
              onChange={set('note')}
              disabled={busy}
              placeholder="可选"
            />
          </div>

          {error && (
            <div className="rounded-md bg-destructive/8 px-2.5 py-1.5 text-[11.5px] text-destructive">
              {error}
            </div>
          )}
          {verify.state !== 'idle' && (
            <div
              className={
                verify.state === 'ok'
                  ? 'flex items-start gap-1.5 rounded-md bg-emerald-500/10 px-2.5 py-1.5 text-[11.5px] text-emerald-700 dark:text-emerald-400'
                  : verify.state === 'fail'
                    ? 'rounded-md bg-destructive/8 px-2.5 py-1.5 text-[11.5px] text-destructive'
                    : 'rounded-md bg-primary/8 px-2.5 py-1.5 text-[11.5px] text-primary'
              }
            >
              {verify.state === 'busy' ? (
                <>
                  <Loader2 className="mt-px size-3 shrink-0 animate-spin" />
                  正在验证 IMAP 登录…
                </>
              ) : (
                verify.message
              )}
            </div>
          )}

          {editing && (
            <>
              <div className="h-px bg-border" />
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  variant="outline"
                  size="xs"
                  onClick={runVerify}
                  disabled={
                    verify.state === 'busy' ||
                    !(
                      account?.hasAppPassword ||
                      account?.hasGraphToken ||
                      account?.hasGraphRefreshToken ||
                      account?.hasPassword
                    )
                  }
                >
                  {verify.state === 'busy' ? (
                    <Loader2 className="size-3 animate-spin" />
                  ) : (
                    <ShieldCheck className="size-3" />
                  )}
                  {isOutlook ? '验证取件登录' : '验证 IMAP 登录'}
                </Button>
                <span className="text-[10.5px] text-muted-foreground">
                  {isOutlook
                    ? '使用已保存的 Graph 令牌或账号密码验证取件'
                    : '使用已保存的应用专用密码连接 imap.gmail.com'}
                </span>
              </div>
            </>
          )}
        </div>

        <DialogFooter>
          <Button variant="outline" size="sm" onClick={onClose} disabled={busy}>
            取消
          </Button>
          <Button size="sm" onClick={submit} disabled={busy || !canSave}>
            {busy && <Loader2 className="size-3.5 animate-spin" />}
            {busy ? '保存中…' : '保存'}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}

function SecretField({
  id,
  label,
  value,
  onChange,
  visible,
  onToggle,
  onCopy,
  disabled,
  hint,
}: {
  id: string
  label: string
  value: string
  onChange: (e: React.ChangeEvent<HTMLInputElement>) => void
  visible: boolean
  onToggle: () => void
  onCopy: () => void
  disabled?: boolean
  hint?: string
}) {
  const masked = value === MASK
  return (
    <div className="space-y-1">
      <Label htmlFor={id} className="text-[11px] text-muted-foreground">
        {label}
      </Label>
      <div className="relative">
        <Input
          id={id}
          value={value}
          onChange={onChange}
          disabled={disabled}
          type={visible ? 'text' : 'password'}
          className="pr-14 font-mono text-[11.5px]"
        />
        <div className="absolute top-1/2 right-1 flex -translate-y-1/2 items-center">
          <button
            type="button"
            onClick={onToggle}
            disabled={masked}
            aria-label={visible ? '隐藏' : '显示'}
            className="rounded p-1 text-muted-foreground/60 transition-colors hover:text-foreground disabled:opacity-40"
          >
            {visible ? <EyeOff className="size-3" /> : <Eye className="size-3" />}
          </button>
          <button
            type="button"
            onClick={onCopy}
            disabled={!value || masked}
            aria-label="复制"
            className="rounded p-1 text-muted-foreground/60 transition-colors hover:text-foreground disabled:opacity-40"
          >
            <Copy className="size-3" />
          </button>
        </div>
      </div>
      {hint && <p className="text-[10px] text-muted-foreground/80">{hint}</p>}
    </div>
  )
}

/** Exported for the settings page to show the same key icon. */
export const AccountKeyIcon = KeyRound
