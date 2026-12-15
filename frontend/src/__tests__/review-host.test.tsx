import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { describe, expect, it } from "vitest";
import type { ReviewOrigin } from "@agentre-hub/agentre-ui";

import { useReviewNav } from "@/components/reviews/ReviewHost";

const CID = "01a0ae6a-4e9e-7d68-92ee-0ec6937b6db8";

function Probe({ origin }: { origin?: ReviewOrigin }) {
  const nav = useReviewNav();
  const location = useLocation();
  return (
    <>
      <button
        type="button"
        data-testid="open"
        onClick={() => nav.openSession?.(CID, origin)}
      >
        open
      </button>
      <div data-testid="loc">{location.pathname + location.search}</div>
    </>
  );
}

function openWith(origin?: ReviewOrigin): string {
  render(
    <MemoryRouter initialEntries={["/reviews/rev-1"]}>
      <Probe origin={origin} />
    </MemoryRouter>,
  );
  fireEvent.click(screen.getByTestId("open"));
  return screen.getByTestId("loc").textContent ?? "";
}

describe("useReviewNav.openSession", () => {
  it("来源会话带设备标记时走 sessionAddress 的 device 参数", () => {
    expect(
      openWith({
        kind: "session",
        sessionId: CID,
        title: "远端会话",
        agent: { kind: "me" },
        device: "11",
      }),
    ).toBe(`/chat/${CID}?device=11`);
  });

  it("没有设备标记时保留普通会话地址", () => {
    expect(
      openWith({
        kind: "session",
        sessionId: CID,
        title: "已保存会话",
        agent: { kind: "me" },
      }),
    ).toBe(`/chat/${CID}`);
  });

  it("宿主没给 origin 时保留普通会话地址", () => {
    expect(openWith()).toBe(`/chat/${CID}`);
  });

  it("设备标识不是正整数时保留普通会话地址", () => {
    expect(
      openWith({
        kind: "session",
        sessionId: CID,
        title: "未知设备",
        agent: { kind: "me" },
        device: "dev-abc",
      }),
    ).toBe(`/chat/${CID}`);
  });
});
