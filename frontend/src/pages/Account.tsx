import { KeyRound, Monitor, Smartphone, Tablet, Trash2 } from "lucide-react";
import type { LucideIcon } from "lucide-react";
import { type FormEvent, useState } from "react";
import { useTranslation } from "react-i18next";

import AppShell from "@/components/AppShell";
import { ConfirmSheet } from "@/components/console/ConfirmSheet";
import { CardLoadError, EmptyState, StatusMark } from "@/components/console";
import {
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
  Input,
  Skeleton,
  cn,
} from "@agentre-hub/agentre-ui";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useBackDismiss } from "@/hooks/use-back-dismiss";
import { useMe } from "@/hooks/use-me";
import { useIsMobile } from "@/components/use-is-mobile";
import { api, ApiError } from "@/lib/api";
import { PASSKEY_CODES } from "@/lib/errorCodes";
import { knownApiErrorText } from "@/lib/loadError";
import {
  decodeCreationOptions,
  encodeCreationResponse,
  type RawCreationOptions,
} from "@/lib/webauthn";
import { passkeySupport, type PasskeySupport } from "@/lib/passkeySupport";
import { parseUserAgent } from "@/lib/userAgent";
import { formatRelativeTime } from "@/lib/sessionView";
import { signOut } from "@/lib/signOut";

/** 通行密钥清单里的一条（`GET /v1/passkeys`）。 */
interface PasskeyRow {
  id: number;
  name: string;
  created_at: number;
  last_used_at: number;
}

/**
 * 登录会话清单里的一条（`GET /v1/auth/sessions`）。刻意不带 sid（后端就没发，
 * 见 internal/api/auth/auth.go 的 SessionItem 注释），行的身份因此只能是它在
 * 清单里的位置——展开态、删除目标都按下标而不是按 id 归集。
 */
interface SessionRow {
  user_agent: string;
  ip: string;
  created_at: number;
  last_active_at: number;
  current: boolean;
}

type Translate = (key: string, options?: Record<string, unknown>) => string;

function formatDate(ms: number): string {
  if (!ms) return "—";
  // 到分钟为止：秒对「哪天登录的」没有信息量，还把一行撑长（任务 30 / F21）。
  return new Date(ms).toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  });
}

// 下面三个拼行函数都定义在组件与 JSX 之外：eslint-plugin-i18next 的
// `jsx-only` 模式按「祖先链里有没有 JSXElement」判定，不是按「是不是 JSX
// 直接子节点」——挪进 `.map()` 回调里算不出来，因为回调本身就挂在
// `{list.map(...)}` 这个 JSXExpressionContainer 下面。挪成模块级函数才是
// 真正在 JSX 之外，与 Devices.tsx 的 `.join(" · ")` 同一手法：连接符「·」
// 是代码里拼的，不是译文的一部分，两段译文各自独立可译。

function passkeyMetaLine(t: Translate, k: PasskeyRow): string {
  return [
    t("account.passkeys.created", { date: formatDate(k.created_at) }),
    k.last_used_at
      ? t("account.passkeys.lastUsed", { date: formatDate(k.last_used_at) })
      : t("account.passkeys.neverUsed"),
  ].join(" · ");
}

/** 登录时间与最近活跃两段。桌面拼成一行接在 IP 后，移动端各占一行。 */
function sessionTimes(t: Translate, s: SessionRow): string[] {
  return [
    t("account.signins.signedInAt", { date: formatDate(s.created_at) }),
    t("account.signins.lastActiveAt", {
      date: formatDate(s.last_active_at),
    }),
  ];
}

function sessionTimesLine(t: Translate, s: SessionRow): string {
  return " · " + sessionTimes(t, s).join(" · ");
}

/**
 * 登录记录的主文案：能认出「设备 · 浏览器」就用它，认不出给兜底名称（规格 2026-11-25
 * K6）。原始 UA 不上折叠行——它在展开的详情里；为空时回退原文还会让行首只剩「·」。
 */
function sessionLabel(t: Translate, s: SessionRow): string {
  const parsed = parseUserAgent(s.user_agent);
  if (parsed) return `${parsed.device} · ${parsed.browser}`;
  return t("account.signins.unknownBrowser");
}

/** 登录记录的图标：按设备类型认，认不出来（或是桌面系统）退回显示器。 */
const SESSION_ICONS: Record<string, LucideIcon> = {
  iPhone: Smartphone,
  Android: Smartphone,
  iPad: Tablet,
};
function sessionIcon(s: SessionRow): LucideIcon {
  const device = parseUserAgent(s.user_agent)?.device;
  return (device && SESSION_ICONS[device]) || Monitor;
}

/** 同一行里 IP 与相对时间之间的连接符：代码拼的，不是译文的一部分。 */
const META_SEP = " · ";
/** 没有活动时间时那一格：占位符，不是译文。 */
const NO_TIME = "—";

/**
 * 用不了通行密钥时那句话。**说的必须是真正的原因**：源不是安全上下文（本站有时
 * 用 http 提供）与浏览器太老，补救办法相反 —— 前者换几个浏览器都一样。
 * 此前这里一律说「这个浏览器不支持」，对着一个完全支持的浏览器。
 *
 * 只有「浏览器太老」那一支还带补救说明。源那一支曾经跟一句「换成 https（或用
 * localhost）访问即可添加」—— 看账号页的人改不了本站架在什么地址上，那句话读完
 * 无事可做；真正省事的是「换个浏览器也一样」，它已经收进 insecureOrigin 那句里了。
 */
function unavailableBannerText(t: Translate, why: PasskeySupport): string {
  return why === "insecure-origin"
    ? t("account.passkeys.insecureOrigin")
    : [
        t("account.passkeys.unsupported"),
        t("account.passkeys.unsupportedHint"),
      ].join(" · ");
}

/** 禁用的「添加」按钮上那句 title：同一个原因的短版。 */
function unavailableReason(t: Translate, why: PasskeySupport): string {
  return why === "insecure-origin"
    ? t("account.passkeys.insecureOrigin")
    : t("account.passkeys.unsupported");
}

/** 通行密钥段位里前端表自己声明的码 → 该码对应的账号页文案键。 */
const PASSKEY_ERROR_KEY: Record<keyof typeof PASSKEY_CODES, string> = {
  PasskeyLimitReached: "limitReached",
  PasskeyChallengeInvalid: "challengeInvalid",
  PasskeyVerificationFailed: "verificationFailed",
  PasskeyAlreadyRegistered: "alreadyRegistered",
  PasskeyNotFound: "notFound",
};

/**
 * 只有 ApiError 才带得出服务端说法；已知的通行密钥业务码换成账号页自己的
 * 文案（两份 locale 都翻译过，不像 e.message 那样恒回中文——本服务没有设置
 * 语言的中间件，所有请求都落在 zh-CN，见 internal/pkg/code/zh_cn.go 的注释）。
 * 未知失败（离线、非 JSON 502）落一句通用文案，不吞掉。
 */
function passkeyErrorText(e: unknown, t: Translate): string {
  if (e instanceof ApiError) {
    const entry = (
      Object.entries(PASSKEY_CODES) as [keyof typeof PASSKEY_CODES, number][]
    ).find(([, code]) => code === e.code);
    if (entry)
      return t(`account.passkeys.errors.${PASSKEY_ERROR_KEY[entry[0]]}`);
  }
  return t("account.passkeys.errors.generic");
}

/** 用户在系统/认证器弹窗里主动取消：不是报错（与既有「拒绝授权不是报错」同一判断）。 */
function isUserCancelled(e: unknown): boolean {
  return e instanceof DOMException && e.name === "NotAllowedError";
}

/** 分节：无边、无节头分隔线；节与节之间的距离由页面的 gap 给出。 */
function SectionCard({
  title,
  subtitle,
  action,
  children,
}: {
  title: string;
  subtitle?: string;
  action?: React.ReactNode;
  children: React.ReactNode;
}) {
  return (
    <section className="flex min-w-0 flex-col">
      <header className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3">
        <div className="min-w-0 flex-1">
          <h2 className="text-aux font-bold text-foreground">{title}</h2>
          {subtitle && (
            <p className="mt-0.5 text-xs text-muted-foreground">{subtitle}</p>
          )}
        </div>
        {action}
      </header>
      {children}
    </section>
  );
}

/**
 * 卡片正文位置的行骨架。
 *
 * 它取代的是一行居中的 `common.loading`：那行字**不占位置**，两张卡在数据落地时
 * 各抽一下。骨架按真实行的构成摆（图标 + 名条 + meta 副行），高度贴着落地后的样子。
 *
 * 骨架自己 `aria-hidden`——「正在取」由外面那层的 `aria-busy` 说。
 */
function CardListSkeleton({ rows }: { rows: number }) {
  return (
    <div data-testid="card-loading" aria-busy="true">
      <ul
        data-testid="card-skeleton"
        aria-hidden="true"
        className="flex flex-col"
      >
        {Array.from({ length: rows }, (_, i) => (
          <li key={i} className="flex items-center gap-3 px-4 py-3">
            <Skeleton className="size-8 shrink-0 rounded-md" />
            <span className="flex min-w-0 flex-1 flex-col gap-1.5">
              <Skeleton
                className="h-3.5"
                style={{ width: `${52 - i * 12}%` }}
              />
              <Skeleton className="h-2.5 w-2/5" />
            </span>
          </li>
        ))}
      </ul>
    </div>
  );
}

/**
 * `/account`：受 `RequireAuth` 保护、不进主导航（规格「用户菜单与 /account」）。
 * 三张卡纵向堆叠，桌面与移动同一条流，390 宽下不产生横向溢出。
 */
export default function Account() {
  const { t, i18n } = useTranslation();
  const locale = i18n.resolvedLanguage ?? "en";
  const { me } = useMe();
  const isMobile = useIsMobile();

  const [passkeys, setPasskeys] = useState<PasskeyRow[] | null>(null);
  const [passkeysError, setPasskeysError] = useState<unknown>(null);
  /** 手动重试用的一次性游标：改它即让对应的取数 effect 重跑一轮。 */
  const [passkeysReload, setPasskeysReload] = useState(0);
  const [sessions, setSessions] = useState<SessionRow[] | null>(null);
  /** 清单取回的那一刻：相对时间以它为准算，渲染期不读时钟。 */
  const [sessionsAsOf, setSessionsAsOf] = useState(0);
  const [sessionsError, setSessionsError] = useState<unknown>(null);
  const [sessionsReload, setSessionsReload] = useState(0);
  const [expandedIndex, setExpandedIndex] = useState<number | null>(null);

  const [deleteTarget, setDeleteTarget] = useState<PasskeyRow | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [deleting, setDeleting] = useState(false);

  const [confirmingSignOutOthers, setConfirmingSignOutOthers] = useState(false);
  const [signOutError, setSignOutError] = useState<string | null>(null);
  /** 手机页底「退出登录」先过一道底部确认 sheet（F3）。 */
  const [signOutConfirmOpen, setSignOutConfirmOpen] = useState(false);
  const [signingOut, setSigningOut] = useState(false);

  const [addOpen, setAddOpen] = useState(false);
  const [addName, setAddName] = useState("");
  const [adding, setAdding] = useState(false);
  const [addError, setAddError] = useState<string | null>(null);
  // 起名框在手机上是浮层：系统返回先关它、停在原页（D1）。
  useBackDismiss(addOpen, () => setAddOpen(false));

  const passkeySupportState = passkeySupport();
  const supported = passkeySupportState === "available";

  useAliveEffect(
    (alive) => {
      api<{ passkeys: PasskeyRow[] }>("/v1/passkeys")
        .then((r) => {
          if (!alive()) return;
          setPasskeys(r.passkeys);
          setPasskeysError(null);
        })
        .catch((e: unknown) => {
          if (alive()) setPasskeysError(e ?? new Error("passkeys load failed"));
        });
    },
    [passkeysReload],
  );

  function loadSessions() {
    return api<{ sessions: SessionRow[] }>("/v1/auth/sessions").then((r) => {
      setSessions(r.sessions);
      setSessionsAsOf(Date.now());
      setSessionsError(null);
      return r.sessions;
    });
  }

  useAliveEffect(
    (alive) => {
      loadSessions().catch((e: unknown) => {
        if (alive()) setSessionsError(e ?? new Error("sessions load failed"));
      });
    },
    [sessionsReload],
  );

  async function onConfirmDelete() {
    if (!deleteTarget) return;
    setDeleting(true);
    setDeleteError(null);
    try {
      await api(`/v1/passkeys/${deleteTarget.id}`, { method: "DELETE" });
      setPasskeys((prev) =>
        (prev ?? []).filter((p) => p.id !== deleteTarget.id),
      );
      setDeleteTarget(null);
    } catch (e) {
      setDeleteError(passkeyErrorText(e, t));
    } finally {
      setDeleting(false);
    }
  }

  async function onConfirmSignOutOthers() {
    setSigningOut(true);
    setSignOutError(null);
    try {
      await api("/v1/auth/sessions/revoke-others", { method: "POST" });
      setConfirmingSignOutOthers(false);
      setExpandedIndex(null);
    } catch (e) {
      setSignOutError(
        knownApiErrorText(e, t) ?? t("account.signins.signOutError"),
      );
      return;
    } finally {
      setSigningOut(false);
    }
    // 尽力删除、单条失败不影响其余（决策 8）：用真实清单刷新，而不是本地推算
    // 「应该只剩当前一条」，如实反映还剩几个。
    //
    // 这一步在弹窗关掉之后才发生，所以它的失败不能再写进弹窗脚部——那句话会落进
    // 一个已经卸载的容器，用户既看不到提示，看到的又是一份没刷新的旧清单。
    await loadSessions().catch((e: unknown) => {
      setSessionsError(e ?? new Error("sessions load failed"));
    });
  }

  function openAdd() {
    setAddName("");
    setAddError(null);
    setAddOpen(true);
  }

  async function onConfirmAdd(e: FormEvent) {
    e.preventDefault();
    const name = addName.trim();
    if (!name || adding) return;
    setAdding(true);
    setAddError(null);
    try {
      const begin = await api<{ publicKey: RawCreationOptions }>(
        "/v1/passkeys/register/begin",
        { method: "POST" },
      );
      const options = decodeCreationOptions(begin.publicKey);
      const cred = (await navigator.credentials.create({
        publicKey: options,
      })) as PublicKeyCredential | null;
      if (!cred) throw new Error("no credential returned");
      const finish = await api<{ passkey: PasskeyRow }>(
        "/v1/passkeys/register/finish",
        {
          method: "POST",
          body: JSON.stringify({
            name,
            credential: encodeCreationResponse(cred),
          }),
        },
      );
      // 放在最前面而不是追加：服务端的清单是 id DESC（最近添加的在前）。追加的话
      // 用户加完看到它在最后一行，刷新一次又跳到第一行——同一份清单两种次序。
      setPasskeys((prev) => [finish.passkey, ...(prev ?? [])]);
      setAddOpen(false);
    } catch (err) {
      if (isUserCancelled(err)) {
        setAddOpen(false);
      } else {
        setAddError(passkeyErrorText(err, t));
      }
    } finally {
      setAdding(false);
    }
  }

  const otherCount = (sessions ?? []).filter((s) => !s.current).length;

  return (
    <AppShell title={t("account.title")}>
      {me ? (
        <div
          data-testid="account-page"
          // 手机：各节自带的 16px 内边距与主区的叠成 32px，这里抵掉外面那一层。
          className="mx-auto flex w-full max-w-[840px] flex-col gap-8 max-md:-mx-4 max-md:-mt-3 max-md:w-auto max-md:gap-5"
        >
          {/* 账号卡：github_login 第一次有地方显示。 */}
          <SectionCard title={t("account.profile.title")}>
            <div className="flex items-center gap-4 px-4 py-4">
              <div className="flex size-12 shrink-0 items-center justify-center rounded-full bg-primary-soft text-lg font-semibold text-primary-text">
                {me.display_name.charAt(0)}
              </div>
              <dl className="grid min-w-0 flex-1 gap-1">
                <div className="truncate text-prose font-semibold text-foreground">
                  {me.display_name}
                </div>
                {/* 移动端：标签一列、值一列，值整段折行显示全；桌面照旧一行里截断。 */}
                <div
                  className={
                    isMobile
                      ? "flex flex-col gap-2"
                      : "flex flex-wrap items-baseline gap-x-4 gap-y-0.5"
                  }
                >
                  {[
                    {
                      label: t("account.profile.email"),
                      value: me.email,
                      mono: false,
                    },
                    {
                      label: t("account.profile.github"),
                      value: me.github_login,
                      mono: true,
                    },
                  ].map((row) => (
                    <div
                      key={row.label}
                      className={
                        isMobile
                          ? "grid grid-cols-[auto_1fr] items-start gap-1.5"
                          : "flex min-w-0 items-baseline gap-1.5"
                      }
                    >
                      <dt className="text-2xs text-muted-foreground">
                        {row.label}
                      </dt>
                      <dd
                        className={cn(
                          "text-xs text-muted-foreground",
                          row.mono && "font-mono",
                          isMobile ? "break-words" : "truncate",
                        )}
                      >
                        {row.value}
                      </dd>
                    </div>
                  ))}
                </div>
              </dl>
            </div>
          </SectionCard>

          {/* 通行密钥卡 */}
          <SectionCard
            title={t("account.passkeys.title")}
            subtitle={t("account.passkeys.subtitle")}
            action={
              <Button
                size="sm"
                className={isMobile ? "min-h-11" : undefined}
                onClick={openAdd}
                disabled={!supported || adding}
                title={
                  supported
                    ? undefined
                    : unavailableReason(t, passkeySupportState)
                }
              >
                <KeyRound />
                {adding
                  ? t("account.passkeys.adding")
                  : t("account.passkeys.add")}
              </Button>
            }
          >
            {!supported && (
              // 不支持就说清楚为什么，不让用户去撞一次可预知的失败（决策 17）。
              <p className="bg-status-waiting-bg px-4 py-2.5 text-xs text-status-waiting-text">
                {unavailableBannerText(t, passkeySupportState)}
              </p>
            )}
            {passkeysError ? (
              // 错误排在「还没到」前面：失败路径不写 passkeys，排在后面的话这张卡
              // 会永远停在「加载中…」，而这条文案永远渲染不到。
              <CardLoadError
                error={passkeysError}
                what={t("account.passkeys.loadFailedWhat")}
                className="m-4 w-auto"
                onRetry={() => {
                  setPasskeysError(null);
                  setPasskeysReload((k) => k + 1);
                }}
              />
            ) : passkeys === null ? (
              <CardListSkeleton rows={2} />
            ) : passkeys.length === 0 ? (
              <EmptyState
                icon={KeyRound}
                title={t("account.passkeys.emptyTitle")}
                body={
                  // 决策 18：不支持时不号召一个此刻做不到的动作。
                  supported
                    ? t("account.passkeys.emptyBody")
                    : t("account.passkeys.emptyBodyUnsupported")
                }
              />
            ) : (
              <ul className="flex flex-col gap-1">
                {passkeys.map((k) => {
                  return (
                    <li
                      key={k.id}
                      className="flex items-center gap-3 px-4 py-3"
                    >
                      <KeyRound className="size-4 shrink-0 text-decorative-foreground" />
                      <div className="min-w-0 flex-1">
                        <div className="truncate text-aux font-semibold text-foreground">
                          {k.name}
                        </div>
                        <div
                          className={cn(
                            "text-2xs text-muted-foreground",
                            !isMobile && "truncate",
                          )}
                        >
                          {passkeyMetaLine(t, k)}
                        </div>
                      </div>
                      <Button
                        variant="ghost"
                        size="sm"
                        className={isMobile ? "min-h-11 min-w-11" : undefined}
                        onClick={() => {
                          setDeleteError(null);
                          setDeleteTarget(k);
                        }}
                        aria-label={t("account.passkeys.remove")}
                      >
                        <Trash2 />
                        <span className="hidden sm:inline">
                          {t("account.passkeys.remove")}
                        </span>
                      </Button>
                    </li>
                  );
                })}
              </ul>
            )}
          </SectionCard>

          {/* 登录会话卡 */}
          <SectionCard
            title={t("account.signins.title")}
            subtitle={t("account.signins.subtitle")}
            action={
              otherCount > 0 ? (
                <Button
                  variant="outline"
                  size="sm"
                  className={isMobile ? "min-h-11" : undefined}
                  onClick={() => {
                    setSignOutError(null);
                    setConfirmingSignOutOthers(true);
                  }}
                >
                  {t("account.signins.signOutOthers")}
                </Button>
              ) : undefined
            }
          >
            {sessionsError ? (
              <CardLoadError
                error={sessionsError}
                what={t("account.signins.loadFailedWhat")}
                className="m-4 w-auto"
                onRetry={() => {
                  setSessionsError(null);
                  setSessionsReload((k) => k + 1);
                }}
              />
            ) : sessions === null ? (
              <CardListSkeleton rows={2} />
            ) : (
              <>
                <ul className="flex flex-col gap-1">
                  {sessions.map((s, i) => {
                    const isExpanded = expandedIndex === i;
                    const SessionIcon = sessionIcon(s);
                    return (
                      <li key={i}>
                        {/* 整行可点展开，展开态只属于这一行自己。
                            折叠态说「设备 · 浏览器」，原始 UA 收进展开的详情里；手机上
                            折叠态只给相对的最后活跃时间，完整时间也在详情里（规格
                            2026-11-05 决策 13）。 */}
                        <button
                          type="button"
                          aria-expanded={isExpanded}
                          onClick={() =>
                            setExpandedIndex(isExpanded ? null : i)
                          }
                          className={cn(
                            "flex w-full cursor-pointer gap-3 px-4 py-3 text-left outline-none hover:bg-accent focus-visible:focus-outline-inset",
                            // 折叠态与通行密钥行同一套 items-center：16px 图标相对
                            // 两行块垂直居中。展开后详情折成多行，改钉在顶部。
                            isExpanded ? "items-start" : "items-center",
                          )}
                        >
                          <SessionIcon
                            aria-hidden="true"
                            className={cn(
                              "size-4 shrink-0 text-decorative-foreground",
                              isExpanded && "mt-0.5",
                            )}
                          />
                          {isMobile ? (
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-2">
                                <span className="min-w-0 flex-1 truncate text-aux text-foreground">
                                  {sessionLabel(t, s)}
                                </span>
                                {s.current && (
                                  <StatusMark
                                    tone="running"
                                    label={t("account.signins.currentPhone")}
                                  />
                                )}
                              </div>
                              {isExpanded ? (
                                <div className="mt-1 text-2xs text-muted-foreground">
                                  <div className="break-all font-mono">
                                    {s.user_agent}
                                  </div>
                                  <div className="font-mono">{s.ip}</div>
                                  {sessionTimes(t, s).map((line) => (
                                    <div key={line}>{line}</div>
                                  ))}
                                </div>
                              ) : (
                                <div className="mt-0.5 truncate text-2xs text-muted-foreground">
                                  {s.ip && (
                                    <>
                                      <span className="font-mono">{s.ip}</span>
                                      {META_SEP}
                                    </>
                                  )}
                                  <span>
                                    {s.last_active_at
                                      ? formatRelativeTime(
                                          s.last_active_at,
                                          locale,
                                          sessionsAsOf,
                                        )
                                      : NO_TIME}
                                  </span>
                                </div>
                              )}
                            </div>
                          ) : (
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-2">
                                <span className="min-w-0 flex-1 truncate text-aux text-foreground">
                                  {sessionLabel(t, s)}
                                </span>
                                {s.current && (
                                  <StatusMark
                                    tone="running"
                                    label={t("account.signins.current")}
                                  />
                                )}
                              </div>
                              <div className="mt-0.5 truncate text-2xs text-muted-foreground">
                                <span className="font-mono">{s.ip}</span>
                                {sessionTimesLine(t, s)}
                              </div>
                              {isExpanded && (
                                <div className="mt-0.5 font-mono text-2xs break-all text-muted-foreground">
                                  {s.user_agent}
                                </div>
                              )}
                            </div>
                          )}
                        </button>
                      </li>
                    );
                  })}
                </ul>
                {otherCount === 0 && (
                  <p className="px-4 py-2.5 text-xs text-muted-foreground">
                    {t("account.signins.onlyCurrent")}
                  </p>
                )}
              </>
            )}
          </SectionCard>

          {/* 手机端退出登录放页底；桌面端的登出在用户菜单里，这里不重复。 */}
          {isMobile && (
            <Button
              variant="outline"
              className="min-h-11 w-full text-destructive"
              onClick={() => setSignOutConfirmOpen(true)}
            >
              {t("account.signOut")}
            </Button>
          )}
        </div>
      ) : (
        <p className="text-muted-foreground">{t("common.loading")}</p>
      )}

      <ConfirmSheet
        open={signOutConfirmOpen}
        title={t("account.signOutConfirm.title")}
        description={t("account.signOutConfirm.body")}
        onCancel={() => setSignOutConfirmOpen(false)}
        actions={[
          {
            label: t("account.signOut"),
            variant: "destructive",
            onSelect: () => {
              setSignOutConfirmOpen(false);
              signOut();
            },
          },
          {
            label: t("account.signOutConfirm.cancel"),
            variant: "secondary",
            onSelect: () => setSignOutConfirmOpen(false),
          },
        ]}
      />

      {/* 添加通行密钥：先起名字，再触发认证器（decision 10：注册要求 residentKey）。 */}
      <DialogShell
        open={addOpen}
        onOpenChange={(o) => {
          if (!o && !adding) setAddOpen(false);
        }}
        size="md"
        busy={adding}
      >
        <form onSubmit={onConfirmAdd} className="contents">
          <DialogShellHeader
            title={t("account.passkeys.nameLabel")}
            subtitle={t("account.passkeys.nameHint")}
            busy={adding}
            onClose={() => setAddOpen(false)}
          />
          <DialogShellBody>
            <Input
              autoFocus
              maxLength={64}
              value={addName}
              onChange={(e) => setAddName(e.target.value)}
              placeholder={t("account.passkeys.namePlaceholder")}
              disabled={adding}
            />
          </DialogShellBody>
          <DialogShellFooter error={addError}>
            <Button
              type="button"
              variant="outline"
              disabled={adding}
              onClick={() => setAddOpen(false)}
            >
              {t("account.passkeys.cancel")}
            </Button>
            <DialogShellSubmit
              type="submit"
              busy={adding}
              disabled={!addName.trim()}
            >
              {t("account.passkeys.confirm")}
            </DialogShellSubmit>
          </DialogShellFooter>
        </form>
      </DialogShell>

      {/* 删除通行密钥：二次确认。手机上是底部确认 sheet（F3），返回即取消。 */}
      {isMobile ? (
        <ConfirmSheet
          open={!!deleteTarget}
          title={t("account.passkeys.removeTitle", {
            name: deleteTarget?.name ?? "",
          })}
          description={t("account.passkeys.removeBody")}
          error={deleteError}
          onCancel={() => {
            if (deleting) return;
            setDeleteError(null);
            setDeleteTarget(null);
          }}
          actions={[
            {
              label: t("account.passkeys.removeConfirm"),
              variant: "destructive",
              disabled: deleting,
              onSelect: () => void onConfirmDelete(),
            },
            {
              label: t("account.passkeys.cancel"),
              variant: "secondary",
              disabled: deleting,
              onSelect: () => setDeleteTarget(null),
            },
          ]}
        />
      ) : (
        <DialogShell
          open={!!deleteTarget}
          onOpenChange={(o) => {
            if (!o && !deleting) {
              setDeleteError(null);
              setDeleteTarget(null);
            }
          }}
          size="sm"
          danger
          busy={deleting}
        >
          <DialogShellHeader
            title={t("account.passkeys.removeTitle", {
              name: deleteTarget?.name ?? "",
            })}
            danger
            busy={deleting}
            onClose={() => setDeleteTarget(null)}
          />
          <DialogShellBody>
            <p className="text-aux leading-relaxed text-muted-foreground">
              {t("account.passkeys.removeBody")}
            </p>
          </DialogShellBody>
          <DialogShellFooter error={deleteError}>
            <Button
              variant="outline"
              disabled={deleting}
              onClick={() => setDeleteTarget(null)}
            >
              {t("account.passkeys.cancel")}
            </Button>
            <DialogShellSubmit
              variant="destructive"
              busy={deleting}
              onClick={onConfirmDelete}
            >
              {t("account.passkeys.removeConfirm")}
            </DialogShellSubmit>
          </DialogShellFooter>
        </DialogShell>
      )}

      {/* 登出其它全部：二次确认。手机上是底部确认 sheet（F3），返回即取消。 */}
      {isMobile ? (
        <ConfirmSheet
          open={confirmingSignOutOthers}
          title={t("account.signins.signOutOthersTitle", {
            count: otherCount,
          })}
          description={t("account.signins.signOutOthersBody")}
          error={signOutError}
          onCancel={() => {
            if (signingOut) return;
            setSignOutError(null);
            setConfirmingSignOutOthers(false);
          }}
          actions={[
            {
              label: t("account.signins.signOutOthersConfirm"),
              variant: "destructive",
              disabled: signingOut,
              onSelect: () => void onConfirmSignOutOthers(),
            },
            {
              label: t("account.passkeys.cancel"),
              variant: "secondary",
              disabled: signingOut,
              onSelect: () => setConfirmingSignOutOthers(false),
            },
          ]}
        />
      ) : (
        <DialogShell
          open={confirmingSignOutOthers}
          onOpenChange={(o) => {
            if (!o && !signingOut) {
              setSignOutError(null);
              setConfirmingSignOutOthers(false);
            }
          }}
          size="sm"
          danger
          busy={signingOut}
        >
          <DialogShellHeader
            title={t("account.signins.signOutOthersTitle", {
              count: otherCount,
            })}
            danger
            busy={signingOut}
            onClose={() => setConfirmingSignOutOthers(false)}
          />
          <DialogShellBody>
            <p className="text-aux leading-relaxed text-muted-foreground">
              {t("account.signins.signOutOthersBody")}
            </p>
          </DialogShellBody>
          <DialogShellFooter error={signOutError}>
            <Button
              variant="outline"
              disabled={signingOut}
              onClick={() => setConfirmingSignOutOthers(false)}
            >
              {t("account.passkeys.cancel")}
            </Button>
            <DialogShellSubmit
              variant="destructive"
              busy={signingOut}
              onClick={onConfirmSignOutOthers}
            >
              {t("account.signins.signOutOthersConfirm")}
            </DialogShellSubmit>
          </DialogShellFooter>
        </DialogShell>
      )}
    </AppShell>
  );
}
