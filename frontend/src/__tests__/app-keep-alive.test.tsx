/**
 * 常驻层放在路由之上：右侧栏里的内嵌页跨过「换会话」「去别的页面再回来」不重新加载；
 * 账号登出或换掉时立刻撤下。
 */
import { KeepAlive, ThemeProvider } from "@agentre-hub/agentre-ui";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import App, { ChatPage } from "@/App";
import {
  AccountContent,
  accountEpoch,
} from "@/components/session/toolwindows/account-content";
import { api } from "@/lib/api";
import { wipeBusinessData } from "@/lib/localStore";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

function Panel() {
  const [epoch] = useState(accountEpoch);
  return (
    <KeepAlive id="app:demo" idleMs={300_000}>
      <AccountContent epoch={epoch}>
        <iframe title="demo" />
      </AccountContent>
    </KeepAlive>
  );
}

vi.mock("@/pages/Chat", () => ({
  default: function Chat() {
    const { conversationId } = useParams();
    const navigate = useNavigate();
    return (
      <>
        <button onClick={() => navigate("/chat/b")}>open-b</button>
        <button onClick={() => navigate("/issues")}>board</button>
        <span>chat:{conversationId}</span>
        <Panel key={conversationId} />
      </>
    );
  },
}));
vi.mock("@/pages/Issues", () => ({
  default: function Issues() {
    const navigate = useNavigate();
    return <button onClick={() => navigate("/chat/a")}>back</button>;
  },
}));

const frame = () => document.querySelector('iframe[title="demo"]');

async function openChat() {
  window.history.pushState({}, "", "/chat/a");
  render(<App />, { wrapper: ThemeProvider });
  await screen.findByText("chat:a");
  await waitFor(() => expect(frame()).toBeTruthy());
  return frame();
}

beforeEach(async () => {
  vi.mocked(api).mockImplementation(async (path: string) =>
    path === "/v1/auth/me" ? { user_id: 1, csrf_token: "t" } : {},
  );
  await ChatPage.preload();
});

describe("右侧栏的常驻层", () => {
  it("换会话、去看板再回来：还是同一个内嵌页", async () => {
    const first = await openChat();

    fireEvent.click(screen.getByText("open-b"));
    await screen.findByText("chat:b");
    expect(frame()).toBe(first);

    fireEvent.click(screen.getByText("board"));
    await screen.findByText("back");
    expect(first!.isConnected).toBe(true);

    fireEvent.click(screen.getByText("back"));
    await screen.findByText("chat:a");
    expect(frame()).toBe(first);
  });

  it("登出 / 换账号清空本机数据时撤下，不留给下一个账号", async () => {
    const first = await openChat();
    fireEvent.click(screen.getByText("board"));
    await screen.findByText("back");
    expect(first!.isConnected).toBe(true);

    await act(async () => {
      await wipeBusinessData();
    });
    expect(first!.isConnected).toBe(false);
    expect(frame()).toBeNull();

    fireEvent.click(screen.getByText("back"));
    await waitFor(() => expect(frame()).toBeTruthy());
    expect(frame()).not.toBe(first);
  });
});
