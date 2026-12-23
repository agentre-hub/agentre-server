import { renderHook } from "@testing-library/react";
import type {
  SendSurfaceReplyInput,
  TranscriptPorts,
} from "@agentre-hub/agentre-ui";
import { describe, expect, it, vi } from "vitest";

import { useSurfaceReplyPorts } from "@/components/session/useSurfaceReplyPorts";
import type { SessionViewStatus } from "@/lib/sessionView";

const input: SendSurfaceReplyInput = {
  sessionId: 1,
  reply: {
    message: 0,
    surface: "tag:demo-box",
    index: 0,
    digest: "d",
    values: { tb: 16 },
    text: "16 TB",
  },
};

const queued = { getSnapshot: () => [], subscribe: () => () => {} };

function setup(unavailableReason?: string) {
  const base = {
    openExternalURL: vi.fn(),
    callPluginPage: vi.fn(),
    fillComposer: vi.fn(),
  } as unknown as TranscriptPorts;
  const sendRef = {
    current: vi.fn<(input: SendSurfaceReplyInput) => Promise<void>>(
      async () => {},
    ),
  };
  const view = renderHook(
    (props: {
      base: TranscriptPorts;
      reason?: string;
      status: SessionViewStatus;
    }) =>
      useSurfaceReplyPorts(props.base, {
        unavailableReason: props.reason,
        status: props.status,
        sendRef,
        queued,
      }),
    { initialProps: { base, reason: unavailableReason, status: "connected" } },
  );
  return { base, sendRef, view };
}

describe("useSurfaceReplyPorts", () => {
  it("Given 能发送，When 界面插件发出消息，Then 用当下的发送函数，排队的回话一并交出", async () => {
    const { base, sendRef, view } = setup();
    const ports = view.result.current;
    expect(ports.openExternalURL).toBe(base.openExternalURL);
    expect(ports.surfaceReplies!.unavailableReason).toBeUndefined();
    expect(ports.surfaceReplies!.queued).toBe(queued);

    const later = vi.fn(async () => {});
    sendRef.current = later;
    await ports.surfaceReplies!.send(input);
    expect(later).toHaveBeenCalledWith(input);
  });

  it("Given 发送失败，When 界面插件发出消息，Then 错误原样交给界面", async () => {
    const { sendRef, view } = setup();
    sendRef.current = vi.fn(async () => {
      throw new Error("offline");
    });
    await expect(
      view.result.current.surfaceReplies!.send(input),
    ).rejects.toThrow("offline");
  });

  it("Given 不能发送，When 界面插件发出消息，Then 带着真实原因拒绝，不调发送函数", async () => {
    const { sendRef, view } = setup("只读");
    const replies = view.result.current.surfaceReplies!;
    expect(replies.unavailableReason).toBe("只读");
    await expect(replies.send(input)).rejects.toThrow("只读");
    expect(sendRef.current).not.toHaveBeenCalled();
  });

  it("Given 设备不在线，When 插件自带页面要写，Then 调工具与填输入框都收走，恢复后又有", () => {
    const { base, view } = setup();
    expect(view.result.current.callPluginPage).toBe(base.callPluginPage);
    expect(view.result.current.fillComposer).toBe(base.fillComposer);

    view.rerender({ base, reason: "机器离线", status: "machineOffline" });
    expect(view.result.current.callPluginPage).toBeUndefined();
    expect(view.result.current.fillComposer).toBeUndefined();
    expect(view.result.current.openExternalURL).toBe(base.openExternalURL);

    view.rerender({ base, reason: undefined, status: "connected" });
    expect(view.result.current.callPluginPage).toBe(base.callPluginPage);
  });

  it("Given 什么都没变，When 宿主重新渲染，Then 端口还是同一个对象；原因变了才换", () => {
    const { base, view } = setup();
    const first = view.result.current;
    view.rerender({ base, reason: undefined, status: "connected" });
    expect(view.result.current).toBe(first);
    view.rerender({ base, reason: "未连接", status: "connected" });
    expect(view.result.current).not.toBe(first);
  });
});
