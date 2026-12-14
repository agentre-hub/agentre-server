import {
  render,
  renderHook,
  act,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

import SessionIndex from "@/components/session/SessionIndex";
import {
  mirrorRowToSummary,
  type MirrorSessionItem,
} from "@/components/session/sessionMirror";
import i18n from "@/i18n";
import type { DeviceItem } from "@/lib/devices";
import {
  toMachineRow,
  toMirrorRow,
  type MirrorIndexRow,
} from "@/pages/chat/chatRows";
import { useSessionIndex } from "@/pages/chat/useSessionIndex";

const apiMock = vi.fn();
vi.mock("@/lib/api", () => ({
  api: (...args: unknown[]) => apiMock(...args),
}));

vi.mock("@/hooks/use-account-channel", () => ({
  useAccountChannel: () => {},
}));

vi.mock("@/hooks/use-retry-on-recovery", () => ({
  useRetryOnRecovery: () => {},
}));

const devices: DeviceItem[] = [
  {
    id: 20,
    name: "workstation",
    display_name: "",
    fingerprint: "fp-a",
    kind: "agentred",
    platform: "linux",
    version: "0.1.0",
    status: 1,
    online: true,
    last_seen_at: 0,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "",
    daemon_build_known: false,
  },
];

const devicesByFp = new Map(devices.map((d) => [d.fingerprint, d]));
const identityT = (key: string) => key;

beforeEach(async () => {
  apiMock.mockReset();
  localStorage.clear();
  await i18n.changeLanguage("zh-CN");
});

describe("会话来源透传与渲染", () => {
  it("mirrorRowToSummary 原样携带合法 origin，人发起时省略", () => {
    const base: MirrorSessionItem = {
      conversation_id: "conv-1",
      peer_fingerprint: "fp-a",
      device_fingerprint: "fp-a",
      title: "巡检状态",
    };

    const withApp = mirrorRowToSummary({
      ...base,
      origin: { kind: "app", name: "状态面板" },
    });
    expect(withApp.origin).toEqual({
      kind: "app",
      name: "状态面板",
      person: "",
    });

    const withPlugin = mirrorRowToSummary({
      ...base,
      origin: { kind: "plugin", name: "Telegram", person: "小明" },
    });
    expect(withPlugin.origin).toEqual({
      kind: "plugin",
      name: "Telegram",
      person: "小明",
    });

    const human = mirrorRowToSummary(base);
    expect(human.origin).toBeUndefined();
  });

  it("toMirrorRow 与 toMachineRow 携带应用/插件来源，人发起与非法值置空", () => {
    const mirrorApp = toMirrorRow(
      {
        conversation_id: "conv-app",
        peer_fingerprint: "fp-a",
        device_fingerprint: "fp-a",
        title: "状态巡检",
        origin: { kind: "app", name: "状态面板" },
      },
      devicesByFp,
      identityT,
    );
    expect(mirrorApp.origin).toEqual({ kind: "app", name: "状态面板" });

    const mirrorPlugin = toMirrorRow(
      {
        conversation_id: "conv-plugin",
        peer_fingerprint: "fp-a",
        device_fingerprint: "fp-a",
        title: "群里提问",
        origin: { kind: "plugin", name: "Telegram", person: "小明" },
      },
      devicesByFp,
      identityT,
    );
    expect(mirrorPlugin.origin).toEqual({
      kind: "plugin",
      name: "Telegram",
      person: "小明",
    });

    const mirrorHuman = toMirrorRow(
      {
        conversation_id: "conv-human",
        peer_fingerprint: "fp-a",
        device_fingerprint: "fp-a",
        title: "直接对话",
      },
      devicesByFp,
      identityT,
    );
    expect(mirrorHuman.origin).toBeUndefined();

    const machinePlugin = toMachineRow(
      devices[0],
      {
        conversationId: "conv-live",
        title: "实时列表",
        lifecycleState: "idle",
        latestSeq: 1,
        origin: { kind: "plugin", name: "Telegram", person: "小明" },
      },
      identityT,
    );
    expect(machinePlugin.origin).toEqual({
      kind: "plugin",
      name: "Telegram",
      person: "小明",
    });

    const machineHuman = toMachineRow(
      devices[0],
      {
        conversationId: "conv-live-human",
        title: "实时直接对话",
        lifecycleState: "idle",
        latestSeq: 1,
      },
      identityT,
    );
    expect(machineHuman.origin).toBeUndefined();
  });

  it("SessionIndex 在第二行渲染应用来源、插件+人来源，人发起的行不显示来源维度", () => {
    const rows: MirrorIndexRow[] = [
      {
        key: "conv-app",
        conversationId: "conv-app",
        sessionId: 0,
        deviceId: 20,
        fingerprint: "fp-a",
        machineFingerprint: "fp-a",
        agentSyncId: "ag-1",
        projectSyncId: "",
        updatedAt: 1_700_000_000_000,
        title: "状态巡检",
        lifecycleState: "idle",
        saved: true,
        origin: { kind: "app", name: "状态面板" },
      },
      {
        key: "conv-plugin",
        conversationId: "conv-plugin",
        sessionId: 0,
        deviceId: 20,
        fingerprint: "fp-a",
        machineFingerprint: "fp-a",
        agentSyncId: "ag-1",
        projectSyncId: "",
        updatedAt: 1_700_000_000_000,
        title: "群聊问答",
        lifecycleState: "idle",
        saved: true,
        origin: { kind: "plugin", name: "Telegram", person: "小明" },
      },
      {
        key: "conv-human",
        conversationId: "conv-human",
        sessionId: 0,
        deviceId: 20,
        fingerprint: "fp-a",
        machineFingerprint: "fp-a",
        agentSyncId: "ag-1",
        projectSyncId: "",
        updatedAt: 1_700_000_000_000,
        title: "普通对话",
        lifecycleState: "idle",
        saved: true,
      },
    ];

    render(
      <ThemeProvider>
        <MemoryRouter>
          <SessionIndex
            axis="time"
            onAxisChange={vi.fn()}
            filter="all"
            onFilterChange={vi.fn()}
            rows={rows}
            projects={[]}
            agents={[{ syncId: "ag-1", name: "助手", color: "agent-1" }]}
            machines={[{ deviceId: 20, name: "workstation", online: true }]}
            sessionPath={(t) => `/chat/${t.conversationId}`}
          />
        </MemoryRouter>
      </ThemeProvider>,
    );

    const appSecondary = screen.getByTestId("row-secondary-conv-app");
    expect(
      appSecondary.querySelector('[data-dimension="origin"]')?.textContent,
    ).toContain("来自「状态面板」");

    const pluginSecondary = screen.getByTestId("row-secondary-conv-plugin");
    expect(
      pluginSecondary.querySelector('[data-dimension="origin"]')?.textContent,
    ).toContain("来自 Telegram · 小明");

    const humanSecondary = screen.getByTestId("row-secondary-conv-human");
    expect(
      humanSecondary.querySelector('[data-dimension="origin"]'),
    ).toBeNull();
  });

  it("useSessionIndex 保存未保存行时，乐观行保留 origin", async () => {
    apiMock.mockImplementation(async (url: string) => {
      if (url.startsWith("/v1/agent-sessions")) {
        return { groups: [], total: 1 };
      }
      if (url === "/v1/saved-sessions") {
        return {};
      }
      return {};
    });

    const { result } = renderHook(() =>
      useSessionIndex({
        axis: "time",
        devices,
        filter: "all",
        onDeleted: vi.fn(),
      }),
    );

    await waitFor(() => expect(result.current.loaded).toBe(true));

    const unsavedRow: MirrorIndexRow = {
      key: "conv-save",
      conversationId: "conv-save",
      sessionId: 0,
      deviceId: 20,
      fingerprint: "fp-a",
      machineFingerprint: "fp-a",
      agentSyncId: "ag-1",
      projectSyncId: "",
      updatedAt: 1_700_000_000_000,
      title: "应用会话",
      lifecycleState: "idle",
      saved: false,
      origin: { kind: "app", name: "状态面板" },
    };

    await act(async () => {
      result.current.onSave(unsavedRow);
    });

    const saved = result.current.mirrorRows.find(
      (r) => r.conversation_id === "conv-save",
    );
    expect(saved?.origin).toEqual({ kind: "app", name: "状态面板" });
  });
});
