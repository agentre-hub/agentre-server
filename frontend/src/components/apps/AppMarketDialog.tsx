/**
 * 从市场安装应用的弹窗（由 `/apps` 的「添加 → 从市场安装」打开）。
 *
 * - 网页应用（`appKind === "web"`）只能发给在线桌面端（agentred 拒绝写同步网页应用），
 *   因此只展示桌面端设备；没有在线桌面端时明确提示需要桌面端在线并阻止安装；
 * - 程序应用可选择任一在线执行设备（桌面端或 agentred），离线设备置灰不可选。
 */
import * as React from "react";
import { ArrowLeft, BadgeCheck, Globe } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  Button,
  DialogShell,
  DialogShellBody,
  DialogShellFooter,
  DialogShellHeader,
  DialogShellSubmit,
  PluginAvatar,
  PluginErrorText,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Skeleton,
  extractErrorInfo,
  type MarketCatalogItemView,
  type PluginDeviceOption,
  type ResolvePluginErrorInput,
} from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";
import { createConsolePluginsPort } from "@/lib/pluginsPort";

export interface AppMarketDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onInstalled: (result: {
    item: MarketCatalogItemView;
    appId?: string;
    deviceFingerprint: string;
  }) => void;
}

export function AppMarketDialog({
  open,
  onOpenChange,
  onInstalled,
}: AppMarketDialogProps) {
  const { t } = useTranslation();

  const pluginsPort = React.useMemo(
    () =>
      createConsolePluginsPort({
        getOfficialSourceName: () => i18n.t("plugins.officialSourceName"),
      }),
    [],
  );

  React.useEffect(() => () => pluginsPort.dispose(), [pluginsPort]);

  const [reloadTick, setReloadTick] = React.useState(0);
  const [loadedTick, setLoadedTick] = React.useState(-1);
  const [items, setItems] = React.useState<MarketCatalogItemView[]>([]);
  const [devices, setDevices] = React.useState<PluginDeviceOption[]>([]);
  const [loadError, setLoadError] =
    React.useState<ResolvePluginErrorInput | null>(null);

  const [selectedItem, setSelectedItem] =
    React.useState<MarketCatalogItemView | null>(null);
  const [pickedDevice, setPickedDevice] = React.useState("");
  const [installing, setInstalling] = React.useState(false);
  const [installError, setInstallError] =
    React.useState<ResolvePluginErrorInput | null>(null);

  React.useEffect(() => {
    if (!open) return;
    let cancelled = false;
    void Promise.all([pluginsPort.getCatalog(), pluginsPort.listDevices()])
      .then(([catalog, devs]) => {
        if (cancelled) return;
        setItems(catalog.items.filter((item) => item.kind === "app"));
        setDevices(devs);
        setLoadError(null);
        setLoadedTick(reloadTick);
      })
      .catch((err) => {
        if (cancelled) return;
        setLoadError(extractErrorInfo(err));
        setLoadedTick(reloadTick);
      });
    return () => {
      cancelled = true;
    };
  }, [open, pluginsPort, reloadTick]);

  const loading = open && loadedTick !== reloadTick;

  const handleOpenChange = (next: boolean) => {
    if (!next) {
      setSelectedItem(null);
      setInstallError(null);
      setPickedDevice("");
    }
    onOpenChange(next);
  };

  const handleSelectItem = (item: MarketCatalogItemView | null) => {
    setSelectedItem(item);
    setInstallError(null);
    setPickedDevice("");
  };

  const isWebApp = selectedItem?.appKind === "web";

  // 网页应用只能由桌面端安装；程序应用可由桌面端或 agentred 安装。
  const eligibleDevices = React.useMemo(() => {
    if (!selectedItem) return [];
    return isWebApp ? devices.filter((d) => d.kind === "desktop") : devices;
  }, [devices, isWebApp, selectedItem]);

  const onlineEligibleDevices = React.useMemo(
    () => eligibleDevices.filter((d) => d.online),
    [eligibleDevices],
  );

  const deviceFingerprint =
    pickedDevice &&
    onlineEligibleDevices.some((d) => d.fingerprint === pickedDevice)
      ? pickedDevice
      : (onlineEligibleDevices[0]?.fingerprint ?? "");

  const canInstall =
    Boolean(selectedItem) && !installing && deviceFingerprint.length > 0;

  const handleInstall = async () => {
    if (!selectedItem || !canInstall) return;
    setInstalling(true);
    setInstallError(null);
    try {
      const res = await pluginsPort.installFromMarket({
        item: selectedItem,
        deviceFingerprint,
      });
      const deviceName =
        eligibleDevices.find((d) => d.fingerprint === deviceFingerprint)
          ?.name ?? deviceFingerprint;
      if (selectedItem.appKind === "web") {
        toast.success(
          t("apps.market.webInstalledSyncing", { name: selectedItem.name }),
        );
      } else {
        toast.success(
          t("apps.market.programInstalled", {
            name: selectedItem.name,
            device: deviceName,
          }),
        );
      }
      onInstalled({
        item: selectedItem,
        appId: res.appId,
        deviceFingerprint,
      });
      handleOpenChange(false);
    } catch (err) {
      setInstallError(extractErrorInfo(err));
    } finally {
      setInstalling(false);
    }
  };

  return (
    <DialogShell
      open={open}
      onOpenChange={handleOpenChange}
      size="md"
      busy={installing}
    >
      <DialogShellHeader
        title={
          selectedItem
            ? t("apps.market.confirmTitle", { name: selectedItem.name })
            : t("apps.market.title")
        }
        subtitle={selectedItem ? undefined : t("apps.market.subtitle")}
        onClose={() => handleOpenChange(false)}
        busy={installing}
      />
      <DialogShellBody>
        {loading ? (
          <div aria-busy="true" className="flex flex-col gap-2">
            <Skeleton className="h-14 w-full rounded-lg" />
            <Skeleton className="h-14 w-full rounded-lg" />
          </div>
        ) : loadError ? (
          <div
            role="alert"
            className="flex flex-col items-start gap-2 rounded-lg bg-destructive-soft p-3 text-destructive-text"
          >
            <PluginErrorText
              code={loadError.code}
              raw={loadError.raw}
              subject="app"
            />
            <Button
              type="button"
              size="sm"
              variant="outline"
              onClick={() => setReloadTick((n) => n + 1)}
            >
              {t("apps.market.retry")}
            </Button>
          </div>
        ) : selectedItem ? (
          <div className="flex flex-col gap-4 text-xs">
            <div className="flex items-start gap-3">
              <PluginAvatar
                name={selectedItem.name}
                seed={selectedItem.key}
                icon={selectedItem.icon}
                size="md"
              />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-1.5">
                  <span className="font-semibold text-foreground">
                    {selectedItem.name}
                  </span>
                  {selectedItem.version ? (
                    <span className="font-mono text-2xs text-muted-foreground">
                      {selectedItem.version}
                    </span>
                  ) : null}
                  {selectedItem.official ? (
                    <BadgeCheck
                      aria-label={t("apps.market.official")}
                      className="size-3.5 text-primary-text"
                    />
                  ) : (
                    <span className="rounded bg-status-waiting-bg px-1.5 py-0.5 text-3xs text-foreground">
                      {t("apps.market.unreviewed")}
                    </span>
                  )}
                </div>
                {selectedItem.description ? (
                  <p className="mt-1 leading-relaxed text-muted-foreground">
                    {selectedItem.description}
                  </p>
                ) : null}
              </div>
            </div>

            {isWebApp ? (
              <p className="rounded-lg bg-field-fill px-3 py-2 text-2xs leading-relaxed text-muted-foreground">
                {t("apps.market.desktopOnlyHint")}
              </p>
            ) : null}

            <div className="flex flex-col gap-1.5">
              <span className="font-medium text-foreground">
                {t("apps.market.pickDevice")}
              </span>
              {onlineEligibleDevices.length === 0 ? (
                <p role="alert" className="text-xs text-destructive-text">
                  {isWebApp
                    ? t("apps.market.desktopRequired")
                    : t("apps.market.noOnlineDevice")}
                </p>
              ) : (
                <Select
                  value={deviceFingerprint}
                  onValueChange={setPickedDevice}
                >
                  <SelectTrigger
                    size="sm"
                    className="h-8 w-full text-xs"
                    aria-label={t("apps.market.pickDevice")}
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {eligibleDevices.map((device) => (
                      <SelectItem
                        key={device.fingerprint}
                        value={device.fingerprint}
                        disabled={!device.online}
                      >
                        {device.online
                          ? device.name
                          : t("apps.market.deviceOfflineLabel", {
                              name: device.name,
                            })}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
            </div>

            {installError ? (
              <div role="alert" className="text-destructive-text">
                <PluginErrorText
                  code={installError.code}
                  raw={installError.raw}
                  subject="app"
                />
              </div>
            ) : null}
          </div>
        ) : items.length === 0 ? (
          <p className="rounded-lg bg-field-fill px-4 py-10 text-center text-xs text-muted-foreground">
            {t("apps.market.empty")}
          </p>
        ) : (
          <div className="flex flex-col gap-2">
            {items.map((item) => (
              <button
                key={item.id}
                type="button"
                onClick={() => handleSelectItem(item)}
                className="flex w-full cursor-pointer items-center gap-3 rounded-lg bg-field-fill p-3 text-left transition-colors hover:bg-field-fill-hover focus-visible:focus-outline"
              >
                <PluginAvatar
                  name={item.name}
                  seed={item.key}
                  icon={item.icon}
                  size="md"
                />
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-1.5 text-xs font-semibold text-foreground">
                    <span className="truncate">{item.name}</span>
                    {item.official ? (
                      <BadgeCheck
                        aria-label={t("apps.market.official")}
                        className="size-3.5 shrink-0 text-primary-text"
                      />
                    ) : null}
                    <span className="shrink-0 text-3xs font-normal text-muted-foreground">
                      {item.appKind === "web"
                        ? t("apps.market.kindWeb")
                        : t("apps.market.kindProgram")}
                    </span>
                  </span>
                  {item.description ? (
                    <span className="mt-0.5 block truncate text-2xs text-muted-foreground">
                      {item.description}
                    </span>
                  ) : null}
                </span>
                {item.appKind === "web" ? (
                  <Globe
                    className="size-3.5 shrink-0 text-muted-foreground"
                    aria-hidden="true"
                  />
                ) : null}
              </button>
            ))}
          </div>
        )}
      </DialogShellBody>
      <DialogShellFooter>
        {selectedItem ? (
          <>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              disabled={installing}
              onClick={() => handleSelectItem(null)}
            >
              <ArrowLeft className="size-3.5" aria-hidden="true" />
              {t("apps.market.backToCatalog")}
            </Button>
            <DialogShellSubmit
              type="button"
              size="sm"
              busy={installing}
              disabled={!canInstall}
              onClick={() => void handleInstall()}
            >
              {t("apps.market.install")}
            </DialogShellSubmit>
          </>
        ) : (
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => handleOpenChange(false)}
          >
            {t("apps.market.close")}
          </Button>
        )}
      </DialogShellFooter>
    </DialogShell>
  );
}
