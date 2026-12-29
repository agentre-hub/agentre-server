/**
 * 管理后台 · 设置「限流」与「网络」（规格「设置」）：八项按来源分组、每项「次/分钟」；
 * 可信代理的标签输入与就地校验（0.0.0.0/0、::/0 一律拒绝）、请求来源行；
 * 端口转发域名与「留空则不提供端口转发」；服务端 400 的错误码落到同一行。
 *
 * 数据全部虚构：来源地址只用文档保留段 203.0.113.0/24 与 198.51.100.0/24。
 */
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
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
  network: { trusted_proxies: [] as string[], port_forward_domain: "" },
  release: {
    release_enabled: false,
    release_base_url: "",
    release_cache_ttl: 3_600,
  },
  git: { git_quota_bytes: 5 * 1024 ** 3 },
};

type Values = typeof DEFAULTS;
type PutResult = { status: number; body: unknown };
type PutBody = {
  section: "rate_limit" | "network";
  values: Record<string, unknown>;
};

let server: {
  values: Values;
  defaults: Values;
  request: { remote: string; xff: string };
  put?: (body: PutBody) => PutResult;
};
let putBodies: PutBody[] = [];

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T;
}

function envelope(code: number, data: unknown, status = 200): Response {
  return new Response(
    JSON.stringify({ code, msg: code === 0 ? "ok" : "failed", data }),
    { status, headers: { "Content-Type": "application/json" } },
  );
}

function serve(options: Partial<typeof server> = {}): void {
  server = {
    values: clone(DEFAULTS),
    defaults: clone(DEFAULTS),
    request: { remote: "203.0.113.9", xff: "" },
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
          request: clone(server.request),
        });
      }
      if (url === "/v1/admin/settings" && method === "PUT") {
        const body = JSON.parse(String(init?.body)) as PutBody;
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

function renderSettings(path: string) {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={[path]}>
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

function saveDisabled(): boolean {
  return (screen.getByRole("button", { name: "Save" }) as HTMLButtonElement)
    .disabled;
}

const RATE_LIMIT_FIELDS = [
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
] as const;

async function openRateLimits(): Promise<void> {
  renderSettings("/admin/settings?section=rate_limit");
  await screen.findByTestId("setting-authorize_per_ip");
}

async function openNetwork(): Promise<void> {
  renderSettings("/admin/settings?section=network");
  await screen.findByTestId("setting-trusted_proxies");
}

async function addTag(field: string, value: string): Promise<void> {
  const input = inputIn(field);
  fireEvent.change(input, { target: { value } });
  fireEvent.keyDown(input, { key: "Enter" });
}

beforeEach(async () => {
  await i18n.changeLanguage("en");
});

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("admin settings · rate limits", () => {
  it("Given the settings load, When 限流 opens, Then every limit shows with 次/分钟", async () => {
    serve();
    await openRateLimits();

    for (const field of RATE_LIMIT_FIELDS) {
      const limitRow = row(field);
      expect(within(limitRow).getByRole("textbox")).toBeTruthy();
      expect(limitRow.textContent).toContain("/ min");
    }
    expect((inputIn("authorize_per_ip") as HTMLInputElement).value).toBe("3");
    expect(inputIn("introspect_per_account").value).toBe("300");
    expect(inputIn("engine_lease_per_device").value).toBe("60");
    // 来源分组：每 IP / 每账号 / 每设备 要能分出来，不能两行同名。
    expect(row("passkey_register_per_ip").textContent).not.toBe(
      row("passkey_register_per_account").textContent,
    );
  });

  it("Given a limit edited, When saved, Then the PUT carries every number", async () => {
    serve({
      put: (body) => ({
        status: 200,
        body: {
          values: { ...server.values.rate_limit, ...body.values },
        },
      }),
    });
    await openRateLimits();

    fireEvent.change(inputIn("authorize_per_ip"), { target: { value: "7" } });
    fireEvent.change(inputIn("engine_lease_per_device"), {
      target: { value: "120" },
    });
    expect(screen.getByTestId("settings-savebar").textContent).toContain(
      "2 unsaved",
    );
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(putBodies).toHaveLength(1));
    expect(putBodies[0]).toEqual({
      section: "rate_limit",
      values: {
        ...DEFAULTS.rate_limit,
        authorize_per_ip: 7,
        engine_lease_per_device: 120,
      },
    });
    await waitFor(() =>
      expect(screen.queryByTestId("settings-savebar")).toBeNull(),
    );
  });

  it("Given a limit out of 1–10000, Then the field errors and Save is disabled", async () => {
    serve();
    await openRateLimits();

    fireEvent.change(inputIn("github_authorize_per_ip"), {
      target: { value: "0" },
    });
    expect(
      within(row("github_authorize_per_ip")).getByRole("alert").textContent,
    ).toContain("between 1 / min and 10000 / min");
    expect(saveDisabled()).toBe(true);

    fireEvent.change(inputIn("github_authorize_per_ip"), {
      target: { value: "10001" },
    });
    expect(
      within(row("github_authorize_per_ip")).getByRole("alert").textContent,
    ).toContain("between");
    expect(saveDisabled()).toBe(true);

    fireEvent.change(inputIn("github_authorize_per_ip"), {
      target: { value: "10" },
    });
    expect(
      within(row("github_authorize_per_ip")).queryByRole("alert"),
    ).toBeNull();
  });

  it("Given the default, When Reset is pressed, Then the default limit comes back", async () => {
    const values = clone(DEFAULTS);
    values.rate_limit.authorize_per_ip = 9;
    serve({
      values,
      put: (body) => ({
        status: 200,
        body: { values: { ...server.values.rate_limit, ...body.values } },
      }),
    });
    await openRateLimits();

    expect(inputIn("authorize_per_ip").value).toBe("9");
    fireEvent.click(
      within(row("authorize_per_ip")).getByRole("button", { name: "Reset" }),
    );

    expect(inputIn("authorize_per_ip").value).toBe("3");
    expect(row("authorize_per_ip").textContent).not.toContain("Default");
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(putBodies).toHaveLength(1));
    expect(putBodies[0].values.authorize_per_ip).toBe(3);
  });
});

describe("admin settings · network", () => {
  it("Given trusted proxies, When tags are added and removed, Then the saved array follows", async () => {
    serve({
      put: (body) => ({
        status: 200,
        body: { values: { ...server.values.network, ...body.values } },
      }),
    });
    await openNetwork();

    await addTag("trusted_proxies", "203.0.113.0/24");
    await addTag("trusted_proxies", "198.51.100.7");
    await addTag("trusted_proxies", "2001:db8::1");
    expect(screen.getByText("2001:db8::1")).toBeTruthy();

    fireEvent.click(
      within(row("trusted_proxies")).getByRole("button", {
        name: "Remove 198.51.100.7",
      }),
    );
    expect(screen.queryByText("198.51.100.7")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(putBodies).toHaveLength(1));
    expect(putBodies[0]).toEqual({
      section: "network",
      values: {
        trusted_proxies: ["203.0.113.0/24", "2001:db8::1"],
        port_forward_domain: "",
      },
    });
  });

  it("Given a value that is not an IP or CIDR, Then it is refused inline and not added", async () => {
    serve();
    await openNetwork();

    await addTag("trusted_proxies", "not-an-ip");
    expect(
      within(row("trusted_proxies")).getByRole("alert").textContent,
    ).toContain("Not a valid IP or CIDR");
    expect(inputIn("trusted_proxies").value).toBe("not-an-ip");
    expect(screen.queryByTestId("settings-savebar")).toBeNull();
  });

  it("Given more than 50 proxies, Then the row says at most 50 and Save is disabled", async () => {
    serve();
    await openNetwork();

    for (let index = 1; index <= 51; index += 1) {
      await addTag("trusted_proxies", `203.0.113.${index}`);
    }

    expect(
      within(row("trusted_proxies")).getByRole("alert").textContent,
    ).toContain("At most 50");
    expect(saveDisabled()).toBe(true);
  });

  it("Given a trust-everything CIDR, Then both forms are refused with 不能信任所有地址", async () => {
    serve();
    await openNetwork();

    for (const value of ["0.0.0.0/0", "::/0"]) {
      fireEvent.change(inputIn("trusted_proxies"), { target: { value } });
      fireEvent.keyDown(inputIn("trusted_proxies"), { key: "Enter" });
      expect(
        within(row("trusted_proxies")).getByRole("alert").textContent,
      ).toContain("trust every address");
    }
    expect(screen.queryByTestId("settings-savebar")).toBeNull();
  });

  it("Given the server answers trust_all, Then it lands on the trusted proxies row", async () => {
    serve({
      put: () => ({
        status: 400,
        body: { errors: [{ field: "trusted_proxies", code: "trust_all" }] },
      }),
    });
    await openNetwork();

    await addTag("trusted_proxies", "203.0.113.0/24");
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(
        within(row("trusted_proxies")).getByRole("alert").textContent,
      ).toContain("trust every address"),
    );
    expect(screen.getByText("203.0.113.0/24")).toBeTruthy();
    expect(screen.getByTestId("settings-savebar")).toBeTruthy();
  });

  it("Given this request carried X-Forwarded-For, Then the source line shows remote and the header", async () => {
    serve({
      request: { remote: "203.0.113.9", xff: "198.51.100.1, 198.51.100.2" },
    });
    await openNetwork();

    expect(row("trusted_proxies").textContent).toContain(
      "This request came from 203.0.113.9, X-Forwarded-For: 198.51.100.1, 198.51.100.2",
    );
  });

  it("Given this request carried no X-Forwarded-For, Then the line says so instead", async () => {
    serve({ request: { remote: "203.0.113.9", xff: "" } });
    await openNetwork();

    expect(row("trusted_proxies").textContent).toContain(
      "This request came from 203.0.113.9, no X-Forwarded-For",
    );
    expect(row("trusted_proxies").textContent).not.toContain(
      "X-Forwarded-For:",
    );
  });

  it("Given the port forward domain is empty, Then the hint shows until it is filled", async () => {
    serve({
      put: (body) => ({
        status: 200,
        body: { values: { ...server.values.network, ...body.values } },
      }),
    });
    await openNetwork();

    expect(row("port_forward_domain").textContent).toContain(
      "Empty turns port forwarding off",
    );

    fireEvent.change(inputIn("port_forward_domain"), {
      target: { value: "fw.example.com" },
    });
    expect(row("port_forward_domain").textContent).not.toContain(
      "Empty turns port forwarding off",
    );
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(putBodies).toHaveLength(1));
    expect(putBodies[0].values.port_forward_domain).toBe("fw.example.com");
  });

  it("Given a *-suffix pattern, Then it is accepted", async () => {
    serve();
    await openNetwork();
    fireEvent.change(inputIn("port_forward_domain"), {
      target: { value: "*-fw.example.com" },
    });
    expect(within(row("port_forward_domain")).queryByRole("alert")).toBeNull();
  });

  it("Given a name that is not a domain, Then the field errors and Save is disabled", async () => {
    serve();
    await openNetwork();

    fireEvent.change(inputIn("port_forward_domain"), {
      target: { value: "not a domain" },
    });

    expect(
      within(row("port_forward_domain")).getByRole("alert").textContent,
    ).toContain("Not a valid domain");
    expect(saveDisabled()).toBe(true);
  });

  it("Given the server answers same_as_public_host, Then it lands on the domain row", async () => {
    serve({
      put: () => ({
        status: 400,
        body: {
          errors: [
            { field: "port_forward_domain", code: "same_as_public_host" },
          ],
        },
      }),
    });
    await openNetwork();

    fireEvent.change(inputIn("port_forward_domain"), {
      target: { value: "app.example.com" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() =>
      expect(
        within(row("port_forward_domain")).getByRole("alert").textContent,
      ).toContain("public URL's host"),
    );
    expect(inputIn("port_forward_domain").value).toBe("app.example.com");
  });

  it("Given both languages, Then the new network copy exists in both", () => {
    for (const bundle of [enSettings, zhSettings]) {
      const copy = bundle as Record<string, unknown>;
      for (const key of [
        "requestSeen",
        "requestSeenNoXff",
        "portForwardDomainHint",
      ]) {
        expect(typeof copy[key], `missing ${key}`).toBe("string");
      }
      expect(
        String(copy.requestSeen),
        "requestSeen 必须带上 remote 与 xff 两个占位",
      ).toContain("{{remote}}");
      expect(String(copy.requestSeen)).toContain("{{xff}}");
      expect(typeof (copy.errors as Record<string, unknown>).cidr).toBe(
        "string",
      );
    }
  });
});
