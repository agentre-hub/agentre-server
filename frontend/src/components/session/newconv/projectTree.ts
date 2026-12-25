import type { NewConvProject } from "./types";

/**
 * 把项目树压成一列可渲染的行（父在前、子紧随其后、按 sort_order 再按名字）。
 *
 * 父不存在的节点（父被删了 / 还没同步到）按根处理：树里少一层比整棵树少一枝好。
 */
export function orderProjectTree(
  projects: NewConvProject[],
): { project: NewConvProject; depth: number }[] {
  const byId = new Map(projects.map((p) => [p.sync_id, p]));
  const childrenOf = new Map<string, NewConvProject[]>();
  for (const p of projects) {
    const parent =
      p.parent_sync_id && byId.has(p.parent_sync_id) ? p.parent_sync_id : "";
    const list = childrenOf.get(parent) ?? [];
    list.push(p);
    childrenOf.set(parent, list);
  }
  for (const list of childrenOf.values()) {
    list.sort(
      (a, b) =>
        (a.sort_order ?? 0) - (b.sort_order ?? 0) ||
        a.name.localeCompare(b.name),
    );
  }
  const out: { project: NewConvProject; depth: number }[] = [];
  const seen = new Set<string>();
  const walk = (parent: string, depth: number) => {
    for (const p of childrenOf.get(parent) ?? []) {
      // 成环时停在第二次遇见的那一个：列不全好过挂死。
      if (seen.has(p.sync_id)) continue;
      seen.add(p.sync_id);
      out.push({ project: p, depth });
      walk(p.sync_id, depth + 1);
    }
  };
  walk("", 0);
  return out;
}
