/** 详情里带的组件栈行数：够看出是哪个组件，又不把错误块撑满（与桌面端崩溃页一致）。 */
const COMPONENT_STACK_LINES = 6;

function describeError(error: unknown): string {
  if (error instanceof Error) return `${error.name}: ${error.message}`;
  return String(error);
}

/** 渲染错误整理成可展开详情里的那几行：错误本身，加上最靠近出错处的几层组件。 */
export function crashDetail(error: unknown, componentStack: string): string {
  const frames = componentStack
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean)
    .slice(0, COMPONENT_STACK_LINES)
    .map((line) => `    ${line}`);
  return [describeError(error), ...frames].join("\n");
}
