/**
 * 管理后台 · 设置（规格「设置」）：六个分节、数字 + 单位的时长、未保存条、
 * 恢复默认、就地校验、服务端 400 逐字段映射、保存成功与失败的收尾。
 *
 * 数据全部虚构：缺省值与测试值都取自规格表，来源地址只用文档保留段 203.0.113.0/24。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import i18n from "@/i18n";
import enSettings from "@/i18n/locales/en/adminSettings.json";
import zhSettings from "@/i18n/locales/zh-CN/adminSettings.json";
import Settings from "@/pages/admin/settings";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

const { adminMe } = vi.hoisted(() => ({
  adminMe: {
    user_id: 1,
    email: "admin@agentre.dev",
    display_name: "Admin User",
    avatar_url: "",
    github_login: "admin",
    csrf_token: "t",
    is_admin: true,
  },
}));

vi.mock("@/hooks/use-me", () => ({
  useMe: () => ({
    me: adminMe,
    status: "ready",
    attempt: 0,
    inFlight: false,
    retry: () => {},
  }),
  abandonMe: () => {},
  invalidateMe: () => {},
  retryMe: () => {},
}));

vi.mock("@/lib/accountChannel", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/accountChannel")>();
  return {
    ...actual,
    startAccountChannel: vi.fn(() => ({ stop: () => {} })),
  };
});

const DEFAULTS = {
  registration: { registration_open: true, allowed_email_domains: [] },
  auth: {
    session_ttl: 14 * 86_400,
    access_ttl: 2 * 3_600,
    refresh_ttl: 30 * 86_400,
    device_code_ttl: 10 * 60,
    poll_interval: 5,
    passkey_max: 10,
  },
  rate_limit: {
    authorize_per_ip: 3,
    github_authorize_per_ip: 10,
    github_callback_per_ip: 10,
    passkey_register_per_ip: 10,
    passkey_register_per_account: 10,
    passkey_login_per_ip: 10,
    introspect_per_account: 300,
    engine_lease_per_device: 60,
    automation_hook_per_ip: 600,
    automation_hook_per_token: 60,
  },
  network: { trusted_proxies: [], port_forward_domain: "" },
  release: {
    release_enabled: false,
    release_base_url: "",
    release_cache_ttl: 3_600,
  },
  git: { git_quota_bytes: 5 * 1024 ** 3 },
};

type Values = typeof DEFAULTS;
type PutResult = { status: number; body: unknown };

let server: {
  values: Values;
  defaults: Values;
  put?: (body: {
    section: string;
    values: Record<string, unknown>;
  }) => PutResult;
};
let putBodies: Array<{ section: string; values: Record<string, unknown> }> = [];

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function envelope(code: number, data: unknown, status = 200): Response {
  return new Response(
    JSON.stringify({ code, msg: code === 0 ? "ok" : "failed", data }),
    {
      status,
      headers: { "Content-Type": "application/json" },
    },
  );
}

function serve(options: Partial<typeof server> = {}): void {
  server = {
    values: clone(DEFAULTS),
    defaults: clone(DEFAULTS),
    ...options,
  };
  putBodies = [];
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : String(input);
      const method = (init?.method ?? "GET").toUpperCase();
      if (url.startsWith("/v1/admin/settings") && method === "GET") {
        return envelope(0, {
          values: clone(server.values),
          defaults: clone(server.defaults),
          request: { remote: "203.0.113.9", xff: "" },
        });
      }
      if (url === "/v1/admin/settings" && method === "PUT") {
        const body = JSON.parse(String(init?.body)) as {
          section: string;
          values: Record<string, unknown>;
        };
        putBodies.push(body);
        if (!server.put) throw new Error("unexpected PUT");
        const result = server.put(body);
        return envelope(
          result.status === 400 ? 31_400 : 0,
          result.body,
          result.status,
        );
      }
      throw new Error(`unexpected fetch ${method} ${url}`);
    }),
  );
}

function LocationProbe() {
  const { search } = useLocation();
  return <div data-testid="where">{search}</div>;
}

function renderSettings(path = "/admin/settings") {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[path]}>
        <LocationProbe />
        <Routes>
          <Route path="/admin/settings" element={<Settings />} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

function row(field: string): HTMLElement {
  return screen.getByTestId(`setting-${field}`);
}

function inputIn(field: string): HTMLInputElement {
  return within(row(field)).getByRole("textbox") as HTMLInputElement;
}

async function openAuth(): Promise<void> {
  await screen.findByRole("tab", { name: "Sign-in & tokens" });
  fireEvent.click(screen.getByRole("tab", { name: "Sign-in & tokens" }));
  await screen.findByTestId("setting-session_ttl");
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("admin settings", () => {
  it("Given the settings load, When the page renders, Then the six sections and registration values show", async () => {
    serve();
    renderSettings();

    const tabs = await screen.findAllByRole("tab");
    expect(tabs.map((tab) => tab.textContent)).toEqual([
      "Sign-up",
      "Sign-in & tokens",
      "Rate limits",
      "Network",
      "Release check",
      "Git hosting",
    ]);
    expect(
      within(await screen.findByTestId("setting-registration_open"))
        .getByRole("switch")
        .getAttribute("aria-checked"),
    ).toBe("true");

    await openAuth();
    expect(inputIn("session_ttl").value).toBe("14");
    expect(inputIn("passkey_max").value).toBe("10");
  });

  it("Given a duration edited in another unit, When saved, Then the request carries the right seconds", async () => {
    serve({
      put: (body) => ({
        status: 200,
        body: { values: { ...server.values.auth, ...body.values } },
      }),
    });
    renderSettings("/admin/settings?section=auth");
    await screen.findByTestId("setting-session_ttl");

    const session = row("session_ttl");
    fireEvent.click(within(session).getByRole("combobox"));
    fireEvent.click(await screen.findByRole("option", { name: "hours" }));
    fireEvent.change(inputIn("session_ttl"), { target: { value: "24" } });

    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(putBodies).toHaveLength(1));
    expect(putBodies[0]).toEqual({
      section: "auth",
      values: { ...DEFAULTS.auth, session_ttl: 24 * 3_600 },
    });
    await waitFor(() =>
      expect(screen.queryByTestId("settings-savebar")).toBeNull(),
    );
  });

  it("Given a value different from the default, When Reset is pressed, Then the default comes back and can be saved", async () => {
    const values = clone(DEFAULTS);
    values.auth.session_ttl = 30 * 86_400;
    serve({
      values,
      put: (body) => ({
        status: 200,
        body: { values: { ...server.values.auth, ...body.values } },
      }),
    });
    renderSettings("/admin/settings?section=auth");
    await screen.findByTestId("setting-session_ttl");

    expect(inputIn("session_ttl").value).toBe("30");
    expect(row("session_ttl").textContent).toContain("Default 14 days");
    fireEvent.click(
      within(row("session_ttl")).getByRole("button", { name: "Reset" }),
    );

    expect(inputIn("session_ttl").value).toBe("14");
    expect(screen.getByTestId("settings-savebar").textContent).toContain(
      "1 unsaved",
    );
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(putBodies).toHaveLength(1));
    expect(putBodies[0].values.session_ttl).toBe(14 * 86_400);
  });

  it("Given two edits, When Cancel is pressed, Then the count shows two and the values revert", async () => {
    serve();
    renderSettings("/admin/settings?section=auth");
    await screen.findByTestId("setting-session_ttl");

    fireEvent.change(inputIn("session_ttl"), { target: { value: "15" } });
    fireEvent.change(inputIn("passkey_max"), { target: { value: "12" } });
    expect(screen.getByTestId("settings-savebar").textContent).toContain(
      "2 unsaved",
    );

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));

    expect(inputIn("session_ttl").value).toBe("14");
    expect(inputIn("passkey_max").value).toBe("10");
    expect(screen.queryByTestId("settings-savebar")).toBeNull();
  });

  it("Given an out-of-range duration, Then the field errors and Save is disabled", async () => {
    serve();
    renderSettings("/admin/settings?section=auth");
    await screen.findByTestId("setting-session_ttl");

    fireEvent.change(inputIn("session_ttl"), { target: { value: "0" } });

    expect(within(row("session_ttl")).getByRole("alert").textContent).toContain(
      "between",
    );
    expect(
      (screen.getByRole("button", { name: "Save" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });

  it("Given access TTL no shorter than refresh TTL, Then the cross-field error disables Save", async () => {
    serve();
    renderSettings("/admin/settings?section=auth");
    await screen.findByTestId("setting-session_ttl");

    fireEvent.change(inputIn("refresh_ttl"), { target: { value: "1" } });
    fireEvent.change(inputIn("access_ttl"), { target: { value: "24" } });

    expect(within(row("access_ttl")).getByRole("alert").textContent).toContain(
      "shorter",
    );
    expect(
      (screen.getByRole("button", { name: "Save" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });

  it("Given the server rejects a field, Then its error lands on that field and the edits stay", async () => {
    serve({
      put: () => ({
        status: 400,
        body: { errors: [{ field: "passkey_max", code: "out_of_range" }] },
      }),
    });
    renderSettings("/admin/settings?section=auth");
    await screen.findByTestId("setting-session_ttl");

    fireEvent.change(inputIn("passkey_max"), { target: { value: "11" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(
        within(row("passkey_max")).getByRole("alert").textContent,
      ).toContain("between"),
    );
    expect(inputIn("passkey_max").value).toBe("11");
    expect(screen.getByTestId("settings-savebar")).toBeTruthy();
  });

  it("Given the save fails on the network, Then a FailureNotice shows and the edits stay", async () => {
    serve({
      put: () => {
        throw new TypeError("Failed to fetch");
      },
    });
    renderSettings("/admin/settings?section=registration");
    await screen.findByTestId("setting-registration_open");

    const domains = inputIn("allowed_email_domains");
    fireEvent.change(domains, { target: { value: "example.com" } });
    fireEvent.keyDown(domains, { key: "Enter" });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await screen.findByText(/Couldn't save settings/);
    expect(screen.getByText(/network seems to be down/)).toBeTruthy();
    expect(screen.getByText("example.com")).toBeTruthy();
    expect(screen.getByTestId("settings-savebar")).toBeTruthy();
  });

  it("Given the Git quota in GB, When saved, Then the request carries bytes", async () => {
    serve({
      put: (body) => ({
        status: 200,
        body: { values: { ...server.values.git, ...body.values } },
      }),
    });
    renderSettings("/admin/settings?section=git");
    await screen.findByTestId("setting-git_quota_bytes");

    expect(inputIn("git_quota_bytes").value).toBe("5");
    expect(row("git_quota_bytes").textContent).toContain("GB");

    fireEvent.change(inputIn("git_quota_bytes"), {
      target: { value: "8" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(putBodies).toHaveLength(1));
    expect(putBodies[0]).toEqual({
      section: "git",
      values: { git_quota_bytes: 8 * 1024 ** 3 },
    });
  });

  it("Given a Git quota outside the server's bounds, Then the field shows that range and Save is disabled", async () => {
    serve();
    renderSettings("/admin/settings?section=git");
    await screen.findByTestId("setting-git_quota_bytes");

    fireEvent.change(inputIn("git_quota_bytes"), { target: { value: "0" } });

    const error = within(row("git_quota_bytes")).getByRole("alert").textContent;
    expect(error).toContain("1.0 MB");
    expect(error).toContain("1.0 TB");
    expect(
      (screen.getByRole("button", { name: "Save" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
  });

  it("Given a fractional Git quota in GB, Then the field asks for a whole number", async () => {
    serve();
    renderSettings("/admin/settings?section=git");
    await screen.findByTestId("setting-git_quota_bytes");

    fireEvent.change(inputIn("git_quota_bytes"), {
      target: { value: "1.5" },
    });

    expect(
      within(row("git_quota_bytes")).getByRole("alert").textContent,
    ).toContain("Whole numbers only");
  });

  it("Given a section in the URL, Then that section is selected and switching writes it back", async () => {
    serve();
    renderSettings("/admin/settings?section=release");

    expect(await screen.findByTestId("setting-release_enabled")).toBeTruthy();
    expect(
      screen
        .getByRole("tab", { name: "Release check" })
        .getAttribute("aria-selected"),
    ).toBe("true");

    fireEvent.click(screen.getByRole("tab", { name: "Rate limits" }));

    await waitFor(() =>
      expect(screen.getByTestId("where").textContent).toBe(
        "?section=rate_limit",
      ),
    );
    expect(screen.queryByTestId("setting-release_enabled")).toBeNull();
  });

  it("Given unsaved edits, When another section is opened, Then the edits stay and its dot remains", async () => {
    serve();
    renderSettings("/admin/settings?section=auth");
    await screen.findByTestId("setting-session_ttl");

    fireEvent.change(inputIn("passkey_max"), { target: { value: "12" } });
    fireEvent.click(screen.getByRole("tab", { name: "Sign-up" }));
    await screen.findByTestId("setting-registration_open");

    expect(screen.queryByTestId("settings-savebar")).toBeNull();
    expect(screen.getByTestId("section-dirty-auth")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Sign-in & tokens" }));
    await screen.findByTestId("setting-session_ttl");
    expect(inputIn("passkey_max").value).toBe("12");
    expect(screen.getByTestId("settings-savebar").textContent).toContain(
      "1 unsaved",
    );
  });

  it("Given both languages, Then every section and field has a label", () => {
    const sections = [
      "registration",
      "auth",
      "rate_limit",
      "network",
      "release",
      "git",
    ];
    const fields = [
      "registration_open",
      "allowed_email_domains",
      "session_ttl",
      "access_ttl",
      "refresh_ttl",
      "device_code_ttl",
      "poll_interval",
      "passkey_max",
      "authorize_per_ip",
      "github_authorize_per_ip",
      "github_callback_per_ip",
      "passkey_register_per_ip",
      "passkey_register_per_account",
      "passkey_login_per_ip",
      "introspect_per_account",
      "engine_lease_per_device",
      "automation_hook_per_ip",
      "automation_hook_per_token",
      "trusted_proxies",
      "port_forward_domain",
      "release_enabled",
      "release_base_url",
      "release_cache_ttl",
      "git_quota_bytes",
    ];

    for (const bundle of [enSettings, zhSettings]) {
      const locale = bundle as {
        sections: Record<string, string>;
        fields: Record<string, string>;
      };
      for (const section of sections) {
        expect(
          locale.sections[section],
          `missing section ${section}`,
        ).toBeTruthy();
      }
      for (const field of fields) {
        expect(locale.fields[field], `missing field ${field}`).toBeTruthy();
      }
    }
  });
});
