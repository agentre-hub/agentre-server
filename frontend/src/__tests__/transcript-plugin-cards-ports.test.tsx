import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import {
  SurfaceRegistry,
  type SurfaceDraftsPort,
  type SurfacePlugin,
  type SurfacesPort,
  type TranscriptMessage,
} from "@agentre-hub/agentre-ui";

import Transcript from "@/components/session/Transcript";
import { pluginSettingsPath } from "@/lib/pluginRoutes";
import { createServerTranscriptPorts } from "@/lib/transcriptPorts";

import "@/i18n";

function pluginApprovalMessage(
  offers: ("once" | "session" | "always" | "deny")[],
): TranscriptMessage {
  return {
    id: 1,
    sessionId: 1,
    role: "assistant",
    blocks: [
      {
        type: "tool_approval",
        toolApproval: {
          toolKey: "plugin",
          requestId: "req-plug-1",
          toolName: "create_issue",
          toolInput: { title: "Fix bug" },
          status: "pending",
          pluginSyncId: "plg-github",
          pluginName: "GitHub",
          offers,
        },
      },
    ],
    model: "",
    promptTokens: 0,
    completionTokens: 0,
    cachedTokens: 0,
    cacheCreationTokens: 0,
    reasoningTokens: 0,
    totalInputTokens: 0,
    durationMs: 0,
    errorText: "",
    seq: 1,
    createtime: 0,
  };
}

describe("createServerTranscriptPorts 新端口与四选审批", () => {
  it.each([
    ["Allow", true, "once"],
    ["Always Allow This Session", true, "session"],
    ["Always Allow", true, "always"],
    ["Reject", false, "deny"],
  ] as const)(
    "给定插件四选审批卡，当点「%s」，则把 allow=%s 与 decision=%s 传给 submitToolApproval",
    async (label, allow, decision) => {
      const submitToolApproval = vi.fn().mockResolvedValue(undefined);
      render(
        <Transcript
          messages={[
            pluginApprovalMessage(["once", "session", "always", "deny"]),
          ]}
          sessionId={1}
          ports={createServerTranscriptPorts({
            submitToolPermission: vi.fn(),
            submitAnswer: vi.fn(),
            submitToolApproval,
          })}
        />,
      );

      fireEvent.click(screen.getByRole("button", { name: label }));

      await waitFor(() => expect(submitToolApproval).toHaveBeenCalledTimes(1));
      expect(submitToolApproval.mock.calls[0][0]).toMatchObject({
        requestId: "req-plug-1",
        allow,
        decision,
      });
    },
  );

  it("按能力探测装配界面插件与插件页面可选端口：提供则挂上，省略则缺席", async () => {
    const bare = createServerTranscriptPorts({
      submitToolPermission: vi.fn(),
      submitAnswer: vi.fn(),
      submitToolApproval: vi.fn(),
    });
    expect(bare.surfaces).toBeUndefined();
    expect(bare.surfaceDrafts).toBeUndefined();
    expect(bare.fillComposer).toBeUndefined();
    expect(bare.callPluginPage).toBeUndefined();
    expect(bare.openPluginSettings).toBeUndefined();

    const surfaces: SurfacesPort = {
      registry: {
        getSnapshot: () => SurfaceRegistry.empty<SurfacePlugin>(),
        subscribe: () => () => {},
      },
      loadFile: vi.fn().mockResolvedValue(new ArrayBuffer(0)),
    };
    const surfaceDrafts: SurfaceDraftsPort = {
      load: vi.fn().mockReturnValue({ tb: 8 }),
      save: vi.fn(),
    };
    const fillComposer = vi.fn();
    const callPluginPage = vi
      .fn()
      .mockResolvedValue({ resultJson: { ok: true }, isError: false });
    const openPluginSettings = vi.fn();

    const full = createServerTranscriptPorts({
      submitToolPermission: vi.fn(),
      submitAnswer: vi.fn(),
      submitToolApproval: vi.fn(),
      surfaces,
      surfaceDrafts,
      fillComposer,
      callPluginPage,
      openPluginSettings,
    });

    expect(full.surfaces).toBe(surfaces);
    expect(full.surfaceDrafts).toBe(surfaceDrafts);

    full.fillComposer!({ text: "SELECT 1", source: "DB" });
    expect(fillComposer).toHaveBeenCalledWith({
      text: "SELECT 1",
      source: "DB",
    });

    await expect(
      full.callPluginPage!({
        sessionId: 1,
        pluginSyncId: "plg-1",
        callId: "c-1",
        tool: "query",
        arguments: { sql: "SELECT 1" },
      }),
    ).resolves.toEqual({ resultJson: { ok: true }, isError: false });

    full.openPluginSettings!("plg-1");
    expect(openPluginSettings).toHaveBeenCalledWith("plg-1");
  });

  it("callPluginPage 失败时错误冒泡给调用方", async () => {
    const ports = createServerTranscriptPorts({
      submitToolPermission: vi.fn(),
      submitAnswer: vi.fn(),
      submitToolApproval: vi.fn(),
      callPluginPage: vi.fn().mockRejectedValue(new Error("tool off")),
    });

    await expect(
      ports.callPluginPage!({
        sessionId: 1,
        pluginSyncId: "plg-1",
        callId: "c-1",
        tool: "query",
        arguments: {},
      }),
    ).rejects.toThrow("tool off");
  });
});

describe("pluginSettingsPath", () => {
  it("拼接并编码插件设置页路径，空串退回 /plugins", () => {
    expect(pluginSettingsPath("plg-github")).toBe("/plugins/plg-github");
    expect(pluginSettingsPath("plg/a b")).toBe("/plugins/plg%2Fa%20b");
    expect(pluginSettingsPath("   ")).toBe("/plugins");
  });
});
