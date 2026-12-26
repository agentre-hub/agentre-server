import { vi } from "vitest";

import { makeDevice } from "@/__tests__/review-fixtures";

import type { ConsoleToolWindowSession } from "../session";

/** 交给工具窗的那一份会话：设备在线、目录已知、还没连上中继。各用例只写自己关心的。 */
export function makeConsoleSession(
  overrides: Partial<ConsoleToolWindowSession> = {},
): ConsoleToolWindowSession {
  const cwd = overrides.cwd ?? "/srv/work";
  return {
    conversation: "019378a0-0000-7000-8000-000000000001",
    projectId: "p1",
    savedToAccount: true,
    messages: [],
    events: [],
    earlier: {
      source: "mirror",
      history: 0,
      hasBefore: false,
      loading: false,
      capped: false,
      failed: false,
      failures: 0,
      oldestSeq: 1,
    },
    loadEarlier: vi.fn(),
    scrollRef: { current: null },
    scrollToMessage: vi.fn(),
    jumpToBottom: vi.fn(),
    info: {
      agent: null,
      modelLabel: "",
      reasoningEffort: "",
      permissionMode: "",
      contextWindow: 0,
      cliSessionId: "",
    },
    arrange: {
      context: { removed: false, ready: true, backendType: "", sandbox: "" },
      agentName: undefined,
      sendNow: vi.fn(),
    },
    device: makeDevice({ fingerprint: "fp-1", online: true }),
    deviceOnline: true,
    client: null,
    cwd,
    refreshCwd: async () => cwd,
    askOrigin: async () => "",
    openFile: vi.fn(() => true),
    turnEpoch: 0,
    ...overrides,
  };
}
