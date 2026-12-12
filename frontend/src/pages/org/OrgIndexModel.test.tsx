import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";

import i18n from "@/i18n";

import { buildOrgModels } from "./adapter";
import { OrgIndexPanel } from "./OrgIndexPanel";
import type { OrgAgentItem, OrgChartResponse } from "./types";

function makeAgent(overrides: Partial<OrgAgentItem>): OrgAgentItem {
  return {
    sync_id: "agent-1",
    name: "Alice",
    department_sync_id: "dept-1",
    sort_order: 0,
    engine: { exec_constraint: { mode: "any" } },
    effective_engine: { sync_id: "ep-1", name: "标准", runtime: "claudecode" },
    engine_source: "member",
    inherited_engine: { sync_id: "ep-1", name: "标准", runtime: "claudecode" },
    engine_follows: false,
    ...overrides,
  };
}

describe("组织索引行尾型号（规格 2026-12-10）", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("zh-CN");
  });

  it("覆盖适用时行尾显示「引擎名 · 型号」，CLI 默认显示「CLI 默认」，不适用或无覆盖时不带型号", () => {
    const chart: OrgChartResponse = {
      departments: [
        {
          sync_id: "dept-1",
          name: "Engineering",
          sort_order: 0,
          inherited_engine: {
            sync_id: "ep-1",
            name: "标准",
            runtime: "claudecode",
          },
        },
      ],
      agents: [
        makeAgent({
          sync_id: "a-prov",
          name: "Alice",
          engine: {
            engine_profile_sync_id: "ep-1",
            exec_constraint: { mode: "any" },
            model_override: {
              source: "provider",
              provider_key: "prov-1",
              model_key: "mk-sonnet",
            },
          },
          model_override_applicable: true,
          effective_model: {
            provider_key: "prov-1",
            model_key: "mk-sonnet",
            model_name: "Sonnet 4.5",
          },
        }),
        makeAgent({
          sync_id: "a-cli-fixed",
          name: "Bob",
          effective_engine: {
            sync_id: "ep-cli",
            name: "本机 Claude",
            runtime: "claudecode",
          },
          engine: {
            engine_profile_sync_id: "ep-cli",
            exec_constraint: { mode: "any" },
            model_override: {
              source: "cli",
              runtime: "claudecode",
              cli_model: "claude-opus-4-7",
            },
          },
          model_override_applicable: true,
          effective_model: { cli_model: "claude-opus-4-7" },
        }),
        makeAgent({
          sync_id: "a-cli-default",
          name: "Cara",
          effective_engine: {
            sync_id: "ep-cli",
            name: "本机 Claude",
            runtime: "claudecode",
          },
          engine: {
            engine_profile_sync_id: "ep-cli",
            exec_constraint: { mode: "any" },
            model_override: {
              source: "cli",
              runtime: "claudecode",
              cli_model: "",
            },
          },
          model_override_applicable: true,
          effective_model: { cli_model: "" },
        }),
        makeAgent({
          sync_id: "a-inapplicable",
          name: "Dan",
          engine: {
            engine_profile_sync_id: "ep-1",
            exec_constraint: { mode: "any" },
            model_override: {
              source: "provider",
              provider_key: "prov-other",
              model_key: "mk-x",
            },
          },
          model_override_applicable: false,
          effective_model: {
            provider_key: "prov-1",
            model_key: "mk-sonnet",
            model_name: "Sonnet 4.5",
          },
        }),
      ],
    };

    const models = buildOrgModels(chart);
    render(
      <ThemeProvider>
        <MemoryRouter>
          <OrgIndexPanel
            departments={models.departments}
            agents={models.agents}
            engineProfiles={[]}
            roster={[]}
            agentBySync={models.agentBySync}
            maps={models.maps}
            selection={null}
            onSelect={vi.fn()}
            isMobile={false}
            onCreateDepartment={vi.fn()}
            onCreateAgent={vi.fn()}
          />
        </MemoryRouter>
      </ThemeProvider>,
    );

    expect(screen.getByText("Alice").closest("button")?.textContent).toContain(
      "标准 · Sonnet 4.5",
    );
    expect(screen.getByText("Bob").closest("button")?.textContent).toContain(
      "本机 Claude · claude-opus-4-7",
    );
    expect(screen.getByText("Cara").closest("button")?.textContent).toContain(
      "本机 Claude · CLI 默认",
    );
    const danRow = screen.getByText("Dan").closest("button");
    expect(danRow?.textContent).toContain("标准");
    expect(danRow?.textContent).not.toContain("Sonnet 4.5");
  });

  it("适配层把行尾引擎交给共享行：CLI 默认 = 型号空串 + modelSource cli，供应商 / CLI 型号带 modelSource，无适用覆盖不带型号", () => {
    const cliEngine = (cli_model: string) => ({
      engine_profile_sync_id: "ep-cli",
      exec_constraint: { mode: "any" as const },
      model_override: {
        source: "cli" as const,
        runtime: "claudecode",
        cli_model,
      },
    });
    const models = buildOrgModels({
      departments: [
        {
          sync_id: "dept-1",
          name: "Engineering",
          sort_order: 0,
          inherited_engine: {
            sync_id: "ep-1",
            name: "标准",
            runtime: "claudecode",
          },
        },
      ],
      agents: [
        makeAgent({
          sync_id: "a-def",
          name: "Cara",
          engine: cliEngine(""),
          model_override_applicable: true,
          effective_model: { cli_model: "" },
        }),
        makeAgent({
          sync_id: "a-opus",
          name: "Bob",
          engine: cliEngine("opus"),
          model_override_applicable: true,
          effective_model: { cli_model: "opus" },
        }),
        makeAgent({ sync_id: "a-none", name: "Dan" }),
      ],
    });
    const engineOf = (name: string) =>
      models.agents.find((a) => a.name === name)?.engine;
    expect(engineOf("Cara")).toEqual({
      name: "标准",
      model: "",
      modelSource: "cli",
    });
    expect(engineOf("Bob")).toEqual({
      name: "标准",
      model: "opus",
      modelSource: "cli",
    });
    expect(engineOf("Dan")).toEqual({ name: "标准" });
  });
});
