import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import Transcript from "@/components/session/Transcript";
import {
  clearAllCardDrafts,
  loadCardDraft,
  saveCardDraft,
} from "@/lib/cardDrafts";
import { pluginSettingsPath } from "@/lib/pluginRoutes";
import { createServerTranscriptPorts } from "@/lib/transcriptPorts";
import type { TranscriptMessage } from "@agentre-hub/agentre-ui";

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

  it("按能力探测装配六个新增可选端口：提供则挂上，省略则缺席", async () => {
    const bare = createServerTranscriptPorts({
      submitToolPermission: vi.fn(),
      submitAnswer: vi.fn(),
      submitToolApproval: vi.fn(),
    });
    expect(bare.sendCardAnswer).toBeUndefined();
    expect(bare.fillComposer).toBeUndefined();
    expect(bare.loadCardDraft).toBeUndefined();
    expect(bare.saveCardDraft).toBeUndefined();
    expect(bare.callPluginPage).toBeUndefined();
    expect(bare.openPluginSettings).toBeUndefined();

    const sendCardAnswer = vi.fn().mockResolvedValue(undefined);
    const fillComposer = vi.fn();
    const loadCardDraftPort = vi.fn().mockReturnValue({ tb: 8 });
    const saveCardDraftPort = vi.fn();
    const callPluginPage = vi
      .fn()
      .mockResolvedValue({ resultJson: { ok: true }, isError: false });
    const openPluginSettings = vi.fn();

    const full = createServerTranscriptPorts({
      submitToolPermission: vi.fn(),
      submitAnswer: vi.fn(),
      submitToolApproval: vi.fn(),
      sendCardAnswer,
      fillComposer,
      loadCardDraft: loadCardDraftPort,
      saveCardDraft: saveCardDraftPort,
      callPluginPage,
      openPluginSettings,
    });

    await full.sendCardAnswer!({
      digest: "d1",
      index: 0,
      action: "submit",
      values: { tb: 8 },
      text: "存储换算：8 TB",
    });
    expect(sendCardAnswer).toHaveBeenCalledWith({
      digest: "d1",
      index: 0,
      action: "submit",
      values: { tb: 8 },
      text: "存储换算：8 TB",
    });

    full.fillComposer!({ text: "SELECT 1", source: "DB" });
    expect(fillComposer).toHaveBeenCalledWith({
      text: "SELECT 1",
      source: "DB",
    });

    expect(full.loadCardDraft!("k1")).toEqual({ tb: 8 });
    full.saveCardDraft!("k1", { tb: 12 });
    expect(saveCardDraftPort).toHaveBeenCalledWith("k1", { tb: 12 });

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

  it("sendCardAnswer 与 callPluginPage 失败时错误冒泡给调用方", async () => {
    const ports = createServerTranscriptPorts({
      submitToolPermission: vi.fn(),
      submitAnswer: vi.fn(),
      submitToolApproval: vi.fn(),
      sendCardAnswer: vi.fn().mockRejectedValue(new Error("offline")),
      callPluginPage: vi.fn().mockRejectedValue(new Error("tool off")),
    });

    await expect(
      ports.sendCardAnswer!({
        digest: "d1",
        index: 0,
        action: "submit",
        values: {},
        text: "go",
      }),
    ).rejects.toThrow("offline");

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

describe("cardDrafts 本机草稿（localStorage）", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it("按会话隔离读写草稿，并在传 null 或空对象时清除", () => {
    const cardKey = "card-draft:1:10:abc:0";
    saveCardDraft("conv-a", cardKey, { tb: 8, region: "us" });
    saveCardDraft("conv-b", cardKey, { tb: 32 });

    expect(loadCardDraft("conv-a", cardKey)).toEqual({ tb: 8, region: "us" });
    expect(loadCardDraft("conv-b", cardKey)).toEqual({ tb: 32 });

    saveCardDraft("conv-a", cardKey, null);
    expect(loadCardDraft("conv-a", cardKey)).toBeUndefined();
    expect(loadCardDraft("conv-b", cardKey)).toEqual({ tb: 32 });

    saveCardDraft("conv-b", cardKey, {});
    expect(loadCardDraft("conv-b", cardKey)).toBeUndefined();
  });

  it("坏 JSON、非对象或存储异常时返回 undefined 且不抛错", () => {
    const cardKey = "card-draft:1:10:bad:0";
    localStorage.setItem(`agentre:card-draft:conv-a:${cardKey}`, "{broken");
    expect(loadCardDraft("conv-a", cardKey)).toBeUndefined();

    localStorage.setItem(`agentre:card-draft:conv-a:${cardKey}`, "[1,2]");
    expect(loadCardDraft("conv-a", cardKey)).toBeUndefined();

    const getItemSpy = vi
      .spyOn(Storage.prototype, "getItem")
      .mockImplementation(() => {
        throw new Error("SecurityError");
      });
    const setItemSpy = vi
      .spyOn(Storage.prototype, "setItem")
      .mockImplementation(() => {
        throw new Error("QuotaExceededError");
      });
    try {
      expect(loadCardDraft("conv-a", cardKey)).toBeUndefined();
      expect(() => saveCardDraft("conv-a", cardKey, { a: 1 })).not.toThrow();
    } finally {
      getItemSpy.mockRestore();
      setItemSpy.mockRestore();
    }
  });

  it("clearAllCardDrafts 只清卡片草稿，保留其他本机键", () => {
    localStorage.setItem("theme", "dark");
    saveCardDraft("conv-a", "card-draft:1:1:x:0", { a: 1 });
    saveCardDraft("conv-b", "card-draft:1:2:y:0", { b: 2 });

    clearAllCardDrafts();

    expect(loadCardDraft("conv-a", "card-draft:1:1:x:0")).toBeUndefined();
    expect(loadCardDraft("conv-b", "card-draft:1:2:y:0")).toBeUndefined();
    expect(localStorage.getItem("theme")).toBe("dark");
  });
});

describe("pluginSettingsPath", () => {
  it("拼接并编码插件设置页路径，空串退回 /plugins", () => {
    expect(pluginSettingsPath("plg-github")).toBe("/plugins/plg-github");
    expect(pluginSettingsPath("plg/a b")).toBe("/plugins/plg%2Fa%20b");
    expect(pluginSettingsPath("   ")).toBe("/plugins");
  });
});
