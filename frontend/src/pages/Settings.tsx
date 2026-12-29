import * as React from "react";
import { createPortal } from "react-dom";
import {
  EngineProfilesPanel,
  LlmProvidersPanel,
  Alert,
  AlertDescription,
  SegmentedControl,
  SegmentedControlItem,
  cn,
  useTheme,
  type AppThemePreference,
} from "@agentre-hub/agentre-ui";
import {
  Check,
  ChevronLeft,
  ChevronRight,
  Cloud,
  Cpu,
  Languages,
  Plug,
  ShieldCheck,
  SunMoon,
  type LucideIcon,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useSearchParams } from "react-router-dom";

import AppShell, { IdentityUnstableStrip } from "@/components/AppShell";
import {
  PhoneHeaderButton,
  PhonePage,
  PhonePageHeader,
} from "@/components/PhonePageHeader";
import { ENGINE_CREATE_PARAM } from "@/lib/engineProfileCreate";
import { ActivityStatsPanel } from "@/components/settings/ActivityStatsPanel";
import { SessionCleanupPanel } from "@/components/settings/SessionCleanupPanel";
import { useMobileBack } from "@/components/console";
import { useIsMobile } from "@/components/use-is-mobile";
import { useAccountChannel } from "@/hooks/use-account-channel";
import { LANGUAGE_LABELS, SUPPORTED_LANGUAGES } from "@/i18n";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import { useMe } from "@/hooks/use-me";
import { AccountChannelSyncVersion } from "@/lib/accountChannel";
import { fetchDevices, type DeviceItem } from "@/lib/devices";
import { createBrowserEngineSettingsPorts } from "@/lib/enginePorts";
import { devicePagePath } from "@/lib/deviceFocus";

const SECTIONS = ["providers", "engine-profiles", "privacy"] as const;
type Section = (typeof SECTIONS)[number];

/** 分区写在 `?section=`，两种宽度同一个参数；`?tab=` 是旧链接，只认不写。 */
function sectionParam(params: URLSearchParams): string {
  return params.get("section") ?? params.get("tab") ?? "";
}

function desktopSectionFromParams(params: URLSearchParams): Section {
  const value = sectionParam(params);
  return (SECTIONS as readonly string[]).includes(value)
    ? (value as Section)
    : "providers";
}

// 手机上的一级列表：每一行进入自己的整屏页（?section=）；供应商详情与引擎配置编辑
// 再多一层（&id=），浏览器的返回键因此逐层退。
const PHONE_SECTIONS = [
  "providers",
  "engine-profiles",
  "privacy",
  "appearance",
  "language",
] as const;
type PhoneSection = (typeof PHONE_SECTIONS)[number];

function phoneSectionFromParams(params: URLSearchParams): PhoneSection | null {
  const value = sectionParam(params);
  return (PHONE_SECTIONS as readonly string[]).includes(value)
    ? (value as PhoneSection)
    : null;
}

const PHONE_GROUPS: readonly (readonly PhoneSection[])[] = [
  ["providers", "engine-profiles", "privacy"],
  ["appearance", "language"],
];

const PHONE_SECTION_ICONS: Record<PhoneSection, LucideIcon> = {
  providers: Plug,
  "engine-profiles": Cpu,
  privacy: ShieldCheck,
  appearance: SunMoon,
  language: Languages,
};

/** 手机设置首页的一行：图标、名字，外观与语言在行尾写当前选的是哪个。 */
function PhoneSectionRow({ section }: { section: PhoneSection }) {
  const { t, i18n } = useTranslation();
  const { themePreference } = useTheme();
  const Icon = PHONE_SECTION_ICONS[section];
  const current =
    section === "appearance"
      ? t(`settings.theme.${themePreference}`)
      : section === "language"
        ? LANGUAGE_LABELS[
            SUPPORTED_LANGUAGES.find((l) => l === i18n.resolvedLanguage) ?? "en"
          ]
        : null;
  return (
    <Link
      to={{ search: `?section=${section}` }}
      className="flex min-h-12 items-center gap-3 bg-field-fill px-3 text-sm text-foreground outline-none hover:bg-rail-accent focus-visible:focus-outline"
    >
      <Icon
        className="size-5 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
      <span className="min-w-0 flex-1 truncate">
        {t(`settings.sections.${section}`)}
      </span>
      {current ? (
        <span className="shrink-0 text-xs text-muted-foreground">
          {current}
        </span>
      ) : null}
      <ChevronRight
        className="size-4 shrink-0 text-muted-foreground"
        aria-hidden="true"
      />
    </Link>
  );
}

const THEME_CHOICES: readonly AppThemePreference[] = [
  "system",
  "light",
  "dark",
];

function ChoiceRow({
  label,
  selected,
  onSelect,
}: {
  label: string;
  selected: boolean;
  onSelect: () => void;
}) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={selected}
      onClick={onSelect}
      className={cn(
        "flex min-h-11 w-full items-center justify-between gap-3 bg-field-fill px-4 text-left text-sm text-foreground",
        "outline-none hover:bg-rail-accent focus-visible:focus-outline",
      )}
    >
      <span className="min-w-0 truncate">{label}</span>
      {selected ? (
        <Check className="size-4 text-primary" aria-hidden="true" />
      ) : null}
    </button>
  );
}

function AppearancePage() {
  const { t } = useTranslation();
  const { themePreference, setThemePreference } = useTheme();
  const labels: Record<AppThemePreference, string> = {
    system: t("settings.theme.system"),
    light: t("settings.theme.light"),
    dark: t("settings.theme.dark"),
  };
  return (
    <div
      role="radiogroup"
      aria-label={t("settings.sections.appearance")}
      className="flex flex-col gap-0.5 overflow-hidden rounded-lg"
    >
      {THEME_CHOICES.map((choice) => (
        <ChoiceRow
          key={choice}
          label={labels[choice]}
          selected={themePreference === choice}
          onSelect={() => setThemePreference(choice)}
        />
      ))}
    </div>
  );
}

function LanguagePage() {
  const { t, i18n } = useTranslation();
  return (
    <div
      role="radiogroup"
      aria-label={t("settings.sections.language")}
      className="flex flex-col gap-0.5 overflow-hidden rounded-lg"
    >
      {SUPPORTED_LANGUAGES.map((lang) => (
        <ChoiceRow
          key={lang}
          label={LANGUAGE_LABELS[lang]}
          selected={i18n.resolvedLanguage === lang}
          onSelect={() => void i18n.changeLanguage(lang)}
        />
      ))}
    </div>
  );
}

/** 供应商面板经 renderHeader 交给页头的那份上下文（包没有单独导出这个型）。 */
type ProvidersHeaderContext = Parameters<
  NonNullable<React.ComponentProps<typeof LlmProvidersPanel>["renderHeader"]>
>[1];

export default function Settings() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const { status: identityStatus } = useMe();
  /**
   * 手机逐层页页头右侧那一格（「‹ · 标题 · 动作」）。面板经 renderHeader 交出的页面
   * 动作传送到这里，而不是摆在正文顶上。
   */
  const [phoneActionSlot, setPhoneActionSlot] =
    React.useState<HTMLDivElement | null>(null);
  /**
   * 供应商详情层的页头标题格：面板经 renderHeader 的 context 交出选中供应商的名字，
   * 与页面动作同一条路传送进来（名字只在面板手里，渲染期不能回写宿主状态）。
   */
  const [phoneTitleSlot, setPhoneTitleSlot] =
    React.useState<HTMLSpanElement | null>(null);

  // 总览的「统计设置 →」与「开启完整活跃统计 →」都指到 ?section=privacy —— 一条深链
  // 落到默认页签上，等于把用户扔在离目标两步远的地方，而他刚刚已经点过一次了。
  const [searchParams, setSearchParams] = useSearchParams();
  const back = useMobileBack();
  // 别处「新建引擎配置」的深链（组织页引擎选择弹层）：带着它进来就打开一次新建编辑框。
  const createRequest = searchParams.get(ENGINE_CREATE_PARAM) ? 1 : undefined;
  const section = desktopSectionFromParams(searchParams);
  const setSection = (next: string) => setSearchParams({ section: next });
  // 「已同步到 N 台设备」只是标题下的一行说明：取不到就保持 null（那一行不渲染），不挡整页。
  const [loadedDevices, setLoadedDevices] = React.useState<DeviceItem[] | null>(
    null,
  );
  useAliveEffect((alive) => {
    fetchDevices()
      .then((list) => alive() && setLoadedDevices(list))
      .catch(() => alive() && setLoadedDevices(null));
  }, []);
  const syncedDevices =
    loadedDevices?.filter(
      // agrctl 的 cli 设备拿不到 sync（决策 15），不算「已同步」的设备。
      (device) =>
        device.kind !== "web" &&
        device.kind !== "browser" &&
        device.kind !== "cli",
    ).length ?? null;

  // 供应商 / 引擎配置是同步对象，其它设备写入会推账号通道的同步版本信号（Problem 9：
  // 页面停留期间不跟着刷新的话，浏览器缓存的陈旧状态会在下一次保存时把它们的
  // 改动撤回）。两个面板各自只在 refreshSignal 变化时重拉列表，且不打断正在
  // 打开的编辑弹窗（共享包 D5 已经测过这一半）；这里只需要把信号接上去。
  const [refreshSignal, setRefreshSignal] = React.useState(0);
  useAccountChannel([AccountChannelSyncVersion], () =>
    setRefreshSignal((value) => value + 1),
  );

  // 清理完成后让同页的「已保存的对话 N 条」重读服务端的数。
  const [savedCountSignal, setSavedCountSignal] = React.useState(0);
  const onCleaned = React.useCallback(
    () => setSavedCountSignal((value) => value + 1),
    [],
  );

  const ports = React.useMemo(
    () =>
      createBrowserEngineSettingsPorts({
        noOnlineAgentredReason: t("settings.errors.noOnlineAgentred"),
        builtinUnsupportedReason: t("settings.errors.builtinUnsupported"),
        unsupportedBackendReason: t("settings.errors.unsupportedBackend"),
        noRunnableDeviceReason: t("settings.errors.noRunnableDevice"),
        providerLeaseUnavailableReason: t(
          "settings.errors.providerLeaseUnavailable",
        ),
      }),
    [t],
  );

  // 引擎配置编辑框「各设备上」里点一台设备：打开设备页并展开它（控制台的设备页在设置之外）。
  const navigate = useNavigate();
  const openDevice = React.useCallback(
    (fingerprint: string) => navigate(devicePagePath(fingerprint)),
    [navigate],
  );

  // 页名在顶栏、分区名在分段控件上，这里只剩同步状态与面板交出来的动作。
  const renderHeader = (actions: React.ReactNode) => (
    <div className="flex min-w-0 flex-wrap items-center gap-3">
      <p className="min-w-0 flex-1 text-xs text-muted-foreground">
        {syncedDevices !== null
          ? t("settings.syncStatus", { count: syncedDevices })
          : null}
      </p>
      <div className="flex flex-wrap items-center gap-2">{actions}</div>
    </div>
  );

  if (isMobile) {
    const phoneSection = phoneSectionFromParams(searchParams);
    const rawId = searchParams.get("id");
    const go = (next: Record<string, string>) => setSearchParams(next);
    // 回到上一层（页头 ‹、编辑页的 ✕ / 保存、选中项没了）走历史后退：压一条父级进去
    // 的话，系统返回键会把人又带回刚离开的那一层。
    const up = (parent: Record<string, string>) => {
      const search = new URLSearchParams(parent).toString();
      back({ search: search ? `?${search}` : "" });
    };
    // 供应商详情层：页头标题是供应商名（2026-11-20 第 5 项），由面板传送进标题格。
    const providerDetail =
      phoneSection === "providers" &&
      rawId !== null &&
      rawId !== "" &&
      Number.isFinite(Number(rawId));
    const sectionTitle = providerDetail ? (
      <span ref={setPhoneTitleSlot} />
    ) : phoneSection ? (
      t(`settings.sections.${phoneSection}`)
    ) : (
      t("settings.title")
    );
    // 引擎配置编辑页自带 ✕ / 标题 / 保存的页头，外壳这里不再叠一条。
    const editorOwnsHeader =
      phoneSection === "engine-profiles" && rawId !== null;
    const showOfflineNotice =
      syncedDevices === 0 && phoneSection === "providers";
    const phoneActions = (
      actions: React.ReactNode,
      context?: ProvidersHeaderContext,
    ) => (
      <>
        {actions && phoneActionSlot
          ? createPortal(actions, phoneActionSlot)
          : null}
        {context?.providerName && phoneTitleSlot
          ? createPortal(context.providerName, phoneTitleSlot)
          : null}
      </>
    );

    let body: React.ReactNode;
    if (phoneSection === null) {
      body = (
        <div className="flex flex-col gap-4">
          {PHONE_GROUPS.map((group) => (
            <div
              key={group.join()}
              className="flex flex-col gap-0.5 overflow-hidden rounded-lg"
            >
              {group.map((key) => (
                <PhoneSectionRow key={key} section={key} />
              ))}
            </div>
          ))}
        </div>
      );
    } else if (phoneSection === "privacy") {
      body = (
        <>
          <ActivityStatsPanel refreshSignal={savedCountSignal} />
          <SessionCleanupPanel fullWidthAction onCleaned={onCleaned} />
        </>
      );
    } else if (phoneSection === "appearance") {
      body = <AppearancePage />;
    } else if (phoneSection === "language") {
      body = <LanguagePage />;
    } else if (phoneSection === "providers") {
      const id = rawId !== null && rawId !== "" ? Number(rawId) : null;
      body = (
        <LlmProvidersPanel
          ports={ports}
          refreshSignal={refreshSignal}
          layer={id !== null && Number.isFinite(id) ? "detail" : "list"}
          selectedId={id !== null && Number.isFinite(id) ? id : null}
          onSelect={(next) =>
            next === null
              ? up({ section: "providers" })
              : go({ section: "providers", id: String(next) })
          }
          onOpenEngineProfiles={() => go({ section: "engine-profiles" })}
          renderHeader={phoneActions}
        />
      );
    } else {
      const target =
        rawId === "new"
          ? "new"
          : rawId !== null && rawId !== "" && Number.isFinite(Number(rawId))
            ? Number(rawId)
            : null;
      body = (
        <EngineProfilesPanel
          ports={ports}
          autoAdd
          refreshSignal={refreshSignal}
          onOpenDevice={openDevice}
          layer={target === null ? "list" : "editor"}
          selectedId={target}
          onSelect={(next) =>
            next === null
              ? up({ section: "engine-profiles" })
              : go({ section: "engine-profiles", id: String(next) })
          }
          onOpenLlmProviders={() => go({ section: "providers" })}
          renderHeader={phoneActions}
          createRequest={createRequest}
        />
      );
    }

    return (
      // flush：页头钉在滚动区外、通栏（与账号、对话一致），正文自己滚——此前页头落进
      // 主区的 px-4 py-5 里，缩成一块灰框并跟着正文滚走（2026-11-20 第 5 项）。
      <AppShell
        ownHeader
        ownStrip={!editorOwnsHeader}
        flush
        phoneMenu={phoneSection === null}
        title={t("nav.settings")}
      >
        <PhonePage
          strip={
            identityStatus === "unstable" && !editorOwnsHeader ? (
              <IdentityUnstableStrip />
            ) : null
          }
          header={
            editorOwnsHeader ? null : (
              <PhonePageHeader
                testId="settings-header"
                leading={
                  phoneSection === null ? undefined : (
                    <PhoneHeaderButton
                      edge="start"
                      aria-label={t("appShell.drawer.back")}
                      onClick={() =>
                        up(
                          rawId !== null && phoneSection !== null
                            ? { section: phoneSection }
                            : {},
                        )
                      }
                    >
                      <ChevronLeft className="size-5" aria-hidden="true" />
                    </PhoneHeaderButton>
                  )
                }
                title={sectionTitle}
                trailing={
                  <div
                    ref={setPhoneActionSlot}
                    className="flex shrink-0 items-center gap-2 empty:hidden"
                  />
                }
              />
            )
          }
          bodyClassName="pb-4"
        >
          <div className="flex min-w-0 flex-col gap-3">
            {showOfflineNotice ? (
              <Alert>
                <Cloud aria-hidden="true" />
                <AlertDescription>
                  {t("settings.offlineNotice")}
                </AlertDescription>
              </Alert>
            ) : null}
            {body}
          </div>
        </PhonePage>
      </AppShell>
    );
  }

  return (
    <AppShell title={t("nav.settings")}>
      <div className="mx-auto flex w-full max-w-[1200px] flex-col gap-4">
        <SegmentedControl
          aria-label={t("settings.title")}
          value={section}
          onValueChange={setSection}
          className="flex-wrap self-start"
        >
          {SECTIONS.map((key) => (
            <SegmentedControlItem key={key} value={key}>
              {t(`settings.tabs.${key}`)}
            </SegmentedControlItem>
          ))}
        </SegmentedControl>

        {syncedDevices === 0 && section !== "privacy" ? (
          <Alert>
            <Cloud aria-hidden="true" />
            <AlertDescription>{t("settings.offlineNotice")}</AlertDescription>
          </Alert>
        ) : null}

        <section
          role="tabpanel"
          aria-label={t(`settings.sections.${section}`)}
          className="flex min-w-0 flex-col gap-3"
        >
          {section === "privacy" ? (
            <>
              {renderHeader(null)}
              <ActivityStatsPanel refreshSignal={savedCountSignal} />
              <SessionCleanupPanel onCleaned={onCleaned} />
            </>
          ) : section === "providers" ? (
            <LlmProvidersPanel
              ports={ports}
              refreshSignal={refreshSignal}
              onOpenEngineProfiles={() => setSection("engine-profiles")}
              renderHeader={renderHeader}
            />
          ) : (
            <EngineProfilesPanel
              ports={ports}
              // 账号还没有任何引擎配置时，按在线设备上已装的 CLI 自动建好。
              autoAdd
              refreshSignal={refreshSignal}
              onOpenDevice={openDevice}
              onOpenLlmProviders={() => setSection("providers")}
              renderHeader={renderHeader}
              createRequest={createRequest}
            />
          )}
        </section>
      </div>
    </AppShell>
  );
}
