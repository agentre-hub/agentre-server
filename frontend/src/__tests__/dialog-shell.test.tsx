/** 共享弹窗外壳在控制台里的两条约定；尺寸、贴底形态与错误摆放由共享包自己的测试守。 */
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import {
  DialogShell,
  DialogShellBody,
  DialogShellHeader,
  DialogShellSubmit,
} from "@agentre-hub/agentre-ui";
import i18n from "@/i18n";

const uiText = (key: string) => i18n.t(key, { ns: "agentreUi" });

describe("弹窗外壳", () => {
  it("busy 期间头部的关闭按钮也按不动", () => {
    const onClose = vi.fn();
    render(
      <DialogShell open onOpenChange={vi.fn()} busy>
        <DialogShellHeader title="标题" onClose={onClose} busy />
        <DialogShellBody>正文</DialogShellBody>
      </DialogShell>,
    );
    const close = screen.getByRole("button", {
      name: uiText("common.close"),
    }) as HTMLButtonElement;
    expect(close.disabled).toBe(true);
    fireEvent.click(close);
    expect(onClose).not.toHaveBeenCalled();
  });
});

describe("主按钮自带 busy", () => {
  it("危险动作用 destructive，与普通主按钮分得开", () => {
    render(
      <DialogShellSubmit variant="destructive">删除项目</DialogShellSubmit>,
    );
    expect(
      screen.getByRole("button", { name: "删除项目" }).className,
    ).toContain("destructive");
  });
});
