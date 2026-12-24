import type { PluginTakeoverView } from "@agentre-hub/agentre-ui";

import {
  PLUGIN_UI_API_VERSION,
  type WirePluginManifestUI,
  type WirePluginUIClaim,
} from "@/lib/pluginsPortServerInstall";

/** 账号里一个插件的定义中与「内容由谁显示」有关的部分。 */
export interface PluginUIRow {
  sync_id: string;
  payload: {
    name: string;
    enabled: boolean;
    /** 用户最近一次安装或启用它的时间；没人选择过的预装插件没有。 */
    claimed_at?: number;
    manifest?: { ui?: WirePluginManifestUI };
  };
}

type Owners = Map<string, PluginUIRow>;

const claimKey = (c: WirePluginUIClaim) =>
  `${c.placement}:${c.name.toLowerCase()}`;

const runnable = (ui?: WirePluginManifestUI) =>
  Boolean(ui && ui.api <= PLUGIN_UI_API_VERSION && ui.entry?.sha256);

/**
 * 每一项内容归最近一次选择的插件，时间相同时取同步标识靠前的。与 Go 侧的
 * `syncwire.ResolvePluginUIOwners` 是同一条规则，两边要一起改。
 */
function resolveOwners(rows: Iterable<PluginUIRow>): Owners {
  const ranked = [...rows]
    .filter((r) => r.payload.enabled && runnable(r.payload.manifest?.ui))
    .sort(
      (a, b) =>
        (b.payload.claimed_at ?? 0) - (a.payload.claimed_at ?? 0) ||
        (a.sync_id < b.sync_id ? -1 : 1),
    );
  const owners: Owners = new Map();
  for (const row of ranked) {
    for (const claim of row.payload.manifest?.ui?.claims ?? []) {
      const key = claimKey(claim);
      if (!owners.has(key)) owners.set(key, row);
    }
  }
  return owners;
}

function heldByOthers(
  owners: Owners,
  selfId: string,
  claims: readonly WirePluginUIClaim[],
): PluginTakeoverView[] | undefined {
  const out = new Map<string, PluginTakeoverView>();
  for (const { placement, name } of claims) {
    const owner = owners.get(claimKey({ placement, name }));
    if (!owner || owner.sync_id === selfId) continue;
    const view = out.get(owner.sync_id) ?? {
      syncId: owner.sync_id,
      name: owner.payload.name,
      claims: [],
    };
    view.claims.push({ placement, name });
    out.set(owner.sync_id, view);
  }
  if (out.size === 0) return undefined;
  return [...out.values()].sort((a, b) => (a.syncId < b.syncId ? -1 : 1));
}

/** `row` 启用着、但此刻由别的插件显示的内容。 */
export function uiShownByOthers(
  row: PluginUIRow,
  rows: Iterable<PluginUIRow>,
): PluginTakeoverView[] | undefined {
  const ui = row.payload.manifest?.ui;
  if (!row.payload.enabled || !ui || ui.api > PLUGIN_UI_API_VERSION) {
    return undefined;
  }
  return heldByOthers(resolveOwners(rows), row.sync_id, ui.claims ?? []);
}

/**
 * 装上 `ui`（给出 `installed` 时是把它更新成 `ui`）之后改由它显示、现在由别的插件显示的内容。
 * 新装的就是最近一次选择的；更新沿用原来的时间，停用着的更新后什么也不显示。
 */
export function uiTakeovers(
  ui: WirePluginManifestUI | undefined,
  rows: Iterable<PluginUIRow>,
  installed?: PluginUIRow,
): PluginTakeoverView[] | undefined {
  if (!ui || (installed && !installed.payload.enabled)) return undefined;
  const before = [...rows];
  const candidate: PluginUIRow = {
    sync_id: installed?.sync_id ?? "",
    payload: {
      name: "",
      enabled: true,
      claimed_at: installed ? installed.payload.claimed_at : Infinity,
      manifest: { ui },
    },
  };
  const after = resolveOwners([
    ...before.filter((r) => r.sync_id !== candidate.sync_id),
    candidate,
  ]);
  const gained = (ui.claims ?? []).filter(
    (c) => after.get(claimKey(c)) === candidate,
  );
  return heldByOthers(resolveOwners(before), candidate.sync_id, gained);
}
