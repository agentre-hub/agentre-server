import { statusConfig, type AgentStatus, cn } from "@agentre-hub/agentre-ui";

/**
 * 状态标记。
 *
 * 形状：圆角胶囊 = 装饰点 + 文案。文案永远是可见文本节点——颜色不是状态的
 * 唯一表达。
 *
 * 类名**取自共享包的 `statusConfig`**，本站不留第二份映射。点的颜色不能当文字颜色用：
 * 浅色下 running 的 #10b981 压 #ecfdf5 是 2.41:1、waiting 的 #f59e0b 压
 * #fffbeb 是 2.07:1，都低于 WCAG AA 正文的 4.5:1；`--status-*-text` 这一档
 * token 存在的全部理由就是「在 `-bg` 上当文字用」（5.21 / 4.84）。
 * 深色下 `-text` 与基色同值，这类错只在浅色里显形。
 *
 * 点与文字**刻意不同色**：点用 `dotClassName`（亮色信号），文字用
 * `pillClassName` 里的深色；点不能写 `bg-current`，那会跟着文字一起深。
 */
export type StatusTone = AgentStatus;

export function StatusMark({
  tone,
  label,
  testId,
}: {
  tone: StatusTone;
  /** 状态文案（页面经 t() 传入，组件不持有任何产品文案）。 */
  label: string;
  testId?: string;
}) {
  return (
    <span
      data-testid={testId}
      className={cn(
        "inline-flex items-center gap-1.5 rounded-full px-2.5 py-[5px]",
        statusConfig[tone].pillClassName,
      )}
    >
      <span
        aria-hidden="true"
        className={cn("size-1.5 rounded-full", statusConfig[tone].dotClassName)}
      />
      <span className="text-xs font-semibold">{label}</span>
    </span>
  );
}
