import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { rpcMethods } from "@agentre-hub/agentre-wire";

import { api } from "@/lib/api";
import { machineTarget } from "@/lib/relayTarget";
import { ThemeProvider } from "@agentre-hub/agentre-ui";
import i18n from "@/i18n";
import Devices from "@/pages/Devices";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const mockedApi = vi.mocked(api);

// 「刷新」经中继喊那台机器自己重探（device.facts{refresh}）：借池子里的一条通道调一次。
// request 第一个实参记的是那条通道的目标（展开时端口转发也借通道，按目标与方法分开认）。
const relay = vi.hoisted(() => ({ request: vi.fn() }));
vi.mock("@/lib/relayClientPool", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  withRelayClient: async (
    target: string,
    fn: (client: {
      request: (method: unknown, params: unknown) => Promise<unknown>;
    }) => Promise<unknown>,
  ) =>
    fn({
      request: (method, params) => relay.request(target, method, params),
    }),
}));

// 设备页（规格 2026-11-25「设备页」「控制台」）：参与派发的设备按账号设备顺序列，拖动柄与
// 方向键改的就是账号顺序；展开看这台设备上报的情况，能改标签与仅此设备的 CLI 路径。控制台
// 没有「这台电脑」，也没有本机优先开关。

function device(
  id: number,
  name: string,
  kind: string,
  fields: Record<string, unknown> = {},
) {
  return {
    id,
    name,
    display_name: "",
    kind,
    platform: "linux",
    version: "1.0.0",
    fingerprint: `fp-${id}`,
    last_seen_at: 1754000000000,
    status: 1,
    online: true,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "",
    daemon_build_known: false,
    ...fields,
  };
}

const devices = [
  device(1, "studio", "desktop"),
  device(2, "builder", "agentred"),
  device(3, "agrctl-laptop", "cli"),
];

type Call = { path: string; init?: RequestInit };

function serve(overrides: Record<string, () => unknown> = {}): Call[] {
  const calls: Call[] = [];
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    calls.push({ path, init });
    const key = `${init?.method ?? "GET"} ${path}`;
    if (overrides[key]) return overrides[key]();
    switch (key) {
      case "GET /v1/devices":
        return { devices };
      case "GET /v1/engine/device-prefs":
        // 账号顺序：agentred 在前，桌面端在后；cli 不在其中。
        return {
          devices: [
            {
              device_id: 2,
              fingerprint: "fp-2",
              name: "builder",
              kind: "agentred",
              labels: ["gpu"],
            },
            {
              device_id: 1,
              fingerprint: "fp-1",
              name: "studio",
              kind: "desktop",
              labels: [],
            },
          ],
        };
      case "GET /v1/devices/facts":
        return {
          devices: [
            {
              device_id: 2,
              fingerprint: "fp-2",
              name: "builder",
              kind: "agentred",
              reported: true,
              reported_at: 1754000000000,
              report: {
                collected_at: 1754000000000,
                runtimes: [
                  {
                    runtime: "codex",
                    found: true,
                    version: "0.40.0",
                    path: "/usr/bin/codex",
                    below_minimum: false,
                    native_login: "loggedIn",
                    native_login_method: "chatgpt",
                  },
                ],
                acp_engines: null,
                service_engines: null,
                skill_packs: null,
                local_paths: null,
              },
            },
          ],
        };
      case "GET /v1/engine/profiles":
        return { profiles: [] };
      case "GET /v1/engine/device-cli-paths":
        return { cli_paths: [] };
      case "GET /v1/workspace/projects":
        return { projects: [] };
      case "PUT /v1/engine/device-prefs/order":
      case "PUT /v1/engine/device-prefs/labels":
      case "PUT /v1/engine/device-cli-paths":
        return { devices: [] };
    }
    if (path.startsWith("/v1/workspace/device-detail?"))
      return { device_id: 0, kind: "agentred", projects: [] };
    if (path.startsWith("/v1/workspace/projects/machines?"))
      return { machines: [] };
    throw new Error(`unexpected api call: ${key}`);
  });
  return calls;
}

function renderDevices(url = "/devices") {
  return render(
    <MemoryRouter initialEntries={[url]}>
      <Devices />
    </MemoryRouter>,
    { wrapper: ThemeProvider },
  );
}

function rowOrder(): string[] {
  return Array.from(
    document.querySelectorAll<HTMLElement>("[data-fingerprint]"),
  ).map((row) => row.dataset.fingerprint ?? "");
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
  mockedApi.mockReset();
  relay.request.mockReset();
});

describe("devices page in account order", () => {
  it("lists dispatch devices in account order with their labels, and no local-first switch", async () => {
    serve();
    renderDevices();

    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));
    const builder = screen.getByTestId("device-row-2");
    expect(within(builder).getByText("gpu")).toBeTruthy();
    // 控制台不是一台设备：没有「这台电脑」标记，也没有本机优先开关。
    expect(screen.queryByText("This computer")).toBeNull();
    expect(screen.queryByRole("switch")).toBeNull();
    // 不参与派发的登录仍列着（能撤销），但不在设备顺序里。
    expect(screen.getByText("agrctl-laptop")).toBeTruthy();
  });

  it("moving a row with its handle writes the whole new account order", async () => {
    const calls = serve();
    renderDevices();
    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));

    fireEvent.keyDown(screen.getByRole("button", { name: "Reorder studio" }), {
      key: "ArrowUp",
    });

    await waitFor(() => expect(rowOrder()).toEqual(["fp-1", "fp-2"]));
    const put = calls.find(
      (c) =>
        c.path === "/v1/engine/device-prefs/order" && c.init?.method === "PUT",
    );
    expect(JSON.parse(String(put?.init?.body))).toEqual({
      fingerprints: ["fp-1", "fp-2"],
    });
  });

  it("puts the order back when the write fails", async () => {
    serve({
      "PUT /v1/engine/device-prefs/order": () => {
        throw new Error("boom");
      },
    });
    renderDevices();
    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));

    fireEvent.keyDown(screen.getByRole("button", { name: "Reorder studio" }), {
      key: "ArrowUp",
    });

    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));
  });

  it("Given a prefs read already in flight, When a row is moved, Then that older read landing afterwards does not put the old order back", async () => {
    const oldOrder = {
      devices: [
        {
          device_id: 2,
          fingerprint: "fp-2",
          name: "builder",
          kind: "agentred",
          labels: [],
        },
        {
          device_id: 1,
          fingerprint: "fp-1",
          name: "studio",
          kind: "desktop",
          labels: [],
        },
      ],
    };
    let prefsReads = 0;
    let release: (v: unknown) => void = () => {};
    serve({
      "GET /v1/engine/device-prefs": () => {
        prefsReads += 1;
        if (prefsReads === 1) return oldOrder;
        return new Promise((resolve) => {
          release = resolve;
        });
      },
    });
    renderDevices();
    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));

    // 改标签之后会重读设备偏好：这一次读停在半路。
    const builder = screen.getByTestId("device-row-2");
    fireEvent.click(
      within(builder).getByRole("button", { name: "Expand builder" }),
    );
    const detail = await within(builder).findByTestId("device-facts-detail");
    const labelInput = within(detail).getByRole("textbox", { name: /label/i });
    fireEvent.change(labelInput, { target: { value: "gpu" } });
    fireEvent.keyDown(labelInput, { key: "Enter" });
    await waitFor(() => expect(prefsReads).toBe(2));

    fireEvent.keyDown(screen.getByRole("button", { name: "Reorder studio" }), {
      key: "ArrowUp",
    });
    await waitFor(() => expect(rowOrder()).toEqual(["fp-1", "fp-2"]));

    release(oldOrder);
    await new Promise((r) => setTimeout(r, 0));
    expect(rowOrder()).toEqual(["fp-1", "fp-2"]);
  });

  it("expanding shows what the device reported and saves labels and CLI paths for that device", async () => {
    const calls = serve();
    renderDevices();
    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));

    const builder = screen.getByTestId("device-row-2");
    fireEvent.click(
      within(builder).getByRole("button", { name: "Expand builder" }),
    );
    const detail = await within(builder).findByTestId("device-facts-detail");
    expect(within(detail).getByText(/Signed in · ChatGPT/)).toBeTruthy();

    fireEvent.click(
      within(detail).getByRole("button", { name: "Remove label gpu" }),
    );
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.path === "/v1/engine/device-prefs/labels" &&
            c.init?.body ===
              JSON.stringify({ fingerprint: "fp-2", labels: [] }),
        ),
      ).toBe(true),
    );

    const cliPath = await within(detail).findByLabelText("Codex CLI path");
    fireEvent.change(cliPath, { target: { value: "/opt/codex" } });
    fireEvent.blur(cliPath);
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.path === "/v1/engine/device-cli-paths" &&
            c.init?.method === "PUT" &&
            c.init?.body ===
              JSON.stringify({
                runtime: "codex",
                fingerprint: "fp-2",
                cli_path: "/opt/codex",
              }),
        ),
      ).toBe(true),
    );
  });

  it("Given a reported project path, When it is edited on the device page, Then it is written as that project's location on this device", async () => {
    const calls = serve({
      "GET /v1/devices/facts": () => ({
        devices: [
          {
            device_id: 2,
            fingerprint: "fp-2",
            name: "builder",
            kind: "agentred",
            reported: true,
            reported_at: 1754000000000,
            report: {
              collected_at: 1754000000000,
              runtimes: [],
              acp_engines: null,
              service_engines: null,
              skill_packs: null,
              local_paths: [{ project_sync_id: "p-1", path: "/srv/atlas" }],
            },
          },
        ],
      }),
      "POST /v1/workspace/org/project-locations": () => ({}),
    });
    mockedApi.mockImplementation(
      ((inner) => async (path: string, init?: RequestInit) =>
        path.startsWith("/v1/workspace/device-detail?")
          ? {
              device_id: 2,
              kind: "agentred",
              projects: [{ sync_id: "p-1", name: "Atlas", configured: true }],
            }
          : inner(path, init))(mockedApi.getMockImplementation()!),
    );
    renderDevices();
    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));

    const builder = screen.getByTestId("device-row-2");
    fireEvent.click(
      within(builder).getByRole("button", { name: "Expand builder" }),
    );
    const detail = await within(builder).findByTestId("device-facts-detail");
    const input = await within(detail).findByLabelText("Atlas path");
    fireEvent.change(input, { target: { value: "/srv/atlas-2" } });
    fireEvent.blur(input);
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.path === "/v1/workspace/org/project-locations" &&
            c.init?.method === "POST" &&
            c.init?.body ===
              JSON.stringify({
                project_sync_id: "p-1",
                device_fingerprint: "fp-2",
                path: "/srv/atlas-2",
              }),
        ),
      ).toBe(true),
    );
  });

  it("Given an online device, When Refresh is clicked, Then that machine is asked over the relay to re-probe and the page re-reads the reported facts", async () => {
    relay.request.mockResolvedValue({});
    const calls = serve();
    renderDevices();
    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));

    const builder = screen.getByTestId("device-row-2");
    fireEvent.click(
      within(builder).getByRole("button", { name: "Expand builder" }),
    );
    const detail = await within(builder).findByTestId("device-facts-detail");
    const factsReads = () =>
      calls.filter((c) => c.path === "/v1/devices/facts").length;
    const before = factsReads();

    fireEvent.click(within(detail).getByRole("button", { name: "Refresh" }));

    await waitFor(() => expect(factsReads()).toBeGreaterThan(before));
    expect(relay.request).toHaveBeenCalledWith(
      machineTarget("fp-2"),
      rpcMethods.deviceFacts,
      { refresh: true },
    );
  });

  it("Given an online desktop, When Refresh is clicked, Then that desktop is asked the same way (it answers device.facts too)", async () => {
    relay.request.mockResolvedValue({});
    serve();
    renderDevices();
    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));

    const studio = screen.getByTestId("device-row-1");
    fireEvent.click(
      within(studio).getByRole("button", { name: "Expand studio" }),
    );
    const detail = await within(studio).findByTestId("device-facts-detail");
    fireEvent.click(within(detail).getByRole("button", { name: "Refresh" }));

    await waitFor(() =>
      expect(relay.request).toHaveBeenCalledWith(
        machineTarget("fp-1"),
        rpcMethods.deviceFacts,
        { refresh: true },
      ),
    );
  });

  it("Given an offline device, When it is expanded, Then there is no Refresh (nobody would answer)", async () => {
    serve({
      "GET /v1/devices": () => ({
        devices: [
          device(1, "studio", "desktop"),
          device(2, "builder", "agentred", { online: false }),
        ],
      }),
    });
    renderDevices();
    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));

    const builder = screen.getByTestId("device-row-2");
    fireEvent.click(
      within(builder).getByRole("button", { name: "Expand builder" }),
    );
    const detail = await within(builder).findByTestId("device-facts-detail");
    expect(
      within(detail).queryByRole("button", { name: "Refresh" }),
    ).toBeNull();
  });

  it("Given an agentred, When expanded, Then its project paths come from the account's project locations and a project without one can be added", async () => {
    const calls = serve({
      "GET /v1/workspace/projects": () => ({
        projects: [
          { sync_id: "p-1", name: "Atlas" },
          { sync_id: "p-2", name: "Borealis" },
        ],
      }),
      "POST /v1/workspace/org/project-locations": () => ({}),
    });
    mockedApi.mockImplementation(
      ((inner) => async (path: string, init?: RequestInit) => {
        if (path.startsWith("/v1/workspace/device-detail?"))
          return {
            device_id: 2,
            kind: "agentred",
            projects: [{ sync_id: "p-1", name: "Atlas", configured: true }],
          };
        if (path.startsWith("/v1/workspace/projects/machines?")) {
          calls.push({ path, init });
          return path.endsWith("p-1")
            ? {
                machines: [
                  {
                    device_id: 2,
                    device_name: "builder",
                    kind: "agentred",
                    fingerprint: "fp-2",
                    online: true,
                    configured: true,
                    path: "/srv/atlas",
                    location_sync_id: "loc-1",
                  },
                ],
              }
            : { machines: [] };
        }
        return inner(path, init);
      })(mockedApi.getMockImplementation()!),
    );
    renderDevices();
    await waitFor(() => expect(rowOrder()).toEqual(["fp-2", "fp-1"]));

    const builder = screen.getByTestId("device-row-2");
    fireEvent.click(
      within(builder).getByRole("button", { name: "Expand builder" }),
    );
    const detail = await within(builder).findByTestId("device-facts-detail");
    // agentred 不上报路径（上报里 local_paths 为空）：这一行来自账号里的项目位置。
    expect(await within(detail).findByLabelText("Atlas path")).toHaveProperty(
      "value",
      "/srv/atlas",
    );

    fireEvent.keyDown(
      within(detail).getByRole("combobox", { name: "Add a project path" }),
      { key: "Enter" },
    );
    expect(screen.queryByRole("option", { name: "Atlas" })).toBeNull();
    fireEvent.click(await screen.findByRole("option", { name: "Borealis" }));

    const field = await within(detail).findByLabelText("Borealis path");
    fireEvent.change(field, { target: { value: "/srv/borealis" } });
    fireEvent.blur(field);
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.path === "/v1/workspace/org/project-locations" &&
            c.init?.method === "POST" &&
            c.init?.body ===
              JSON.stringify({
                project_sync_id: "p-2",
                device_fingerprint: "fp-2",
                path: "/srv/borealis",
              }),
        ),
      ).toBe(true),
    );
    // 写完重读这台设备的项目位置，新加的那一行由服务端那一份说话。
    await waitFor(() =>
      expect(
        calls.filter((c) => c.path.includes("projects/machines?")).length,
      ).toBeGreaterThan(1),
    );
  });

  it("opens with the device named in the address already expanded", async () => {
    serve();
    renderDevices("/devices?device=fp-1");

    const studio = await screen.findByTestId("device-row-1");
    expect(
      await within(studio).findByTestId("device-facts-detail"),
    ).toBeTruthy();
    expect(
      within(studio).getByText("Nothing reported by this device yet"),
    ).toBeTruthy();
  });
});
