/**
 * 「排着队的」与「没发出去的」那两条，改用共享包的消息外壳。
 *
 * 为什么要改：这两条**站在转录流里**，与真消息前后相邻，而转录整条渲染路径已经
 * 是共享包的（`Transcript.tsx`）。包里一条用户消息是带头像的 `MessageRow`
 * ——左对齐、头像在行首、正文在右边一列。而这两条此前是自画的右对齐气泡
 * （`max-w-[84%] self-end`），于是「我刚敲进去的那句话」与「已经发出去的那句话」
 * 在同一列里长得不是一个东西：一个贴右、一个贴左，中间还差一个头像。
 *
 * 换的是**外壳**，不是行为：决策 6（排队可见 + 可撤销）与决策 7（用户写的字留在
 * 屏幕上、按分类给不同主动作）逐条保留，`session-detail.test.tsx` 里钉它们的那些
 * 用例一条都没动。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";

import "@/i18n";
import {
  installCopyCommandModel,
  removeClipboard,
  restoreClipboardEnv,
} from "@/test/clipboard";
import PendingSendBubble from "@/components/session/PendingSendBubble";
import SendFailureBubble from "@/components/session/SendFailureBubble";

/** 包给用户消息的头像：一枚写着「我」的方块，靠 aria-label 认得出来。 */
function meAvatarIn(el: HTMLElement) {
  return within(el).queryByRole("img", { name: "Me" });
}

afterEach(() => {
  restoreClipboardEnv();
});

describe("排队与失败那两条：外壳与真用户消息同源", () => {
  it("Given 一条排着队的, When 渲染, Then 它是带「我」头像的消息行，不是右对齐气泡", () => {
    render(<PendingSendBubble text="deploy the thing" onCancel={() => {}} />);

    const row = screen.getByTestId("send-pending");
    expect(meAvatarIn(row)).toBeTruthy();
    // 右对齐是旧外壳的记号。包的转录里一条消息都不贴右——留着它，这一条就仍然
    // 与相邻的真消息不是一个东西。
    expect(row.className).not.toContain("self-end");
    expect(row.className).not.toContain("max-w-[84%]");
    // 用户写的字还在。
    expect(within(row).getByText("deploy the thing")).toBeTruthy();
  });

  it("Given 一条没发出去的, When 渲染, Then 同样是消息行，且三个动作都在", () => {
    render(
      <SendFailureBubble
        failure={{ id: "f1", text: "rerun the migration", kind: "rejected" }}
        onRetry={() => {}}
        onDiscard={() => {}}
      />,
    );

    const row = screen.getByTestId("send-failure");
    expect(meAvatarIn(row)).toBeTruthy();
    expect(row.className).not.toContain("self-end");
    expect(within(row).getByText("rerun the migration")).toBeTruthy();
    // 决策 7 的三个动作原样保留。
    expect(within(row).getByTestId("send-failure-retry")).toBeTruthy();
    expect(within(row).getByTestId("send-failure-copy")).toBeTruthy();
    expect(within(row).getByTestId("send-failure-discard")).toBeTruthy();
  });

  it("Given transport 那一类, When 渲染, Then 主动作仍是「检查后重发」", () => {
    // 决策 7 的分类不能被外壳改动顺手抹平：transport「可能已经送达」，
    // 默认动作不该是一个可能发出两条的操作。
    render(
      <SendFailureBubble
        failure={{ id: "f1", text: "x", kind: "transport" }}
        machineName="mac-studio-01"
        onRetry={() => {}}
        onDiscard={() => {}}
      />,
    );

    const retry = screen.getByTestId("send-failure-retry");
    expect(retry.textContent).toContain("Recheck and resend");
    expect(screen.getByTestId("send-failure").dataset.failureKind).toBe(
      "transport",
    );
  });

  it("Given 用户点了撤销, When 排队那条上, Then 回调照旧", () => {
    const onCancel = vi.fn();
    render(<PendingSendBubble text="x" onCancel={onCancel} />);
    screen.getByTestId("send-pending-cancel").click();
    expect(onCancel).toHaveBeenCalled();
  });

  /*
    「复制文本」这颗按钮在**线上**是死的。

    本站是 http 部署（非安全上下文），`navigator.clipboard` 整个对象都不存在，
    而这里写的是 `navigator.clipboard?.writeText(...)`：可选链把整件事吞掉——
    不复制、不报错、连一句话都没有。用户看着按钮亮了一下，粘贴出来是空的。

    复制要走共享包那一层（它在这种环境下用 execCommand 兜底），并且要给回执：
    这条气泡站在转录流里、会随着新消息滚走，没有地方留一个就地的「已复制」，
    所以回执只能是 toast。
  */
  it("Given 非安全上下文没有 Clipboard API, When 点「复制文本」, Then 兜底真的复制并给回执", async () => {
    const succeeded = vi.spyOn(toast, "success").mockClear();
    removeClipboard();
    const selectedAtCopy = installCopyCommandModel();

    render(
      <SendFailureBubble
        failure={{ id: "f1", text: "rerun the migration", kind: "rejected" }}
        onRetry={() => {}}
        onDiscard={() => {}}
      />,
    );
    fireEvent.click(screen.getByTestId("send-failure-copy"));

    await waitFor(() => {
      expect(selectedAtCopy).toEqual(["rerun the migration"]);
    });
    expect(succeeded.mock.calls[0]?.[0]).toBe("Message text copied");
  });

  it("Given 一条复制通道都没有, When 点「复制文本」, Then 不谎报成功", async () => {
    const succeeded = vi.spyOn(toast, "success").mockClear();
    const failed = vi.spyOn(toast, "error").mockClear();
    removeClipboard();
    Object.defineProperty(document, "execCommand", {
      configurable: true,
      value: vi.fn().mockReturnValue(false),
    });

    render(
      <SendFailureBubble
        failure={{ id: "f1", text: "rerun the migration", kind: "rejected" }}
        onRetry={() => {}}
        onDiscard={() => {}}
      />,
    );
    fireEvent.click(screen.getByTestId("send-failure-copy"));

    await waitFor(() => {
      expect(failed.mock.calls[0]?.[0]).toBe("Could not copy the message text");
    });
    expect(succeeded).not.toHaveBeenCalled();
  });
});

/*
  弱网规格 2026-11-20 决策 12 / 13：「还不是正式消息」的那一条与真用户消息同一形态
  —— 同一个消息外壳、同一列对齐，区别只在边与小字。发送中那一档靠虚线边说「还在
  路上」；虚线不能用分隔线色（docs/design.md「Structural lines」）。
*/
describe("发送中那一条：与真用户消息同列，虚线边 + 小字", () => {
  it("Given 发送中, When 渲染, Then 读屏读得到「发送中」、没有撤销、边是非分隔线色的虚线", () => {
    render(
      <PendingSendBubble state="sending" text="deploy" onCancel={() => {}} />,
    );

    const row = screen.getByTestId("send-sending");
    expect(row.getAttribute("role")).toBe("status");
    expect(row.textContent).toContain("Sending…");
    expect(within(row).getByText("deploy")).toBeTruthy();
    expect(meAvatarIn(row)).toBeTruthy();
    // 已经发出去了，没有「撤销」可言。
    expect(within(row).queryByTestId("send-pending-cancel")).toBeNull();
    const classes = [row, ...Array.from(row.querySelectorAll("*"))].flatMap(
      (el) => Array.from(el.classList),
    );
    expect(classes).toContain("border-dashed");
    // 分隔线色一族（border-border / border-*-border）不许出现。
    expect(classes.some((c) => /^border-(?:.+-)?border(?:\/|$)/.test(c))).toBe(
      false,
    );
  });

  it("Given 手机那一档对齐, When 渲染发送中与排队那两条, Then 都排在尾侧，排队那条仍可撤销", () => {
    render(
      <>
        <PendingSendBubble
          state="sending"
          align="end"
          text="a"
          onCancel={() => {}}
        />
        <PendingSendBubble align="end" text="b" onCancel={() => {}} />
      </>,
    );

    expect(screen.getByTestId("send-sending").getAttribute("data-align")).toBe(
      "end",
    );
    const queued = screen.getByTestId("send-pending");
    expect(queued.getAttribute("data-align")).toBe("end");
    expect(queued.textContent).toContain("Will send once connected");
    expect(within(queued).getByTestId("send-pending-cancel")).toBeTruthy();
  });

  /*
    规格「排队态外观」：三种「还不是正式消息」的态在手机上与真用户消息同一列，
    「区别只在虚线边与小字」—— 排队那条也是虚线边，不再是一块灰底。桌面不在这一条
    里（硬约束：桌面上看得见的只改两处），排队那条照旧是灰底那一块。
  */
  it("Given 手机那一档对齐, When 渲染排队那条, Then 与发送中同一种记号：非分隔线色的虚线边、没有灰底", () => {
    render(<PendingSendBubble align="end" text="b" onCancel={() => {}} />);

    const queued = screen.getByTestId("send-pending");
    const classes = [
      queued,
      ...Array.from(queued.querySelectorAll("*")),
    ].flatMap((el) => Array.from(el.classList));
    expect(classes).toContain("border-dashed");
    expect(classes).not.toContain("bg-field-fill");
    expect(classes.some((c) => /^border-(?:.+-)?border(?:\/|$)/.test(c))).toBe(
      false,
    );
  });

  it("Given 不给对齐（桌面）, When 渲染排队那条, Then 照旧是灰底那一块、不描虚线", () => {
    render(<PendingSendBubble text="b" onCancel={() => {}} />);

    const queued = screen.getByTestId("send-pending");
    const classes = [
      queued,
      ...Array.from(queued.querySelectorAll("*")),
    ].flatMap((el) => Array.from(el.classList));
    expect(classes).toContain("bg-field-fill");
    expect(classes).not.toContain("border-dashed");
  });

  it("Given 不给对齐（桌面）, When 渲染, Then 跟真用户消息一样在起始侧", () => {
    render(<PendingSendBubble state="sending" text="a" onCancel={() => {}} />);
    expect(
      screen.getByTestId("send-sending").getAttribute("data-align"),
    ).toBeNull();
  });
});

/*
  规格 2026-11-25 H8：失败的那一条与发送中的那一条同侧——手机上发送中排在尾侧，失败
  之后不该跳回起始侧。C4：大图发送中那一条显示「已传 / 共」进度环，不给「取消」
  （浏览器撤不回已经交给 WebSocket 的帧）。
*/
describe("失败那一条的对齐与大图进度", () => {
  it("Given 手机那一档对齐, When 渲染失败那条, Then 与发送中同在尾侧", () => {
    render(
      <SendFailureBubble
        align="end"
        failure={{ id: "f1", text: "x", kind: "notSent" }}
        onRetry={() => {}}
        onDiscard={() => {}}
      />,
    );
    expect(screen.getByTestId("send-failure").getAttribute("data-align")).toBe(
      "end",
    );
  });

  it("Given 不给对齐（桌面）, When 渲染失败那条, Then 照旧在起始侧", () => {
    render(
      <SendFailureBubble
        failure={{ id: "f1", text: "x", kind: "notSent" }}
        onRetry={() => {}}
        onDiscard={() => {}}
      />,
    );
    expect(
      screen.getByTestId("send-failure").getAttribute("data-align"),
    ).not.toBe("end");
  });

  it("Given 发送中带上传进度, When 渲染, Then 进度环报百分比并写出已传 / 共，没有任何按钮", () => {
    render(
      <PendingSendBubble
        state="sending"
        text="大图"
        progress={{ sent: 1_500_000, total: 6_000_000 }}
      />,
    );
    const bubble = screen.getByTestId("send-sending");
    const ring = within(bubble).getByTestId("send-upload-progress");
    expect(ring.getAttribute("role")).toBe("progressbar");
    expect(ring.getAttribute("aria-valuenow")).toBe("25");
    expect(ring.textContent).toContain("1.5");
    expect(ring.textContent).toContain("6");
    expect(within(bubble).queryByRole("button")).toBeNull();
  });

  it("Given 发送中不带进度, When 渲染, Then 没有进度环", () => {
    render(<PendingSendBubble state="sending" text="一句话" />);
    expect(screen.queryByTestId("send-upload-progress")).toBeNull();
  });
});

/*
  -32009（agentred 与 server 的同步版本不一致）：发消息在送出之前就被拒，重发是
  干净的；气泡把两端各自的版本都写出来，不判断哪一端更旧。
*/
describe("同步版本不一致的失败气泡", () => {
  it("Given both versions, When the bubble renders, Then it shows them, keeps the text and offers resend", async () => {
    const i18n = (await import("@/i18n")).default;
    await i18n.changeLanguage("en");
    render(
      <SendFailureBubble
        failure={{
          id: "f1",
          text: "rerun the migration",
          kind: "syncVersionMismatch",
          syncVersions: { server: "0.2.0", agentred: "0.1.0" },
        }}
        machineName="Studio"
        onRetry={() => {}}
        onDiscard={() => {}}
      />,
    );
    const bubble = screen.getByTestId("send-failure");
    expect(bubble.getAttribute("data-failure-kind")).toBe(
      "syncVersionMismatch",
    );
    expect(bubble.textContent).toContain("This message was not sent");
    expect(bubble.textContent).toContain(
      "agentred and the server use different versions: the server uses 0.2.0, agentred uses 0.1.0. Both sides must use the same version.",
    );
    expect(bubble.textContent).toContain("rerun the migration");
    expect(
      within(bubble).getByTestId("send-failure-retry").textContent,
    ).toContain("Resend");
  });

  it("Given no versions, When the bubble renders, Then it shows no empty version", async () => {
    const i18n = (await import("@/i18n")).default;
    await i18n.changeLanguage("en");
    render(
      <SendFailureBubble
        failure={{ id: "f1", text: "x", kind: "syncVersionMismatch" }}
        onRetry={() => {}}
        onDiscard={() => {}}
      />,
    );
    const bubble = screen.getByTestId("send-failure");
    expect(bubble.textContent).toContain(
      "agentred and the server use different versions. Both sides must use the same version.",
    );
    expect(bubble.textContent).not.toContain("the server uses");
    expect(bubble.textContent).toContain("This message was not sent");
  });
});
