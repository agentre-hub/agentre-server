import { SECTION_LABEL_KEYS, SECTIONS, type Section } from "./settings/schema";

/** 一条审计记录里，显示「对象」要用到的那几样。 */
export interface AuditObjectSource {
  action: string;
  object: { name: string };
  detail: unknown;
}

function isSection(value: string): value is Section {
  return (SECTIONS as readonly string[]).includes(value);
}

/**
 * 审计记录的对象名。设置变更的对象是设置分节 id（如 `network`）：分节优先取详情里
 * 存下的那个，没有就用对象名；认得的分节显示设置页里的分节名，认不出来原样显示 id。
 * 审计页与概览的「最近操作」共用这一份，同一条记录在两处不会显示成两样。
 */
export function auditObjectLabel(
  t: (key: string) => string,
  item: AuditObjectSource,
): string {
  if (item.action !== "update_settings") return item.object.name;
  const detail = item.detail;
  let section = item.object.name;
  if (detail && typeof detail === "object" && !Array.isArray(detail)) {
    const stored = (detail as Record<string, unknown>).section;
    if (typeof stored === "string" && stored !== "") section = stored;
  }
  return isSection(section) ? t(SECTION_LABEL_KEYS[section]) : section;
}
