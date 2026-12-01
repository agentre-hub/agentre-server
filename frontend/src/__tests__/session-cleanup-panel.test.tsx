import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";

import { SessionCleanupPanel } from "@/components/settings/SessionCleanupPanel";
import i18n from "@/i18n";
import { api } from "@/lib/api";
import { deviceRoster } from "@/lib/devices";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
const mockedApi = vi.mocked(api);

function route(over: Record<string, unknown> = {}) {
  mockedApi.mockImplementation(async (path: string) => {
    if (path in over) {
      const v = over[path];
      if (v instanceof Error) throw v;
      return (await v) as never;
    }
    switch (path) {
      case "/v1/devices":
        return { devices: [] } as never;
      case "/v1/workspace/agents":
        return { agents: [{ sync_id: "a1", name: "Claude Code" }] } as never;
      case "/v1/workspace/projects":
        return { projects: [{ sync_id: "p1", name: "agentre" }] } as never;
      case "/v1/saved-sessions/cleanup/preview":
        return {
          count: 2,
          retained: 0,
          machines: [
            { fingerprint: "fp2", name: "old-box", online: false, count: 2 },
          ],
          conversation_ids: ["c1", "c2"],
        } as never;
      case "/v1/saved-sessions/cleanup":
        return {
          deleted: 2,
          retained: 0,
          failed: [],
          pending: [{ fingerprint: "fp2", name: "old-box", count: 2 }],
        } as never;
    }
    throw new Error("unexpected " + path);
  });
}

describe("SessionCleanupPanel", () => {
  beforeEach(async () => {
    mockedApi.mockReset();
    deviceRoster.invalidate();
    vi.mocked(toast.success).mockReset();
    await i18n.changeLanguage("zh-CN");
  });

  it("用控制台已有的 agent / 项目端点填筛选项，进来就按默认条件预览", async () => {
    route();
    render(<SessionCleanupPanel />);
    await waitFor(() =>
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/saved-sessions/cleanup/preview",
        expect.objectContaining({ method: "POST" }),
      ),
    );
    expect(mockedApi).toHaveBeenCalledWith("/v1/workspace/agents");
    expect(mockedApi).toHaveBeenCalledWith("/v1/workspace/projects");
    expect(
      await screen.findByRole("button", { name: /清理 2 个对话/ }),
    ).toBeTruthy();
  });

  it("确认执行后：只送预览那批 id，toast 报删除数与离线机器待办", async () => {
    route();
    render(<SessionCleanupPanel />);
    const clean = await screen.findByRole("button", { name: /清理 2 个对话/ });
    await waitFor(() =>
      expect((clean as HTMLButtonElement).disabled).toBe(false),
    );
    fireEvent.click(clean);
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(within(dialog).getByRole("button", { name: /删除 2 个/ }));

    await waitFor(() => expect(toast.success).toHaveBeenCalledTimes(1));
    const exec = mockedApi.mock.calls.find(
      (c) => c[0] === "/v1/saved-sessions/cleanup",
    )!;
    expect(JSON.parse(exec[1]!.body as string)).toEqual({
      conversation_ids: ["c1", "c2"],
    });
    const message = String(vi.mocked(toast.success).mock.calls[0][0]);
    expect(message).toContain("已删除 2 个对话");
    expect(message).toContain("old-box 上的 2 个会在它下次上线时删除");
  });

  it("agent / 项目列表取不到时仍渲染（只剩「全部」）", async () => {
    route({
      "/v1/workspace/agents": new Error("boom"),
      "/v1/workspace/projects": new Error("boom"),
    });
    render(<SessionCleanupPanel />);
    expect(
      await screen.findByRole("button", { name: /清理 2 个对话/ }),
    ).toBeTruthy();
  });

  /**
   * 同名设备（规格 2026-11-30）。预览在挂载那一刻就发出去，名单可能比它晚到；响应
   * 只有指纹和名字，后缀要等名单。只有能跑会话的机器算同名，agrctl 的登录不算。
   */
  describe("同名设备", () => {
    const row = (id: number, name: string, kind: string, fp: string) => ({
      id,
      name,
      display_name: "",
      kind,
      fingerprint: fp,
    });
    const roster = {
      devices: [
        row(1, "old-box", "desktop", "fp1"),
        row(2, "old-box", "agentred", "fp2"),
        row(3, "solo", "desktop", "fp3"),
        row(4, "solo", "cli", "fp4"),
      ],
    };
    const machines = [
      { fingerprint: "fp2", name: "old-box", online: false, count: 2 },
      { fingerprint: "fp3", name: "solo", online: true, count: 1 },
    ];
    const preview = {
      count: 2,
      retained: 0,
      machines,
      conversation_ids: ["c1", "c2"],
    };

    async function openConfirm() {
      const clean = await screen.findByRole("button", {
        name: /清理 2 个对话/,
      });
      await waitFor(() =>
        expect((clean as HTMLButtonElement).disabled).toBe(false),
      );
      fireEvent.click(clean);
      return screen.findByRole("dialog");
    }

    it("名单比预览晚到：预览不等它就发出，机器行和待办仍带后缀", async () => {
      let arrive!: (v: unknown) => void;
      route({
        "/v1/devices": new Promise((resolve) => {
          arrive = resolve;
        }),
        "/v1/saved-sessions/cleanup/preview": preview,
        "/v1/saved-sessions/cleanup": {
          deleted: 2,
          retained: 0,
          pending: [{ fingerprint: "fp2", name: "old-box", count: 2 }],
        },
      });
      render(<SessionCleanupPanel />);
      await waitFor(() =>
        expect(mockedApi).toHaveBeenCalledWith(
          "/v1/saved-sessions/cleanup/preview",
          expect.anything(),
        ),
      );
      // 预览的响应先落定，名单这时才到。
      await act(async () => {});
      await act(async () => arrive(roster));

      const dialog = await openConfirm();
      expect(dialog.textContent).toContain("old-box（agentred）");
      expect(dialog.textContent).toContain("solo");
      expect(dialog.textContent).not.toContain("solo（");
      const previews = mockedApi.mock.calls.filter(
        (c) => c[0] === "/v1/saved-sessions/cleanup/preview",
      );
      expect(previews).toHaveLength(1);

      fireEvent.click(
        within(dialog).getByRole("button", { name: /删除 2 个/ }),
      );
      await waitFor(() => expect(toast.success).toHaveBeenCalledTimes(1));
      expect(String(vi.mocked(toast.success).mock.calls[0][0])).toContain(
        "old-box（agentred）",
      );
    });

    it("名单取不到：照常预览，机器行只写服务端给的名字", async () => {
      route({
        "/v1/devices": new Error("boom"),
        "/v1/saved-sessions/cleanup/preview": preview,
      });
      render(<SessionCleanupPanel />);
      const dialog = await openConfirm();
      expect(dialog.textContent).toContain("old-box");
      expect(dialog.textContent).not.toContain("old-box（");
    });
  });
});
