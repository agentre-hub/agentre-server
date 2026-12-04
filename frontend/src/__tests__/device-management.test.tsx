import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import i18n from "@/i18n";
import Devices from "@/pages/Devices";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const mockedApi = vi.mocked(api);

// Devices 现在也套 AuthLayout，顶栏里的 AppControls 要从 context 取主题。
function renderDevices() {
  return render(
    <MemoryRouter>
      <Devices />
    </MemoryRouter>,
    { wrapper: ThemeProvider },
  );
}

const listResponse = {
  devices: [
    {
      id: 1,
      name: "nuc-01",
      kind: "agentred",
      platform: "linux",
      version: "0.4.0",
      fingerprint: "fp-1",
      last_seen_at: 1754000000000,
      status: 1,
      online: true,
      is_this_device: false,
    },
    {
      id: 2,
      name: "laptop",
      kind: "desktop",
      platform: "darwin",
      version: "0.3.0",
      fingerprint: "fp-2",
      last_seen_at: 1753990000000,
      status: 1,
      online: false,
      is_this_device: true,
    },
  ],
};

/**
 * 撤销入口在行级更多菜单（规格「设备」节）：打开某行菜单 → 点「撤销」→ 确认框。
 */
async function openRevokeDialog(deviceName: string) {
  const row = screen
    .getByText(deviceName)
    .closest('[data-testid^="device-row-"]') as HTMLElement;
  // Radix 的菜单开在 pointerdown 上，不是 click。
  fireEvent.pointerDown(
    within(row).getByRole("button", { name: `Actions for ${deviceName}` }),
    { button: 0, ctrlKey: false },
  );
  // 菜单走 Portal 挂在 body 上，不在这张卡里面找。
  const menu = await screen.findByRole("menu");
  fireEvent.click(within(menu).getByRole("menuitem", { name: "Revoke" }));
  return screen.findByRole("dialog");
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
});

describe("device management page", () => {
  it("lists every device with name, kind, platform, last-active and status", async () => {
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/devices") return listResponse;
      throw new Error("unexpected call: " + path);
    });

    renderDevices();

    expect(await screen.findByText("nuc-01")).toBeTruthy();
    expect(screen.getByText("laptop")).toBeTruthy();
    // 参与派发的两台走共享包的设备行：类型、系统写在副行。
    const nucCard = screen
      .getByText("nuc-01")
      .closest('[data-testid^="device-row-"]') as HTMLElement;
    const laptopCard = screen
      .getByText("laptop")
      .closest('[data-testid^="device-row-"]') as HTMLElement;
    expect(within(nucCard).getByText("agentred")).toBeTruthy();
    expect(within(nucCard).getByText("linux")).toBeTruthy();
    expect(within(laptopCard).getByText("Desktop")).toBeTruthy();
    expect(within(laptopCard).getByText("darwin")).toBeTruthy();
    // 在线态来自 API 的 online 字段（真实中继在线态），不是 status 推算（R20）：
    // 逐行断言；desktop 离线要表达 App 未运行，而不是笼统的机器离线。
    expect(within(nucCard).getByLabelText("Online")).toBeTruthy();
    expect(within(laptopCard).getByText(/Agentre isn't running/)).toBeTruthy();
  });

  it("revoke confirmation carries the R4 delay note, then revokes and removes the device", async () => {
    let revoked = false;
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/devices") {
        return revoked
          ? { devices: listResponse.devices.filter((d) => d.id !== 1) }
          : listResponse;
      }
      if (path === "/v1/oauth/token/revoke") {
        revoked = true;
        return {};
      }
      throw new Error("unexpected call: " + path);
    });

    renderDevices();
    await screen.findByText("nuc-01");

    const dialog = await openRevokeDialog("nuc-01");
    // 标题点名是哪一台（撤销确认是模态、盖住整页，用户已经看不见自己点的是哪行）。
    expect(within(dialog).getByText("Revoke nuc-01?")).toBeTruthy();
    const body =
      within(dialog).getByText(/can no longer refresh/i).textContent ?? "";
    expect(body).toMatch(/can no longer refresh/i);
    expect(body).toMatch(/offline/i);
    expect(body).toMatch(/still be accepted/i);
    expect(body).toMatch(/not instant/i);

    fireEvent.click(within(dialog).getByRole("button", { name: "Revoke" }));

    await waitFor(() => {
      expect(mockedApi).toHaveBeenCalledWith(
        "/v1/oauth/token/revoke",
        expect.objectContaining({
          method: "POST",
          body: expect.stringContaining('"device_id":1'),
        }),
      );
    });
    await waitFor(() => {
      expect(screen.queryByText("nuc-01")).toBeNull();
    });
    expect(screen.getByText("laptop")).toBeTruthy();
  });

  // 列表加载失败必须说出来。只认 ApiError 会让「代理返回非 JSON 的 502」「浏览器离线」
  // 这类 SyntaxError / TypeError 被静默吞掉，而 finally 照样把 loading 置 false ——
  // 空态如今就是自动展开的添加引导，于是名下设备一台没少的用户会被请去加第一台。
  it("reports a load failure instead of rendering the empty state", async () => {
    mockedApi.mockImplementation(async () => {
      throw new SyntaxError("Unexpected token '<' ... is not valid JSON");
    });

    renderDevices();

    expect(
      await screen.findByText("Could not load your devices."),
    ).toBeTruthy();
    expect(screen.queryByTestId("add-device-guide")).toBeNull();
  });

  it("keeps the device and shows an error when revoke fails", async () => {
    let calls = 0;
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/devices") return listResponse;
      if (path === "/v1/oauth/token/revoke") {
        calls += 1;
        throw new Error("boom");
      }
      throw new Error("unexpected call: " + path);
    });

    renderDevices();
    await screen.findByText("nuc-01");

    const dialog = await openRevokeDialog("nuc-01");
    fireEvent.click(within(dialog).getByRole("button", { name: "Revoke" }));

    await waitFor(() => expect(calls).toBe(1));
    expect(
      within(dialog).getByText(
        "Could not revoke this device. Please try again.",
      ),
    ).toBeTruthy();
    // 「keeps the device」这一半也要断言：撤销失败时那一行不能被乐观地移掉。
    expect(screen.getByText("nuc-01")).toBeTruthy();
  });

  // 规格「设备」节：不可撤销的设备不显示撤销动作。已撤销（status≠ACTIVE）的
  // 设备没有可撤销的凭据，行级菜单里不能出现「撤销」。
  it("a revoked device shows no revoke action in its row menu", async () => {
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/devices")
        return {
          devices: [
            {
              id: 7,
              name: "retired",
              kind: "agentred",
              platform: "linux",
              version: "0.2.0",
              fingerprint: "fp-7",
              last_seen_at: 1753000000000,
              status: 2,
              online: false,
              is_this_device: false,
            },
          ],
        };
      throw new Error("unexpected call: " + path);
    });

    renderDevices();
    const row = (await screen.findByText("retired")).closest(
      '[data-testid^="device-row-"]',
    ) as HTMLElement;

    // 已撤销行连行级菜单都不渲染（没有可做的动作）
    expect(
      within(row).queryByRole("button", { name: /^Actions for / }),
    ).toBeNull();
  });
});

/**
 * 撤销是这一页最重的不可逆动作，而它的入口是行菜单里一个浮层、确认框是模态、
 * 盖住整页 —— 按下去那一刻用户已经看不见自己点的是哪一行了。标题与正文却一个
 * 插值都没有，四台名字相近的机器摆在一起时这是真会点错的。
 *
 * 行菜单的可访问名同理：每一行都念「行操作」，读屏用户听到 N 遍同一句话，
 * 没有一处能分辨是谁的。同一个仓库里项目组头那边用的已经是带名字的插值。
 */
describe("设备页:撤销要点名是哪一台", () => {
  it("确认框的标题带机器名，正文补上平台/版本/最后在线", async () => {
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/devices") return listResponse;
      throw new Error("unexpected call: " + path);
    });
    renderDevices();
    await screen.findByText("nuc-01");

    const dialog = await openRevokeDialog("nuc-01");
    expect(within(dialog).getByText(/nuc-01/)).toBeTruthy();
    const facts = within(dialog).getByTestId("revoke-device-facts").textContent;
    expect(facts).toMatch(/linux/);
    expect(facts).toMatch(/0\.4\.0/);
  });

  /**
   * 「上次在线」只在它不在线时说，而且说相对时刻（共享设备行的说法）：在线徽标来自
   * Redis 的在线登记，`last_seen_at` 却是中继保持连接期间不刷新的库字段——两者并排就成了
   * 「在线 · 1 小时前」这种自相矛盾的副行。
   */
  it("离线的设备说上次在线的相对时刻，在线的设备不说时间", async () => {
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/devices") return listResponse;
      throw new Error("unexpected call: " + path);
    });
    renderDevices();
    const laptop = (await screen.findByText("laptop")).closest(
      '[data-testid^="device-row-"]',
    ) as HTMLElement;
    const nuc = screen
      .getByText("nuc-01")
      .closest('[data-testid^="device-row-"]') as HTMLElement;

    const offline = within(laptop).getByText(/Last online/);
    expect(offline.textContent).not.toMatch(/\d{4}/); // 不出现年份
    expect(within(nuc).queryByText(/Last online/)).toBeNull();
    expect(nuc.textContent).not.toMatch(/ago/);
  });

  it("每一行的菜单各自报出是哪台机器的菜单", async () => {
    mockedApi.mockImplementation(async (path) => {
      if (path === "/v1/devices") return listResponse;
      throw new Error("unexpected call: " + path);
    });
    renderDevices();
    await screen.findByText("nuc-01");

    expect(
      screen.getByRole("button", { name: "Actions for nuc-01" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", { name: "Actions for laptop" }),
    ).toBeTruthy();
  });
});
