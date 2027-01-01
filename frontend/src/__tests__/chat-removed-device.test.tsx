/**
 * 对话页遇到「承载设备已移除」：正开着的那一条要在原地变成已移除态，
 * 不能卸掉重挂、也不能退回空白；从索引点开的那一条要经过 ResolvedSessionDetail 认出
 * 镜像行的 removed_device；重新配对之后两条都要能继续。
 *
 * 这个文件不 mock SessionDetailView —— 要守的正是 Chat 与真实详情之间的接线
 * （chat.test.tsx 那份把详情换成探针，看不到「原地」这件事）。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import * as accountChannel from "@/lib/accountChannel";
import { api } from "@/lib/api";
import i18n from "@/i18n";
import Chat from "@/pages/Chat";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const relay = vi.hoisted(() => ({ state: "connected" as string }));
vi.mock("@/hooks/use-relay", () => ({
  // 与真的一样：没有目标时停在 disconnected。
  useRelayChannel: vi.fn((target: string | null) => ({
    client: null,
    relayState: target ? relay.state : "disconnected",
    relayTicket: null,
    relayTicketError: null,
    handshakeRejection: null,
    reconnect: vi.fn(),
  })),
}));

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

// 预览栏只看它收到了什么：共享面板一有设备名就画在线点，灰点读出来是「离线」。
vi.mock("@/components/session/SessionFilePreviewColumn", () => ({
  default: ({ deviceName }: { deviceName?: string }) => (
    <span data-testid="preview-device">{deviceName ?? ""}</span>
  ),
}));

const mockedApi = vi.mocked(api);
const mockedStartChannel = vi.mocked(accountChannel.startAccountChannel);

const CID = "11111111-1111-7111-8111-111111111111";
const device = {
  id: 1,
  name: "书房小主机",
  display_name: "",
  kind: "agentred",
  platform: "linux",
  version: "0.4.0",
  fingerprint: "fp-1",
  last_seen_at: 1754000000000,
  status: 1,
  online: true,
  is_this_device: false,
  protocol_mismatch: false,
  daemon_commit: "abc1234",
  daemon_build_known: true,
};

function row(over: Record<string, unknown> = {}) {
  return {
    peer_fingerprint: "fp-1",
    device_fingerprint: "fp-1",
    conversation_id: CID,
    title: "重构登录页",
    agent_sync_id: "ag-1",
    backend_type: "claudecode",
    lifecycle_state: "idle",
    last_message_at: 1754800000000,
    ...over,
  };
}

let rowState = row();
let devices: unknown[] = [device];

function stubApi() {
  mockedApi.mockImplementation(async (path: string) => {
    if (path.startsWith("/v1/agent-sessions/transcript"))
      return {
        frames: [
          {
            seq: 1,
            method: "runtime.event",
            params: {
              conversationId: CID,
              event: { kind: "text_delta", text: "历史还在" },
            },
          },
        ],
        cursor: 1,
        has_more: false,
      };
    if (path.startsWith("/v1/agent-sessions?")) {
      const params = new URLSearchParams(path.split("?")[1] ?? "");
      if (params.get("conversation_id")) {
        return { total: 1, items: [rowState] };
      }
      return {
        total: 1,
        groups: [{ scope: "time", total: 1, items: [rowState] }],
      };
    }
    if (path === "/v1/agent-sessions/read") return { last_read_at: 1 };
    if (path.startsWith("/v1/agent-sessions/attention-count"))
      return { needs_attention: 0, needs_attention_online: 0, unread: 0 };
    if (path === "/v1/devices") return { devices };
    if (path === "/v1/workspace/agents") return { agents: [] };
    if (path === "/v1/workspace/projects") return { projects: [] };
    throw new Error("unexpected: " + path);
  });
}

function deliverDevicePresence() {
  const call = mockedStartChannel.mock.calls.at(-1);
  expect(call).toBeDefined();
  call![0].onRefresh?.(accountChannel.AccountChannelDevicePresence);
}

function shownStatus(): string | undefined {
  return (
    document.querySelector<HTMLElement>("[data-session-status]")?.dataset
      .sessionStatus ?? undefined
  );
}

function chatUi(entry: string) {
  return (
    <MemoryRouter initialEntries={[entry]}>
      <ThemeProvider>
        <Routes>
          <Route path="/chat/:conversationId?" element={<Chat />} />
        </Routes>
      </ThemeProvider>
    </MemoryRouter>
  );
}

function renderChat(entry: string) {
  return render(chatUi(entry));
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  mockedStartChannel.mockClear();
  relay.state = "connected";
  rowState = row();
  devices = [device];
  stubApi();
});

afterEach(async () => {
  await i18n.changeLanguage("en");
});

describe("对话页：承载设备已移除", () => {
  it("正开着的会话原地变成已移除态：历史不消失，横幅给新建，没有离线字眼", async () => {
    renderChat(`/chat/${CID}`);
    expect(await screen.findByText("历史还在")).toBeTruthy();
    const detail = screen.getByTestId("session-detail-view");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByTestId("preview-device").textContent).toBe("书房小主机");

    // 设备被移除：名单清空、镜像行带上 removed_device；服务端随后关掉中继通道。
    devices = [];
    rowState = row({
      removed_device: { name: "书房小主机" },
    });
    relay.state = "disconnected";
    deliverDevicePresence();

    await waitFor(() =>
      expect(
        document.querySelector('[data-session-status="deviceRevoked"]'),
      ).not.toBeNull(),
    );
    const banner = document.querySelector(
      '[data-session-status="deviceRevoked"]',
    ) as HTMLElement;
    expect(banner.textContent).toContain("书房小主机");
    expect(banner.textContent).not.toMatch(/offline|last seen/i);
    expect(screen.getByTestId("preview-device").textContent).toBe("");
    // 原地：同一个详情根，历史还在，不是「找不到」也不是空白。
    expect(screen.getByTestId("session-detail-view")).toBe(detail);
    expect(screen.getByText("历史还在")).toBeTruthy();
    expect(screen.queryByTestId("session-not-found")).toBeNull();
  });

  it("移除之后通道撤掉，不再查设备", async () => {
    const view = renderChat(`/chat/${CID}`);
    await screen.findByText("历史还在");
    const asked = () =>
      mockedApi.mock.calls.filter(
        ([path]) =>
          path === "/v1/devices" ||
          path.startsWith("/v1/agent-sessions?conversation_id="),
      ).length;

    devices = [];
    rowState = row({ removed_device: { name: "书房小主机" } });
    relay.state = "reconnecting";
    view.rerender(chatUi(`/chat/${CID}`));
    await waitFor(() => expect(shownStatus()).toBe("deviceRevoked"));
    const before = asked();
    await act(async () => {});
    await act(async () => {});
    expect(asked()).toBe(before);
  });

  it("从索引点开一条已移除的会话：经 ResolvedSessionDetail 认出 removed_device 后打开", async () => {
    devices = [];
    rowState = row({ removed_device: { name: "书房小主机" } });
    renderChat(`/chat/${CID}`);

    const banner = await screen.findByRole("alert");
    expect(banner.getAttribute("data-session-status")).toBe("deviceRevoked");
    expect(await screen.findByText("历史还在")).toBeTruthy();
    expect(screen.queryByTestId("session-not-found")).toBeNull();
  });

  it("设备已移除的已保存行从索引点得开：地址只凭会话号，详情按那一条认领", async () => {
    devices = [];
    rowState = row({ removed_device: { name: "书房小主机" } });
    renderChat("/chat");

    const link = await screen.findByRole("link", { name: /重构登录页/ });
    expect(link.getAttribute("href")).toBe(`/chat/${CID}`);

    fireEvent.click(link);

    const banner = await screen.findByRole("alert");
    expect(banner.getAttribute("data-session-status")).toBe("deviceRevoked");
    expect(await screen.findByText("历史还在")).toBeTruthy();
    expect(
      mockedApi.mock.calls.some(
        ([path]) => path === `/v1/agent-sessions?conversation_id=${CID}`,
      ),
    ).toBe(true);
  });

  it("重新配对之后：已移除的那一屏回到正常连接，横幅撤掉", async () => {
    devices = [];
    rowState = row({ removed_device: { name: "书房小主机" } });
    renderChat(`/chat/${CID}`);
    expect(
      (await screen.findByRole("alert")).getAttribute("data-session-status"),
    ).toBe("deviceRevoked");

    devices = [device];
    rowState = row();
    relay.state = "connected";
    deliverDevicePresence();

    await waitFor(() =>
      expect(screen.queryByTestId("session-history-unavailable")).toBeNull(),
    );
    await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
    expect(screen.getByText("历史还在")).toBeTruthy();
    // 设备回来之后输入框/只读规则重新按普通会话走，不再挂着「已移除」。
    expect(document.body.textContent).not.toContain("was removed");
  });

  /*
    真实的配对顺序：换到令牌时发第一次信号，这时设备还没连上；连上之后再发一次。
    第一次读到的是离线，第二次要能把它改回来，否则这一屏就停在「离线」上。
  */
  async function repairThenComeOnline() {
    devices = [{ ...device, online: false }];
    rowState = row();
    act(() => deliverDevicePresence());
    await waitFor(() => expect(shownStatus()).toBe("machineOffline"));

    devices = [device];
    relay.state = "connected";
    act(() => deliverDevicePresence());
    await waitFor(() => expect(shownStatus()).toBeUndefined());
    expect(screen.queryByTestId("session-compose-readonly")).toBeNull();
    expect(screen.getByText("历史还在")).toBeTruthy();
  }

  it.each<{ how: string; opened: "address" | "live" }>([
    { how: "从地址打开的那一屏", opened: "address" },
    { how: "开着时被移除的那一屏", opened: "live" },
  ])("重新配对后设备稍后才上线：$how 也能继续", async ({ opened }) => {
    if (opened === "address") {
      devices = [];
      rowState = row({ removed_device: { name: "书房小主机" } });
      renderChat(`/chat/${CID}`);
      await waitFor(() => expect(shownStatus()).toBe("deviceRevoked"));
      await screen.findByText("历史还在");
    } else {
      renderChat(`/chat/${CID}`);
      await screen.findByText("历史还在");
      devices = [];
      rowState = row({ removed_device: { name: "书房小主机" } });
      relay.state = "disconnected";
      act(() => deliverDevicePresence());
      await waitFor(() => expect(shownStatus()).toBe("deviceRevoked"));
    }

    await repairThenComeOnline();
  });
});
