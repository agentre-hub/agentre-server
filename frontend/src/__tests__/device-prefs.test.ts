import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/lib/api";
import { devicePagePath, focusedDevice } from "@/lib/deviceFocus";
import {
  dispatchDeviceViews,
  fetchDeviceFacts,
  fetchDevicePrefs,
  saveDeviceLabels,
  saveDeviceOrder,
  setDeviceCLIPath,
  type DeviceFactsItem,
  type DevicePref,
} from "@/lib/devicePrefs";
import type { DeviceItem } from "@/lib/devices";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});

const mockedApi = vi.mocked(api);

beforeEach(() => {
  mockedApi.mockReset();
});

function device(fields: Partial<DeviceItem> & { id: number }): DeviceItem {
  return {
    name: `host-${fields.id}`,
    display_name: "",
    kind: "agentred",
    platform: "linux",
    version: "1.0.0",
    fingerprint: `fp-${fields.id}`,
    last_seen_at: 0,
    status: 1,
    online: true,
    is_this_device: false,
    protocol_mismatch: false,
    daemon_commit: "",
    daemon_build_known: false,
    ...fields,
  };
}

describe("device prefs client", () => {
  it("reads the account device order and writes order and labels as the server expects", async () => {
    const prefs = {
      devices: [
        {
          device_id: 2,
          fingerprint: "fp-2",
          name: "b",
          kind: "agentred",
          labels: ["gpu"],
        },
      ],
    };
    mockedApi.mockResolvedValue(prefs);

    await expect(fetchDevicePrefs()).resolves.toEqual(prefs.devices);
    expect(mockedApi).toHaveBeenLastCalledWith("/v1/engine/device-prefs");

    await saveDeviceOrder(["fp-2", "fp-1"]);
    expect(mockedApi).toHaveBeenLastCalledWith(
      "/v1/engine/device-prefs/order",
      {
        method: "PUT",
        body: JSON.stringify({ fingerprints: ["fp-2", "fp-1"] }),
      },
    );

    await saveDeviceLabels("fp-2", ["gpu", "home"]);
    expect(mockedApi).toHaveBeenLastCalledWith(
      "/v1/engine/device-prefs/labels",
      {
        method: "PUT",
        body: JSON.stringify({ fingerprint: "fp-2", labels: ["gpu", "home"] }),
      },
    );

    await setDeviceCLIPath("fp-2", "codex", "");
    expect(mockedApi).toHaveBeenLastCalledWith("/v1/engine/device-cli-paths", {
      method: "PUT",
      body: JSON.stringify({
        runtime: "codex",
        fingerprint: "fp-2",
        cli_path: "",
      }),
    });
  });

  it("reads every device's last report", async () => {
    mockedApi.mockResolvedValue({
      devices: [
        {
          device_id: 2,
          fingerprint: "fp-2",
          name: "b",
          kind: "agentred",
          reported: true,
          reported_at: 1700,
          report: { collected_at: 1 },
        },
      ],
    });
    const items = await fetchDeviceFacts();
    expect(mockedApi).toHaveBeenLastCalledWith("/v1/devices/facts");
    expect(items[0].reported_at).toBe(1700);
  });
});

describe("dispatchDeviceViews", () => {
  const prefs: DevicePref[] = [
    {
      device_id: 2,
      fingerprint: "fp-2",
      name: "b",
      kind: "agentred",
      labels: ["gpu"],
    },
    {
      device_id: 1,
      fingerprint: "fp-1",
      name: "a",
      kind: "desktop",
      labels: [],
    },
  ];

  it("lists dispatch devices in account order with labels, presence and the last report", () => {
    const facts: DeviceFactsItem[] = [
      {
        device_id: 2,
        fingerprint: "fp-2",
        name: "b",
        kind: "agentred",
        reported: true,
        reported_at: 1700,
        report: {
          collected_at: 1,
          runtimes: [],
          acp_engines: null,
          service_engines: null,
          skill_packs: null,
          local_paths: null,
        },
      },
    ];
    const views = dispatchDeviceViews(
      prefs,
      [
        device({
          id: 1,
          kind: "desktop",
          online: false,
          last_seen_at: 900,
          display_name: "Studio",
        }),
        device({ id: 2, version: "0.9.0", platform: "linux" }),
        device({ id: 3, kind: "cli" }),
      ],
      facts,
    );

    expect(views.map((v) => v.fingerprint)).toEqual(["fp-2", "fp-1"]);
    expect(views[0]).toMatchObject({
      name: "host-2",
      kind: "agentred",
      isSelf: false,
      online: true,
      labels: ["gpu"],
      version: "0.9.0",
      platform: "linux",
      reportedAt: 1700,
    });
    expect(views[0].facts?.collected_at).toBe(1);
    // 账号备注名优先；没上报过的设备 facts 为 null。
    expect(views[1]).toMatchObject({
      name: "Studio",
      kind: "desktop",
      online: false,
      lastSeenAt: 900,
      facts: null,
      reportedAt: 0,
    });
  });

  it("drops a pref whose device is no longer in the account listing", () => {
    const views = dispatchDeviceViews(prefs, [device({ id: 2 })], []);
    expect(views.map((v) => v.fingerprint)).toEqual(["fp-2"]);
  });
});

describe("device focus deep link", () => {
  it("round-trips a fingerprint through the devices page address", () => {
    const path = devicePagePath("fp/1 a");
    expect(path.startsWith("/devices?")).toBe(true);
    const search = new URLSearchParams(path.slice("/devices".length));
    expect(focusedDevice(search)).toBe("fp/1 a");
    expect(focusedDevice(new URLSearchParams(""))).toBeNull();
  });
});
