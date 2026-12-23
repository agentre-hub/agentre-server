import { render } from "@testing-library/react";
import type { ComponentProps } from "react";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";

import SessionScrollBody from "@/components/session/SessionScrollBody";
import type { SessionViewStatus } from "@/lib/sessionView";

import "@/i18n";

const transcript = vi.hoisted(() => ({ readOnly: [] as unknown[] }));
vi.mock("@/components/session/Transcript", () => ({
  default: ({ readOnly }: { readOnly?: boolean }) => {
    transcript.readOnly.push(readOnly);
    return null;
  },
}));

type Props = ComponentProps<typeof SessionScrollBody>;

function transcriptReadOnly(status: SessionViewStatus) {
  transcript.readOnly.length = 0;
  render(
    <MemoryRouter>
      <SessionScrollBody
        {...({
          conversationId: "c1",
          status,
          scrollRef: { current: null },
          contentRef: { current: null },
          getScrollElement: () => null,
          atBottom: true,
          jumpToBottom: () => {},
          earlier: { loading: false, failed: false, capped: false },
          history: { settled: true, loaded: true },
          messages: [{ id: 1, role: "assistant", blocks: [] }],
          relayState: "disconnected",
          ready: true,
          decisions: {
            transcriptPorts: {},
            panelPorts: {},
            waiters: { toolPermissions: [], askUserQuestions: [] },
          },
          send: { failedSends: [] },
          onReconnect: () => {},
        } as unknown as Props)}
      />
    </MemoryRouter>,
  );
  return transcript.readOnly.at(-1);
}

// 界面插件的调用在只读会话里被拒成「只读」；设备只是离线时要说「设备离线」，由连接那一层回答。
describe("转录何时算只读", () => {
  it.each([
    ["connected", false],
    ["machineOffline", false],
    ["desktopAppNotRunning", false],
    ["deviceRevoked", true],
  ] as const)("Given %s，Then 只读是 %s", (status, readOnly) => {
    expect(transcriptReadOnly(status)).toBe(readOnly);
  });
});
