/**
 * 大纲点一轮：转录滚到那一条，之后流式输出不把人拉回底部；回到底部后照旧跟随。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { useEffect, useState } from "react";
import { expect, it } from "vitest";

import type { SessionEventFrame } from "@/components/session/transcriptFrame";
import { useTranscriptScrollback } from "@/components/session/useTranscriptScrollback";

const VIEWPORT = 500;
let height = 0;
const harness = {} as {
  scrollAway: (scroll: () => void) => void;
  stream: () => void;
};

function Harness() {
  const [events, setEvents] = useState<SessionEventFrame[]>([]);
  const { scrollRef, onScroll, atBottom, scrollAway } = useTranscriptScrollback(
    {
      did: 1,
      sid: "a",
      originProp: undefined,
      events,
      setEvents,
      clientRef: { current: null },
      originRef: { current: undefined },
    },
  );
  useEffect(() => {
    harness.scrollAway = scrollAway;
    harness.stream = () => {
      height += 100;
      setEvents((prev) => [...prev, {} as SessionEventFrame]);
    };
  }, [scrollAway]);
  return (
    <div
      data-testid="scroll"
      data-at-bottom={atBottom}
      ref={(el) => {
        if (el) {
          Object.defineProperty(el, "scrollHeight", {
            configurable: true,
            get: () => height,
          });
          Object.defineProperty(el, "clientHeight", {
            configurable: true,
            get: () => VIEWPORT,
          });
        }
        scrollRef.current = el;
      }}
      onScroll={onScroll}
    />
  );
}

it("Given 正钉在底部流式输出, When 从大纲跳走, Then 不再被拉回；滚回底部后重新跟随", () => {
  height = 4_000;
  render(<Harness />);
  const el = screen.getByTestId("scroll");
  act(() => harness.stream());
  expect(el.scrollTop).toBe(height);

  act(() => harness.scrollAway(() => (el.scrollTop = 200)));
  // 这一次写的 scroll 事件还没送到，流式输出就先提交了一次。
  act(() => harness.stream());
  expect(el.scrollTop).toBe(200);
  fireEvent.scroll(el);
  act(() => harness.stream());
  expect(el.scrollTop).toBe(200);
  expect(el.dataset.atBottom).toBe("false");

  el.scrollTop = height - VIEWPORT;
  fireEvent.scroll(el);
  expect(el.dataset.atBottom).toBe("true");
  act(() => harness.stream());
  expect(el.scrollTop).toBe(height);
});

it("Given 跳完就在底部（内容不满一屏）, Then 照旧跟随，不留下「回到底部」", () => {
  height = 300;
  render(<Harness />);
  const el = screen.getByTestId("scroll");
  act(() => harness.scrollAway(() => (el.scrollTop = 0)));
  expect(el.dataset.atBottom).toBe("true");
});
