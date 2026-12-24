import { Component, type ErrorInfo, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useLocation } from "react-router-dom";

import AppShell from "@/components/AppShell";
import { ReloadNotice } from "@/components/ReloadNotice";
import { crashDetail } from "@/lib/crashDetail";

interface BoundaryState {
  // 抛出来的可以是任何东西（包括 undefined），所以「出没出错」单独记。
  crashed: boolean;
  error: unknown;
  componentStack: string;
}

const CLEAN: BoundaryState = {
  crashed: false,
  error: null,
  componentStack: "",
};

/**
 * 接住子树的渲染错误，换成 `fallback`。`resetKey` 变了就清掉错误、重新画子树。
 */
class RenderErrorBoundary extends Component<
  {
    resetKey?: string;
    fallback: (detail: string) => ReactNode;
    children: ReactNode;
  },
  BoundaryState
> {
  state: BoundaryState = CLEAN;

  static getDerivedStateFromError(error: unknown): Partial<BoundaryState> {
    return { crashed: true, error };
  }

  componentDidCatch(_error: unknown, info: ErrorInfo) {
    this.setState({ componentStack: info.componentStack ?? "" });
  }

  componentDidUpdate(
    prevProps: Readonly<{ resetKey?: string }>,
    prevState: Readonly<BoundaryState>,
  ) {
    // 只清「换地址之前就在」的错误：刚换过去的这一页自己出错时要留着。
    if (
      this.state.crashed &&
      prevState.crashed &&
      prevProps.resetKey !== this.props.resetKey
    ) {
      this.setState(CLEAN);
    }
  }

  render() {
    const { crashed, error, componentStack } = this.state;
    if (!crashed) return this.props.children;
    return this.props.fallback(crashDetail(error, componentStack));
  }
}

/**
 * 登录后每一页的兜底：外壳由各页自己画，页面一崩外壳也跟着没了，所以这里自己画一份，
 * 导航（手机是底部菜单）还在，内容区说明这一页出错。
 *
 * 去别的地址就恢复。地址只当 `resetKey` 而不当 `key`：几个页面靠换地址不重挂来避免
 * 重拉（App.tsx 的可选段路由）。也不认 history 那一条的 key——手机抽屉打开时会在同一
 * 地址上压一条记号，认它的话一开菜单就又去画那棵会崩的子树，把菜单冲掉。
 */
export function PageErrorBoundary({ children }: { children: ReactNode }) {
  const { t } = useTranslation();
  const { pathname, search } = useLocation();
  return (
    <RenderErrorBoundary
      resetKey={pathname + search}
      fallback={(detail) => (
        <AppShell>
          <ReloadNotice
            title={t("common.crash.pageTitle")}
            body={t("common.crash.pageBody")}
            detail={detail}
          />
        </AppShell>
      )}
    >
      {children}
    </RenderErrorBoundary>
  );
}

/** 最后兜底：登录前的页、或外壳自己崩了。这时什么都不能指望，只说明和重新加载。 */
export function RootErrorBoundary({ children }: { children: ReactNode }) {
  const { t } = useTranslation();
  return (
    <RenderErrorBoundary
      fallback={() => (
        <ReloadNotice
          fullScreen
          title={t("common.crash.appTitle")}
          body={t("common.crash.appBody")}
        />
      )}
    >
      {children}
    </RenderErrorBoundary>
  );
}
