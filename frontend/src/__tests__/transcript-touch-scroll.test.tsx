/**
 * 手指按着转录时不改写滚动位置：对话正在输出时，每长一截就写回底部一次，慢慢往上翻
 * 的那一下永远走不出「在底部」的容差，看起来就是滚不动（iOS 上那次写还会掐断手势）。
 */
import { act, fireEvent, render, screen } from "@testing-library/react";
import { useEffect, useState } from "react";
import { expect, it } from "vitest";

import type { SessionEventFrame } from "@/components/session/transcriptFrame";
import { useTranscriptScrollback } from "@/components/session/useTranscriptScrollback";

const VIEWPORT = 500;
let height = 0;
let stream = () => {};

function Harness() {
  const [events, setEvents] = useState<SessionEventFrame[]>([]);
  const [rowMounted, setRowMounted] = useState(true);
  const { scrollRef, onScroll, onTouchStart, atBottom } =
    useTranscriptScrollback({
      did: 1,
      sid: "a",
      originProp: undefined,
      events,
      setEvents,
      clientRef: { current: null },
      originRef: { current: undefined },
    });
  useEffect(() => {
    stream = () => {
      height += 10;
      setEvents((prev) => [...prev, {} as SessionEventFrame]);
    };
  }, []);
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
      onTouchStart={onTouchStart}
    >
      {rowMounted ? <p data-testid="row">row</p> : null}
      <button onClick={() => setRowMounted(false)}>unmount-row</button>
    </div>
  );
}

function setup() {
  height = 4_000;
  render(<Harness />);
  const el = screen.getByTestId("scroll");
  act(() => stream());
  // jsdom 不夹滚动位置，照浏览器的样子停在真正的底。
  el.scrollTop = height - VIEWPORT;
  fireEvent.scroll(el);
  return { el, row: screen.getByTestId("row") };
}

/** 手指带着页面往回走一点，浏览器报一次滚动。 */
function drag(el: HTMLElement, px: number) {
  el.scrollTop -= px;
  fireEvent.scroll(el);
}

it("Given 对话正在输出, When 手指按着慢慢往上翻, Then 位置只听手指的，松手后也不被拉回", () => {
  const { el, row } = setup();
  const start = el.scrollTop;
  fireEvent.touchStart(row, { touches: [{ identifier: 1 }] });
  for (let i = 1; i <= 10; i += 1) {
    drag(el, 3);
    act(() => stream());
    expect(el.scrollTop).toBe(start - i * 3);
  }
  expect(el.dataset.atBottom).toBe("false");
  fireEvent.touchEnd(row, { touches: [] });
  act(() => stream());
  expect(el.scrollTop).toBe(start - 30);
});

it("Given 对话正在输出, When 手指每次只挪 1px 地往上翻, Then 松手后不被拉回", () => {
  const { el, row } = setup();
  const start = el.scrollTop;
  fireEvent.touchStart(row, { touches: [{ identifier: 1 }] });
  for (let i = 0; i < 40; i += 1) {
    drag(el, 1);
    act(() => stream());
  }
  fireEvent.touchEnd(row, { touches: [] });
  act(() => stream());
  expect(el.scrollTop).toBe(start - 40);
  expect(el.dataset.atBottom).toBe("false");
});

it("Given 手指只是按住没有往上翻, When 松手, Then 补上按住期间长出来的内容，继续跟随", () => {
  const { el, row } = setup();
  const start = el.scrollTop;
  fireEvent.touchStart(row, { touches: [{ identifier: 1 }] });
  act(() => stream());
  expect(el.scrollTop).toBe(start);
  fireEvent.touchEnd(row, { touches: [] });
  expect(el.scrollTop).toBe(height);
  act(() => stream());
  expect(el.scrollTop).toBe(height);
});

it("Given 按着的那一行中途被换掉, When 松手, Then 照样算松手，跟随恢复", () => {
  const { el, row } = setup();
  fireEvent.touchStart(row, { touches: [{ identifier: 1 }] });
  fireEvent.click(screen.getByText("unmount-row"));
  expect(row.isConnected).toBe(false);
  // 触摸事件一直发给按下时的那个元素，它已经不在文档里，不会冒泡上来。
  fireEvent.touchEnd(row, { touches: [] });
  act(() => stream());
  expect(el.scrollTop).toBe(height);
});

it("Given 两根手指按着, When 只抬起一根, Then 仍算按着", () => {
  const { el, row } = setup();
  const start = el.scrollTop;
  fireEvent.touchStart(row, { touches: [{ identifier: 1 }] });
  fireEvent.touchStart(row, {
    touches: [{ identifier: 1 }, { identifier: 2 }],
  });
  fireEvent.touchEnd(row, { touches: [{ identifier: 2 }] });
  act(() => stream());
  expect(el.scrollTop).toBe(start);
});
