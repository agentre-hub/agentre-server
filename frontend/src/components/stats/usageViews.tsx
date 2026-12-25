/**
 * 总览里账号用量的三个视图（Token、账单、单价）：内容与时间控件都来自共享界面包，这里只决定
 * 哪个视图开着。控件要摆在视图之外（顶栏右侧 / 手机内容顶部），所以状态提到这一层。
 *
 * 只有开着的那个视图取数：读一次用量就等于告诉 server「有人在看」，它会去各台机器拉一轮。
 */
import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import { useLocation, useNavigate } from "react-router-dom";

import {
  BillMonthPicker,
  BillView,
  PriceView,
  TokenUsageView,
  UsageNotEnabledNotice,
  UsageRangePicker,
  useBill,
  usePrices,
  useTokenUsage,
  type PriceFocus,
  type UsageDataPort,
  type UsageRange,
} from "@agentre-hub/agentre-ui";

import { useIsMobile } from "@/components/use-is-mobile";
import { useKeptState } from "@/lib/keptState";
import { billPort, pricePort, usagePort } from "@/lib/usagePorts";

export type UsageViewName = "tokens" | "bill" | "prices";

/** Token 视图没开着时的来源：永远没有答复，也不订阅。换回真来源时接着用已有的数字。 */
const IDLE_PORT: UsageDataPort = {
  loadOverview: () => new Promise(() => {}),
};

const PRIVACY_PATH = "/settings?section=privacy";

export function useUsageViews(view: UsageViewName | null) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const location = useLocation();
  // 手机上切到别的页再回来，所选的范围与月份还在；桌面每次从默认开始。
  const isMobile = useIsMobile();
  const range = useKeptState<UsageRange>(
    isMobile ? "overview.usageRange" : null,
    () => "30d",
  );
  const month = useKeptState<string | null>(
    isMobile ? "overview.billMonth" : null,
    () => null,
  );
  const usage = useTokenUsage(view === "tokens" ? usagePort : IDLE_PORT, range);
  const bill = useBill(billPort, view === "bill", month);
  const prices = usePrices(pricePort, view === "prices");

  /** 账单「未定价」带过来的那一行；放在历史记录里，后退与刷新都认得。 */
  const target = (location.state as { priceFocus?: PriceFocus } | null)
    ?.priceFocus;
  const showPrice = useCallback(
    (priceFocus: PriceFocus) =>
      navigate({ search: "?view=prices" }, { state: { priceFocus } }),
    [navigate],
  );

  const notEnabled = (
    <UsageNotEnabledNotice
      message={t("overview.usage.notEnabled.message")}
      action={t("overview.usage.notEnabled.action")}
      onAction={() => navigate(PRIVACY_PATH)}
    />
  );

  if (view === "tokens") {
    return {
      control: <UsageRangePicker usage={usage} />,
      body: <TokenUsageView usage={usage} devices notEnabled={notEnabled} />,
    };
  }
  if (view === "bill") {
    return {
      control: <BillMonthPicker bill={bill} />,
      body: (
        <BillView
          bill={bill}
          devices
          onUnpriced={showPrice}
          notEnabled={notEnabled}
        />
      ),
    };
  }
  return {
    control: null,
    body:
      view === "prices" ? (
        <PriceView
          prices={prices}
          target={target}
          onChanged={() => void bill.refresh()}
        />
      ) : null,
  };
}
