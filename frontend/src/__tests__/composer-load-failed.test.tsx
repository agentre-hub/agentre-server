/**
 * 输入框那一块是单独的分包。没取到（网络抖动，或刚好撞上换版本、旧分包已经不在）时
 * 要在原位说清楚并给出路，不能空着，也不能一直停在灰色占位条上。
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, expect, it, onTestFinished, vi } from "vitest";

import SessionComposerBand from "@/components/session/SessionComposerBand";
import { preloadSessionComposer } from "@/components/session/useSessionComposerModule";
import i18n from "@/i18n";

const { reload } = vi.hoisted(() => ({ reload: vi.fn() }));
vi.mock("@/hooks/use-update-available", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/use-update-available")>()),
  reloadPage: reload,
}));
vi.mock("@/components/session/SessionComposer", () => {
  throw new Error("Importing a module script failed.");
});

beforeEach(async () => {
  reload.mockReset();
  await i18n.changeLanguage("zh-CN");
});

const noop = () => {};

it("对话页：输入框没取到，原位「输入框没加载出来 · 重新加载」，按下才 reload", async () => {
  render(
    <MemoryRouter>
      <SessionComposerBand
        did={1}
        sid="c-1"
        status="connected"
        atBottom
        machineName="书房"
        backendType="claudecode"
        agentSyncId={undefined}
        targetFingerprint={undefined}
        cwd={undefined}
        agents={[]}
        messages={[]}
        contextWindow={0}
        sending={false}
        onSubmit={noop}
        running={false}
        stopping={false}
        permissionMode=""
        permissionModeMeta={undefined}
        permissionError={null}
        onPermissionModeChange={noop}
        modelControl={null}
        reasoningEffortControl={null}
        queued={[]}
        undelivered={[]}
        onCancelQueued={noop}
        onWithdrawQueued={noop}
        onChangeQueuedMode={noop}
        onClearQueued={noop}
        onRestoreUndelivered={noop}
        onDiscardUndelivered={noop}
        onPutBackUndelivered={async () => true}
      />
    </MemoryRouter>,
  );

  expect(screen.getByTestId("composer-loading")).toBeTruthy();
  expect((await screen.findByRole("alert")).textContent).toContain(
    "输入框没加载出来",
  );
  expect(screen.queryByTestId("composer-loading")).toBeNull();
  expect(reload).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "重新加载" }));
  expect(reload).toHaveBeenCalledTimes(1);
});

it("预热取不到不冒出未处理拒绝", async () => {
  const seen: unknown[] = [];
  const record = (reason: unknown) => seen.push(reason);
  process.on("unhandledRejection", record);
  onTestFinished(() => {
    process.off("unhandledRejection", record);
  });

  await preloadSessionComposer();
  await new Promise((resolve) => setTimeout(resolve, 0));

  expect(seen).toEqual([]);
});
