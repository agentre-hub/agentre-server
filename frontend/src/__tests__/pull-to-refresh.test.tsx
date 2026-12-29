/**
 * 手机列表页的下拉刷新：装到主屏幕后没有浏览器的刷新键，停在旧数据上时要有一个
 * 自己动手的办法。手势挂在外壳的主区上，各页（含共享包里的面板）不用各写一遍。
 */
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import * as React from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { PullToRefresh } from "@/components/console/PullToRefresh";
import i18n from "@/i18n";

function Harness({ onRefresh }: { onRefresh: () => Promise<void> }) {
  const ref = React.useRef<HTMLElement>(null);
  return (
    <>
      <main ref={ref}>
        <div data-testid="list" style={{ overflowY: "auto" }}>
          <button type="button">row</button>
        </div>
      </main>
      <PullToRefresh targetRef={ref} onRefresh={onRefresh} />
    </>
  );
}

/** 从列表里的一行起手，拖 (dx, dy) 后松开。 */
function drag(dy: number, dx = 0) {
  const row = screen.getByText("row");
  const at = (x: number, y: number) => ({ clientX: x, clientY: y });
  fireEvent.touchStart(row, { touches: [at(100, 100)] });
  fireEvent.touchMove(row, { touches: [at(100 + dx / 2, 100 + dy / 2)] });
  fireEvent.touchMove(row, { touches: [at(100 + dx, 100 + dy)] });
  fireEvent.touchEnd(row, { touches: [] });
}

/** 列表此刻往下让了多少像素。 */
const offset = () =>
  Number(
    /translateY\(([\d.]+)px\)/.exec(
      screen.getByTestId("list").style.transform,
    )?.[1] ?? 0,
  );
const indicator = () => screen.getByTestId("pull-to-refresh");

describe("下拉刷新", () => {
  let finish: () => void;
  let onRefresh: ReturnType<typeof vi.fn<() => Promise<void>>>;
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    onRefresh = vi.fn(() => new Promise<void>((done) => (finish = done)));
  });
  afterEach(cleanup);

  it("Given 列表在顶上, When 往下拉够远再松手, Then 刷新一次，读完才收起，期间再拉不重复发", async () => {
    render(<Harness onRefresh={onRefresh} />);
    drag(220);
    expect(onRefresh).toHaveBeenCalledTimes(1);
    expect(indicator().getAttribute("data-phase")).toBe("refreshing");
    expect(screen.getByRole("status").textContent).toBe("Refreshing…");

    drag(220);
    expect(onRefresh).toHaveBeenCalledTimes(1);

    await act(async () => finish());
    expect(indicator().getAttribute("data-phase")).toBe("idle");
    expect(screen.getByRole("status").textContent).toBe("");
  });

  it("When 手指往下拉, Then 列表跟着往下走、越拉越沉，刷新时停在让出转圈的位置，结束后回到原位", async () => {
    render(<Harness onRefresh={onRefresh} />);
    const row = screen.getByText("row");
    const at = (y: number) => ({ touches: [{ clientX: 100, clientY: y }] });
    fireEvent.touchStart(row, at(100));
    // 拦下默认行为：iOS 自己的回弹会和这里的位移叠成两倍。
    expect(fireEvent.touchMove(row, at(160))).toBe(false);
    const first = offset();
    fireEvent.touchMove(row, at(220));
    const second = offset();
    expect(first).toBeGreaterThan(0);
    expect(first).toBeLessThan(60);
    expect(second - first).toBeLessThan(first);

    fireEvent.touchMove(row, at(500));
    const stretched = offset();
    fireEvent.touchEnd(row, { touches: [] });
    expect(offset()).toBeGreaterThan(0);
    expect(offset()).toBeLessThan(stretched);

    await act(async () => finish());
    expect(offset()).toBe(0);
  });

  it("When 往上推, Then 不拦，正常滚动", () => {
    render(<Harness onRefresh={onRefresh} />);
    const row = screen.getByText("row");
    const at = (y: number) => ({ touches: [{ clientX: 100, clientY: y }] });
    fireEvent.touchStart(row, at(300));
    expect(fireEvent.touchMove(row, at(200))).toBe(true);
    expect(offset()).toBe(0);
  });

  it("Given 拉得不够远、横着划、往上推, When 松手, Then 什么都不发生", () => {
    render(<Harness onRefresh={onRefresh} />);
    drag(40);
    drag(120, 300);
    drag(-220);
    expect(onRefresh).not.toHaveBeenCalled();
    expect(indicator().getAttribute("data-phase")).toBe("idle");
  });

  it("Given 列表已经往下滚过, When 往下拉, Then 那是在往回滚，不刷新", () => {
    render(<Harness onRefresh={onRefresh} />);
    screen.getByTestId("list").scrollTop = 300;
    drag(220);
    expect(onRefresh).not.toHaveBeenCalled();
  });

  it("Given 刷新失败, Then 指示照样收起", async () => {
    render(<Harness onRefresh={() => Promise.reject(new Error("offline"))} />);
    await act(async () => drag(220));
    expect(indicator().getAttribute("data-phase")).toBe("idle");
  });
});
