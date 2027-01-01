import { useState } from "react";

import { useAliveEffect } from "@/hooks/use-alive-effect";
import { lazyModule } from "@/lib/lazyModule";

type SessionComposerModule =
  typeof import("@/components/session/SessionComposer");

const composer = lazyModule<SessionComposerModule>(
  () => import("@/components/session/SessionComposer"),
);

/** 趁空闲先取回来（见 `warmPages`）：取不到不报错，真要用时会再取。 */
export const preloadSessionComposer = () =>
  composer.fetch().then(() => undefined);

/**
 * 按需加载输入框那一 chunk。
 *
 * 输入框背后是 TipTap，整块不小，而它有两个入口：会话详情、以及「还没发第一句」
 * 的草稿。两处走同一只 hook，不是各自 `import()` 一遍 —— 同一份模块被两个动态
 * import 引用会被打成两个 chunk。
 *
 * 存的是**模块**而不是组件本身：组件从 hook 里出来会被
 * `react-hooks/static-components` 拦下（它看不出这个身份一旦加载就不再变），
 * 而 `<module.default>` 是成员访问，规则不会误判。
 *
 * `module` 为 null 时由调用方在原位摆 `ComposerFallback`：`failed` 分开「还在路上」与
 * 「没取到」，后者不说的话输入框就凭空不见，用户只能猜。
 */
export function useSessionComposerModule(): {
  module: SessionComposerModule | null;
  failed: boolean;
} {
  const [module, setModule] = useState(composer.current);
  const [failed, setFailed] = useState(false);
  useAliveEffect((alive) => {
    if (composer.current()) return;
    void composer.fetch().then((m) => {
      if (!alive()) return;
      if (m) setModule(m);
      else setFailed(true);
    });
  }, []);
  return { module, failed };
}
