/**
 * 手机页头：所有手机页共用一份——52px（+ 顶部安全区）、通栏、白底；‹ 与 ••• 都是
 * 44×44，图标笔画对齐正文 16px 的左右沿；副行只在有内容时占位。
 *
 * 两种样子（2026-12-29）：底部菜单上的一级页没有返回键，标题靠左用大字；从别处点进来的
 * 页给 ‹，标题居中；标题本身是切换器的页恒为居中。
 */
import { fireEvent, render as rtlRender, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { MemoryRouter } from "react-router-dom";
import { describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";

import {
  PhoneHeaderButton,
  PhonePage,
  PhonePageHeader,
} from "@/components/PhonePageHeader";

/** 页头按地址认自己是不是一级页；缺省放在一个更深的页上。 */
const render = (
  ui: ReactElement,
  at: Parameters<typeof MemoryRouter>[0]["initialEntries"] = ["/org/agent/a"],
) => rtlRender(<MemoryRouter initialEntries={at}>{ui}</MemoryRouter>);

describe("PhonePageHeader", () => {
  it("52px + 顶部安全区、通栏白底（夹在白状态栏与白正文之间不留一条灰）", () => {
    render(<PhonePageHeader testId="h" title="研发部" />);
    const header = screen.getByTestId("h");
    expect(header.tagName).toBe("HEADER");
    expect(header.className).toContain(
      "h-[calc(52px_+_env(safe-area-inset-top,0px))]",
    );
    expect(header.className).toContain("pt-[env(safe-area-inset-top,0px)]");
    expect(header.className).toContain("bg-sheet");
    expect(header.className).toContain("items-center");
    expect(screen.getByRole("heading", { name: "研发部" })).toBeTruthy();
  });

  it("没给副行就不画副行那一格，标题独占垂直居中", () => {
    render(<PhonePageHeader testId="h" title="后端 Agent" />);
    expect(
      screen
        .getByTestId("h")
        .querySelector('[data-slot="phone-page-header-subtitle"]'),
    ).toBeNull();
  });

  it("副行组件渲染出空（保存态 idle）时那一格塌掉：empty:hidden", () => {
    const Nothing = () => null;
    render(
      <PhonePageHeader testId="h" title="后端 Agent" subtitle={<Nothing />} />,
    );
    const sub = screen
      .getByTestId("h")
      .querySelector('[data-slot="phone-page-header-subtitle"]');
    expect(sub).not.toBeNull();
    expect(sub!.className).toContain("empty:hidden");
    expect(sub!.childNodes).toHaveLength(0);
  });

  it("titleAs=span 时不额外造一个标题层级（外壳顶栏用）", () => {
    render(<PhonePageHeader testId="h" title="组织" titleAs="span" />);
    expect(screen.queryByRole("heading")).toBeNull();
    expect(screen.getByText("组织").tagName).toBe("SPAN");
  });
});

describe("页头的两种样子", () => {
  const layout = () => screen.getByTestId("h").getAttribute("data-layout");

  it("Given 底部菜单上的一级页, Then 没有返回键，标题靠左用大字，副行跟在后面", () => {
    render(<PhonePageHeader testId="h" title="设备" subtitle="2 台在线" />, [
      "/devices",
    ]);
    expect(layout()).toBe("large");
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
    expect(screen.getByRole("heading").className).toContain("text-2xl");
    expect(screen.getByText("2 台在线")).toBeTruthy();
  });

  it("Given 同一页是从「更多」点进来的, Then 给返回键，标题居中", () => {
    render(<PhonePageHeader testId="h" title="设备" />, [
      { pathname: "/devices", state: { phoneFrom: "/more" } },
    ]);
    expect(layout()).toBe("center");
    expect(screen.getByRole("button", { name: "Back" })).toBeTruthy();
  });

  it("Given 一级页的标题是切换器, Then 仍居中", () => {
    render(<PhonePageHeader testId="h" title="全部项目" centered />, [
      "/issues",
    ]);
    expect(layout()).toBe("center");
  });

  it("Given 一级页里又往里走了一步、自己给了返回键, Then 居中", () => {
    render(
      <PhonePageHeader testId="h" title="检查" leading={<button>‹</button>} />,
      ["/devices"],
    );
    expect(layout()).toBe("center");
  });
});

describe("PhoneHeaderButton", () => {
  it("44×44，贴左 / 贴右外移到图标笔画与正文 16px 的左右沿对齐", () => {
    const onClick = vi.fn();
    render(
      <>
        <PhoneHeaderButton edge="start" aria-label="返回" onClick={onClick}>
          ‹
        </PhoneHeaderButton>
        <PhoneHeaderButton edge="end" aria-label="更多">
          •••
        </PhoneHeaderButton>
      </>,
    );
    const back = screen.getByRole("button", { name: "返回" });
    expect(back.className).toContain("size-11");
    expect(back.className).toContain("-ml-[19px]");
    expect(screen.getByRole("button", { name: "更多" }).className).toContain(
      "-mr-4",
    );
    fireEvent.click(back);
    expect(onClick).toHaveBeenCalledOnce();
  });
});

describe("PhonePage", () => {
  it("页头在滚动区外，正文自己滚", () => {
    render(
      <PhonePage header={<PhonePageHeader testId="h" title="设置" />}>
        <p>正文</p>
      </PhonePage>,
    );
    const body = screen.getByText("正文").parentElement!;
    expect(body.getAttribute("data-slot")).toBe("phone-page-body");
    expect(body.className).toContain("overflow-y-auto");
    expect(body.contains(screen.getByTestId("h"))).toBe(false);
  });
});

describe("PhonePage 的 strip 槽", () => {
  it("细条落在页头与正文之间，在滚动区外（不随正文滚走）", () => {
    render(
      <PhonePage
        header={<PhonePageHeader testId="h" title="设置" />}
        strip={<div data-testid="strip">不稳定</div>}
      >
        <p>正文</p>
      </PhonePage>,
    );
    const header = screen.getByTestId("h");
    const strip = screen.getByTestId("strip");
    expect(header.nextElementSibling).toBe(strip);
    expect(strip.nextElementSibling?.getAttribute("data-slot")).toBe(
      "phone-page-body",
    );
  });
});

describe("页标题与导航同名（F17）", () => {
  it.each([
    ["en", "Organization"],
    ["zh-CN", "组织"],
  ])("%s：导航里的「组织」与页标题是同一个名字", async (lng, name) => {
    await i18n.changeLanguage(lng);
    expect(i18n.t("nav.org")).toBe(name);
    expect(i18n.t("org.pageTitle")).toBe(name);
    await i18n.changeLanguage("en");
  });
});
