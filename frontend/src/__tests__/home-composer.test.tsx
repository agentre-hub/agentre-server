/**
 * 嵌在别的页里的「要做什么？」（规格 2026-12-23「首页」）：桌面宽度点开原地变成输入框，
 * 没写字时收得回去；手机上是一行入口，点开整屏的新建对话页。草稿两处是同一份。
 */
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { recordRecentCombo, ThemeProvider } from "@agentre-hub/agentre-ui";
import { IDBFactory, IDBKeyRange } from "fake-indexeddb";
import { MemoryRouter, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { HomeComposer } from "@/components/session/newconv/HomeComposer";
import type { NewConvAgent } from "@/components/session/newconv/types";
import { useRelayChannel } from "@/hooks/use-relay";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import { fetchDispatchPlan } from "@/lib/dispatch";
import { draftStore, NEW_CONVERSATION_DRAFT_KEY } from "@/lib/drafts";
import { bindAccount } from "@/lib/localStore";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("@/lib/dispatch", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/dispatch")>();
  return {
    ...actual,
    fetchDispatchPlan: vi.fn(),
    dispatchNewConversation: vi.fn(),
  };
});
vi.mock("@/hooks/use-relay", () => ({ useRelayChannel: vi.fn() }));
vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return { ...actual, startAccountChannel: vi.fn(() => ({ stop: () => {} })) };
});

const agent = (id: string, name: string): NewConvAgent => ({
  sync_id: id,
  name,
  runnable: true,
  engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
  engine_follows: true,
});

function Path() {
  const { pathname, search } = useLocation();
  return <p data-testid="path">{pathname + search}</p>;
}

function renderHome() {
  const onStarted = vi.fn();
  render(
    <MemoryRouter initialEntries={["/home"]}>
      <ThemeProvider>
        <Path />
        <button type="button">elsewhere</button>
        <HomeComposer
          agents={[agent("a-1", "Backend Agent"), agent("a-2", "Docs Agent")]}
          agentsStatus={{ state: "ready" }}
          projects={[]}
          projectsStatus={{ state: "ready" }}
          onStarted={onStarted}
        />
      </ThemeProvider>
    </MemoryRouter>,
  );
  return onStarted;
}

const entry = () => screen.findByTestId("new-conversation-entry");

function editable() {
  return document.querySelector<
    HTMLElement & {
      editor?: { commands: { setContent: (v: string) => void } };
    }
  >('[data-testid="session-detail-composer"] .ProseMirror');
}

/** 真浏览器的 Esc 带 keyCode；编辑器认它，没有它就测不到生产上的那条路。 */
function pressEscape() {
  fireEvent.keyDown(editable()!, { key: "Escape", keyCode: 27 });
}

async function open() {
  fireEvent.click(await entry());
  await waitFor(() => expect(document.activeElement).toBe(editable()));
}

const g = globalThis as unknown as Record<string, unknown>;
const originalMatchMedia = window.matchMedia;

beforeEach(async () => {
  await i18n.changeLanguage("en");
  localStorage.clear();
  g.indexedDB = new IDBFactory();
  g.IDBKeyRange = IDBKeyRange;
  bindAccount(1);
  vi.mocked(api).mockRejectedValue(new Error("unused"));
  vi.mocked(fetchDispatchPlan).mockReturnValue(new Promise(() => {}));
  vi.mocked(useRelayChannel).mockReturnValue({
    client: null,
    relayState: "disconnected",
  } as never);
});

afterEach(() => {
  bindAccount(null);
  delete g.indexedDB;
  window.matchMedia = originalMatchMedia;
});

describe("桌面宽度", () => {
  it("收着时是一行，带上次用的 Agent；点开原地变成输入框并聚焦", async () => {
    recordRecentCombo({ agentId: "a-2", projectId: "" });
    renderHome();
    const row = await entry();
    expect(row.textContent).toContain("What needs doing?");
    expect(screen.getByRole("img", { name: "Docs Agent" })).toBeTruthy();
    expect(editable()).toBeNull();

    await open();
    expect(screen.getByTestId("path").textContent).toBe("/home");
    expect(
      screen.getByRole("button", { name: "Agent: Docs Agent" }),
    ).toBeTruthy();
  });

  it("没写字：Esc 收回并把焦点还给那一行；点别处也收回", async () => {
    renderHome();
    await open();
    pressEscape();
    expect(document.activeElement).toBe(await entry());

    await open();
    fireEvent.pointerDown(screen.getByText("elsewhere"));
    expect(await entry()).toBeTruthy();
  });

  it("写了字：Esc 与点别处都不收", async () => {
    renderHome();
    await open();
    act(() => {
      editable()!.editor?.commands.setContent("<p>写到一半</p>");
    });
    pressEscape();
    fireEvent.pointerDown(screen.getByText("elsewhere"));
    expect(editable()?.textContent).toContain("写到一半");
  });

  it("在选择列表里点选、按 Esc 关列表，都不算离开", async () => {
    renderHome();
    await open();
    fireEvent.click(screen.getByRole("button", { name: /^Agent: / }));
    const option = await screen.findByRole("option", { name: /Docs Agent$/ });
    fireEvent.pointerDown(option);
    fireEvent.click(option);
    expect(
      await screen.findByRole("button", { name: "Agent: Docs Agent" }),
    ).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: /^Agent: / }));
    fireEvent.keyDown(await screen.findByRole("combobox"), { key: "Escape" });
    expect(editable()).toBeTruthy();
  });
});

describe("手机", () => {
  beforeEach(() => {
    window.matchMedia = ((query: string) => ({
      matches: query.includes("max-width: 767px"),
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
    })) as unknown as typeof window.matchMedia;
  });

  it("点开是整屏的新建对话页；有写了一半的，这一行显示它并标明草稿", async () => {
    await draftStore.put(NEW_CONVERSATION_DRAFT_KEY, {
      text: "把登录页改成蓝色",
      images: [],
    });
    renderHome();
    await waitFor(async () =>
      expect((await entry()).textContent).toContain("把登录页改成蓝色"),
    );
    expect((await entry()).textContent).toContain("Draft");

    fireEvent.click(await entry());
    expect(screen.getByTestId("path").textContent).toBe("/chat?compose=1");
  });
});
