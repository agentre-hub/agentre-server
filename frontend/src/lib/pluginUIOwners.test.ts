import { describe, expect, it } from "vitest";

import {
  uiShownByOthers,
  uiTakeovers,
  type PluginUIRow,
} from "@/lib/pluginUIOwners";
import { PLUGIN_UI_API_VERSION } from "@/lib/pluginsPortServerInstall";

const ui = (claims: string[], api = PLUGIN_UI_API_VERSION, sha256 = "aa") => ({
  api,
  entry: { path: "ui/index.html", sha256, size: 1 },
  claims: claims.map((c) => {
    const [placement, name] = c.split(":");
    return { placement, name };
  }),
});

const row = (
  id: string,
  claimedAt: number | undefined,
  claims: string[],
  overrides: { enabled?: boolean; ui?: ReturnType<typeof ui> } = {},
): PluginUIRow => ({
  sync_id: id,
  payload: {
    name: id.toUpperCase(),
    enabled: overrides.enabled ?? true,
    claimed_at: claimedAt,
    manifest: { ui: overrides.ui ?? ui(claims) },
  },
});

const takeover = (id: string, ...claims: string[]) => ({
  syncId: id,
  name: id.toUpperCase(),
  claims: ui(claims).claims,
});

// 与 pkg/syncwire 的 ResolvePluginUIOwners、PluginUITakeovers 同一套规则。
describe("who shows a plugin's content", () => {
  it("gives each claim to the latest choice and leaves the rest where it was", () => {
    const both = row("both", 5, ["tag:ink", "tag:quill"]);
    const one = row("one", 9, ["tag:quill"]);
    expect(uiShownByOthers(both, [both, one])).toEqual([
      takeover("one", "tag:quill"),
    ]);
    expect(uiShownByOthers(one, [both, one])).toBeUndefined();
  });

  it("puts a plugin nobody chose last, and breaks ties by the lower sync id", () => {
    const preset = row("a-preset", undefined, ["tag:quill"]);
    const b = row("b", 3, ["tag:quill"]);
    const c = row("c", 3, ["tag:quill"]);
    const rows = [c, preset, b];
    expect(uiShownByOthers(preset, rows)).toEqual([takeover("b", "tag:quill")]);
    expect(uiShownByOthers(c, rows)).toEqual([takeover("b", "tag:quill")]);
    expect(uiShownByOthers(b, rows)).toBeUndefined();
  });

  it("compares names without case, and keeps placements apart", () => {
    const upper = row("upper", 1, ["fence:Mermaid", "tag:chart"]);
    const lower = row("lower", 2, ["fence:mermaid", "fence:chart"]);
    expect(uiShownByOthers(upper, [upper, lower])).toEqual([
      takeover("lower", "fence:Mermaid"),
    ]);
  });

  it("ignores plugins that are off, need a newer Agentre or have no interface file", () => {
    const mine = row("mine", 1, ["tag:quill"]);
    const quill = ["tag:quill"];
    const rows = [
      mine,
      row("off", 9, quill, { enabled: false }),
      row("newer", 9, quill, { ui: ui(quill, PLUGIN_UI_API_VERSION + 1) }),
      row("empty", 9, quill, { ui: ui(quill, PLUGIN_UI_API_VERSION, "") }),
    ];
    expect(uiShownByOthers(mine, rows)).toBeUndefined();
    for (const other of rows.slice(1)) {
      expect(uiShownByOthers(other, rows)).toEqual(
        other.sync_id === "empty" ? [takeover("mine", "tag:quill")] : undefined,
      );
    }
  });
});

describe("what installing or updating would take over", () => {
  it("lists for a new plugin everything it claims that someone shows now", () => {
    const rows = [
      row("later", Date.now() + 60_000, ["tag:quill"]),
      row("other", 1, ["fence:spark", "tag:quill"]),
    ];
    expect(
      uiTakeovers(ui(["fence:spark", "tag:new", "tag:quill"]), rows),
    ).toEqual([
      takeover("later", "tag:quill"),
      takeover("other", "fence:spark"),
    ]);
    expect(uiTakeovers(ui(["tag:new"]), rows)).toBeUndefined();
    expect(
      uiTakeovers(ui(["tag:quill"], PLUGIN_UI_API_VERSION + 1), rows),
    ).toBeUndefined();
    expect(uiTakeovers(undefined, rows)).toBeUndefined();
  });

  it("keeps the time of an installed plugin, so an update takes nothing from a later choice", () => {
    const mine = row("mine", 5, ["tag:blot"]);
    const rows = [
      mine,
      row("earlier", 2, ["tag:ink"]),
      row("later", 9, ["tag:quill"]),
    ];
    const next = ui(["tag:blot", "tag:ink", "tag:quill"]);
    expect(uiTakeovers(next, rows, mine)).toEqual([
      takeover("earlier", "tag:ink"),
    ]);
    const off = row("mine", 5, ["tag:blot"], { enabled: false });
    expect(uiTakeovers(next, [off, ...rows.slice(1)], off)).toBeUndefined();
  });
});
