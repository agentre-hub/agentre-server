import { useCallback } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import { ArrowRightLeft, KeyRound } from "lucide-react";

import {
  SegmentedControl,
  SegmentedControlItem,
  cn,
} from "@agentre-hub/agentre-ui";

import { useIsMobile } from "@/components/use-is-mobile";

import AdminShell from "./AdminShell";
import PortForwardsPanel from "./connections/PortForwardsPanel";
import TokensPanel from "./connections/TokensPanel";

const TABS = ["forwards", "tokens"] as const;
type Tab = (typeof TABS)[number];

const TAB_LABEL_KEYS: Record<Tab, string> = {
  forwards: "adminConnections.tabs.forwards",
  tokens: "adminConnections.tabs.tokens",
};

function readTab(raw: string | null): Tab {
  return raw === "tokens" ? "tokens" : "forwards";
}

function readPage(raw: string | null): number {
  const page = Number(raw);
  return Number.isInteger(page) && page > 0 ? page : 1;
}

/**
 * 连接（规格「连接」）：服务端真记着的两样东西——端口转发链接与个人令牌。中继客户端
 * 连接只在各副本内存里，没有这张表，所以不在这里。
 *
 * 选中的页签与页号都在地址栏：刷新、分享链接都停在同一页。换页签回到第一页（两张表
 * 的分页互不相干）。
 */
export default function Connections() {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const [params, setParams] = useSearchParams();
  const tab = readTab(params.get("tab"));
  const page = readPage(params.get("page"));

  const selectTab = useCallback(
    (next: string) => {
      setParams(
        (prev) => {
          const merged = new URLSearchParams(prev);
          merged.set("tab", next);
          // 两张表各翻各的：换页签回第一页。
          merged.delete("page");
          return merged;
        },
        { replace: true },
      );
    },
    [setParams],
  );

  const selectPage = useCallback(
    (next: number) => {
      setParams(
        (prev) => {
          const merged = new URLSearchParams(prev);
          if (next > 1) merged.set("page", String(next));
          else merged.delete("page");
          return merged;
        },
        { replace: true },
      );
    },
    [setParams],
  );

  const Icons: Record<Tab, typeof ArrowRightLeft> = {
    forwards: ArrowRightLeft,
    tokens: KeyRound,
  };

  return (
    <AdminShell title={t("adminConnections.title")}>
      <div className="mx-auto flex w-full max-w-[1200px] flex-col gap-4">
        <SegmentedControl
          aria-label={t("adminConnections.tabs.label")}
          value={tab}
          onValueChange={selectTab}
          className={cn("self-start", isMobile && "flex-wrap")}
        >
          {TABS.map((item) => {
            const Icon = Icons[item];
            return (
              <SegmentedControlItem key={item} value={item}>
                <Icon className="size-3.5" aria-hidden="true" />
                {t(TAB_LABEL_KEYS[item])}
              </SegmentedControlItem>
            );
          })}
        </SegmentedControl>

        <section role="tabpanel" aria-label={t(TAB_LABEL_KEYS[tab])}>
          {tab === "forwards" ? (
            <PortForwardsPanel page={page} onPage={selectPage} />
          ) : (
            <TokensPanel page={page} onPage={selectPage} />
          )}
        </section>
      </div>
    </AdminShell>
  );
}
