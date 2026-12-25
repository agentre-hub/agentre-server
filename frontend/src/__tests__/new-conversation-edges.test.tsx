/**
 * 无边框改版：新建对话的各个面板与选择列表不画结构线，选中 / 可点的行落在填充上。
 * 几何（56px 头带等）由 new-conversation.test.tsx 继续断言。
 */
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ThemeProvider } from "@agentre-hub/agentre-ui";
import { fetchDispatchPlan, type DispatchPlan } from "@/lib/dispatch";
import {
  DraftSession,
  type DraftSessionProps,
} from "@/components/session/newconv/DraftSession";
import type {
  NewConvAgent,
  NewConvProject,
} from "@/components/session/newconv/types";
import { edgeClasses } from "./helpers/edge-classes";

/**
 * 元素自身及后代里自涂的旧表面（bg-background / bg-card）。这些面板都是对话页
 * 详情那一格，脚下就是壳给的内容页（bg-sheet）：再涂一层 background / card，浅色
 * 下是 #fafafa 上叠 #ffffff 的一道色带，深色下整格换成另一种灰，与选中会话时的
 * 详情（不自涂）不是同一张纸。
 */
function selfPaintedSurfaces(root: Element): string[] {
  return [root, ...Array.from(root.querySelectorAll("*"))].flatMap((el) =>
    Array.from(el.classList).filter((c) =>
      /^(?:[\w-]+:)*bg-(?:background|card)$/.test(c),
    ),
  );
}

vi.mock("@/lib/dispatch", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/dispatch")>();
  return {
    ...actual,
    fetchDispatchPlan: vi.fn(),
    dispatchNewConversation: vi.fn(),
  };
});
const mockFetchPlan = vi.mocked(fetchDispatchPlan);

const runnable: NewConvAgent = {
  sync_id: "a-1",
  name: "Reviewer",
  project_sync_ids: ["p-1"],
  runnable: true,
  engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
  engine_follows: true,
};
const projects: NewConvProject[] = [{ sync_id: "p-1", name: "frontend" }];

function reason(code: string) {
  return {
    code,
    last_seen: 0,
    runtime: "",
    labels: [],
    project: "",
    provider: "",
    engine: "",
  };
}

const planOk: DispatchPlan = {
  agent_sync_id: "a-1",
  found: true,
  chosen_by: "account_order",
  engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
  devices: [
    {
      device_id: 1,
      device_fingerprint: "fp",
      device_name: "box",
      kind: "agentred",
      eligible: true,
      chosen: true,
      reason: reason(""),
    },
    {
      device_id: 2,
      device_fingerprint: "fp-2",
      device_name: "mac",
      kind: "agentred",
      eligible: true,
      chosen: false,
      reason: reason(""),
    },
  ],
  chosen: {
    device_fingerprint: "fp",
    device_id: 1,
    device_name: "box",
    kind: "agentred",
    engine_sync_id: "p-1",
    runtime: "claudecode",
  },
  projects: [{ sync_id: "p-1", name: "frontend", configured: true }],
};
const planNone: DispatchPlan = {
  agent_sync_id: "a-1",
  found: false,
  engine: { sync_id: "p-1", name: "Claude work", runtime: "claudecode" },
  devices: [
    {
      device_id: 2,
      device_fingerprint: "fp-2",
      device_name: "mac",
      kind: "agentred",
      eligible: false,
      chosen: false,
      reason: reason("offline"),
    },
  ],
  chosen: null,
  projects: [],
};

function wrap(ui: React.ReactNode) {
  return render(
    <MemoryRouter>
      <ThemeProvider>{ui}</ThemeProvider>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  mockFetchPlan.mockReset();
});

const ENTRY = {};

function draft(over: Partial<DraftSessionProps> = {}) {
  return wrap(
    <DraftSession
      agents={[runnable]}
      agentsStatus={{ state: "ready" }}
      projects={projects}
      projectsStatus={{ state: "ready" }}
      entry={ENTRY}
      onStarted={vi.fn()}
      {...over}
    />,
  );
}

/** 焦点落进输入框之前打开的弹层会因为失焦收起。 */
async function focused() {
  await waitFor(() =>
    expect(document.activeElement?.className).toContain("ProseMirror"),
  );
}

describe("新建对话页：没有结构线", () => {
  it("输入区与 Agent、项目、设备三处选择列表", async () => {
    mockFetchPlan.mockResolvedValue(planOk);
    draft();
    await focused();
    for (const name of [/^Agent: /, /^Project: /]) {
      fireEvent.click(await screen.findByRole("button", { name }));
      await screen.findByRole("listbox");
      expect(edgeClasses(document.body)).toEqual([]);
      fireEvent.keyDown(screen.getByRole("combobox"), { key: "Escape" });
      await waitFor(() => expect(screen.queryByRole("listbox")).toBeNull());
    }
    fireEvent.click(await screen.findByText("box"));
    await screen.findByTestId("new-session-device-picker");
    expect(edgeClasses(document.body)).toEqual([]);
  });

  it("名单还在路上时的骨架", async () => {
    draft({ agents: [], agentsStatus: { state: "loading" } });
    await focused();
    fireEvent.click(await screen.findByRole("button", { name: /^Agent: / }));
    await screen.findByRole("listbox");
    expect(edgeClasses(document.body)).toEqual([]);
  });

  it("没有设备能跑的说明", async () => {
    mockFetchPlan.mockResolvedValue(planNone);
    draft();
    await screen.findByTestId("new-session-device-problem");
    expect(edgeClasses(document.body)).toEqual([]);
  });
});

describe("新建对话页直接落在内容页上，不自涂底色", () => {
  it("根与输入区都不涂 background / card——与落地后的详情同一张纸", async () => {
    mockFetchPlan.mockResolvedValue(planOk);
    draft();
    await screen.findByTestId("new-session-device-chip");
    expect(selfPaintedSurfaces(screen.getByTestId("draft-session"))).toEqual(
      [],
    );
  });
});
