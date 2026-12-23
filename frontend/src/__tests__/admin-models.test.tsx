/**
 * 管理后台 · 模型（规格 2026-12-22-token-usage「管理后台 · 模型」）：列表、搜索与完整
 * 模型名的匹配结果、展开、系列预览、表单校验、确认文案、冲突提示、手机布局。
 *
 * 数据全部虚构；网络层桩在 `api()` 上，响应形状与 internal/api/admin/models.go 一致。
 * 匹配与价格选取都由应答给出，页面不自己算。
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

import { api, ApiError } from "@/lib/api";
import i18n from "@/i18n";
import AdminApp from "@/pages/admin/AdminApp";
import { ThemeProvider } from "@agentre-hub/agentre-ui";

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>();
  return { ...actual, api: vi.fn() };
});
const mockedApi = vi.mocked(api);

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

const TODAY = "2026-12-23";
const SOURCE = "https://example.com/pricing";

function price(effective_from: string, state: string, input: number) {
  return {
    effective_from,
    state,
    input,
    output: input * 5,
    cache_read: input / 10,
    cache_write_5m: null,
    cache_write_1h: null,
    source_url: SOURCE,
    checked_on: "2026-12-20",
  };
}

const SERIES = {
  name: "example-large*",
  series: true,
  vendor: "Example AI",
  has_builtin: false,
  price_adjusted: true,
  context_adjusted: true,
  context: { length: 1000000, source_url: SOURCE, checked_on: "2026-12-20" },
  prices: [price("2026-09-01", "current", 5)],
  version: "3.1",
};

const BUILTIN = {
  name: "example-small-5",
  series: false,
  vendor: "Example AI",
  has_builtin: true,
  price_adjusted: false,
  context_adjusted: false,
  context: null,
  prices: [price("2026-05-01", "current", 1)],
  version: "0",
};

const ADJUSTED = {
  name: "example-large-5",
  series: false,
  vendor: "Example AI",
  has_builtin: true,
  price_adjusted: true,
  context_adjusted: false,
  context: { length: 200000, source_url: SOURCE, checked_on: "2026-12-20" },
  prices: [
    price("2027-01-01", "pending", 4),
    price("2026-09-01", "current", 5),
    price("2026-03-10", "past", 6),
  ],
  version: "7.2",
};

const LIST = {
  today: TODAY,
  models: [SERIES, ADJUSTED, BUILTIN],
  match: null,
};

interface Call {
  path: string;
  method: string;
  body: Record<string, unknown> | null;
}
let calls: Call[] = [];
type Reply = (call: Call) => unknown;
let replies: Record<string, Reply> = {};

const NOTHING = {
  model: null,
  recalculate_from: "",
  recalculates_earlier: false,
  affected_models: [],
};

function writes(): Call[] {
  return calls.filter((c) => c.method === "POST");
}
function listCalls(): Call[] {
  return calls.filter(
    (c) => c.method === "GET" && /\/v1\/admin\/models(\?|$)/.test(c.path),
  );
}

function renderModels() {
  return render(
    <ThemeProvider>
      <MemoryRouter initialEntries={["/admin/models"]}>
        <Routes>
          <Route path="/admin/*" element={<AdminApp />} />
        </Routes>
      </MemoryRouter>
    </ThemeProvider>,
  );
}

const originalMatchMedia = window.matchMedia;

function mockMobileViewport() {
  window.matchMedia = ((query: string) => ({
    matches: query.includes("max-width: 767px"),
    media: query,
    onchange: null,
    addEventListener: () => {},
    removeEventListener: () => {},
    addListener: () => {},
    removeListener: () => {},
    dispatchEvent: () => false,
  })) as typeof window.matchMedia;
}

beforeEach(async () => {
  await i18n.changeLanguage("zh-CN");
  window.history.replaceState(null, "");
  calls = [];
  replies = { "GET /models": () => LIST };
  mockedApi.mockReset();
  mockedApi.mockImplementation(async (path: string, init?: RequestInit) => {
    const call: Call = {
      path,
      method: init?.method ?? "GET",
      body: init?.body ? JSON.parse(String(init.body)) : null,
    };
    calls.push(call);
    const route = path.replace("/v1/admin", "").split("?")[0];
    const reply = replies[`${call.method} ${route}`];
    if (!reply) return NOTHING as never;
    return (await reply(call)) as never;
  });
});

afterEach(async () => {
  window.matchMedia = originalMatchMedia;
  await i18n.changeLanguage("en");
});

const row = (name: string) => screen.findByTestId(`model-row-${name}`);
const click = (el: Element) => fireEvent.click(el);
const type = (
  label: string,
  value: string,
  scope = screen.getByRole("dialog"),
) =>
  fireEvent.change(within(scope).getByLabelText(label), { target: { value } });
const dialog = () => screen.findByRole("dialog");
const button = (scope: HTMLElement, name: string) =>
  within(scope).getByRole("button", { name });

async function expand(name: string) {
  click(button(await row(name), `展开 ${name} 的价格记录`));
  return screen.findByTestId(`model-detail-${name}`);
}

function fail(code: number, data?: unknown): Reply {
  return () => {
    throw new ApiError(code, "server msg", code === 31410 ? 400 : 409, data);
  };
}

describe("admin models list", () => {
  it("Given the table has models and series, When the page renders, Then each row shows name, vendor, context length, five prices, effective date and source tag", async () => {
    renderModels();
    const series = await row("example-large*");

    expect(within(series).getByText("Example AI")).toBeTruthy();
    expect(within(series).getByText("系列")).toBeTruthy();
    expect(within(series).getByText("已调整")).toBeTruthy();
    expect(within(series).getByText("1,000,000")).toBeTruthy();
    expect(within(series).getByText("25")).toBeTruthy();
    expect(within(series).getByText("2026-09-01")).toBeTruthy();
    // 两格缓存写入留空显示「–」
    expect(within(series).getAllByText("–")).toHaveLength(2);

    const builtin = await row("example-small-5");
    expect(within(builtin).getByText("内置")).toBeTruthy();
    expect(within(builtin).queryByText("系列")).toBeNull();
    // 上下文长度不知道 + 两格缓存写入
    expect(within(builtin).getAllByText("–")).toHaveLength(3);

    // 顺序照服务端给的
    expect(
      screen.getAllByTestId(/^model-row-/).map((el) => el.dataset.testid),
    ).toEqual([
      "model-row-example-large*",
      "model-row-example-large-5",
      "model-row-example-small-5",
    ]);
    expect(screen.getByText("美元 / 百万 token")).toBeTruthy();
    // 导航里「模型」排在「用量」后面
    const links = screen.getAllByRole("link").map((a) => a.textContent);
    expect(links.indexOf("模型")).toBe(links.indexOf("用量") + 1);
  });

  it("Given a full model name is searched, When the answer names the rows that supply it, Then the page says where price and context length come from", async () => {
    replies["GET /models"] = (call) =>
      call.path.includes("q=")
        ? {
            today: TODAY,
            models: [SERIES],
            match: {
              price: {
                entry: "example-large*",
                series: true,
                effective_from: "2026-09-01",
              },
              context: { entry: "", series: false, length: 1000000 },
            },
          }
        : LIST;
    renderModels();
    await row("example-small-5");

    fireEvent.change(screen.getByRole("searchbox"), {
      target: { value: "example-large-9[1m]" },
    });

    const match = await screen.findByTestId("model-match");
    expect(listCalls().at(-1)!.path).toContain("q=example-large-9%5B1m%5D");
    expect(match.textContent).toContain("价格取自系列 example-large*");
    expect(match.textContent).toContain("上下文长度取自名称里的标记");
    expect(match.textContent).toContain("1,000,000");
  });

  it("Given no price or length covers the searched model, When only one side matches, Then the other side is called out", async () => {
    replies["GET /models"] = (call) =>
      call.path.includes("q=")
        ? {
            today: TODAY,
            models: [BUILTIN],
            match: {
              price: {
                entry: "example-small-5",
                series: false,
                effective_from: "2026-05-01",
              },
              context: null,
            },
          }
        : LIST;
    renderModels();
    await row("example-small-5");
    fireEvent.change(screen.getByRole("searchbox"), {
      target: { value: "example-small-5" },
    });
    const match = await screen.findByTestId("model-match");
    expect(match.textContent).toContain("价格取自 example-small-5");
    expect(match.textContent).toContain("上下文长度未知");
  });

  it("Given a row is expanded, Then every price record shows state, source link and checked date, with the actions that apply", async () => {
    renderModels();
    const detail = await expand("example-large-5");

    for (const label of ["待生效", "当前", "历史"])
      expect(within(detail).getByText(label)).toBeTruthy();
    const links = within(detail).getAllByRole("link");
    expect(links).toHaveLength(3);
    expect(links[0].getAttribute("href")).toBe(SOURCE);
    expect(within(detail).getAllByText("核对于 2026-12-20")).toHaveLength(3);
    expect(
      within(detail).getAllByRole("button", { name: /^更正/ }),
    ).toHaveLength(3);
    // 只有尚未生效的一条能删
    expect(
      within(detail).getByRole("button", { name: "删除 2027-01-01 的价格" }),
    ).toBeTruthy();
    expect(
      within(detail).queryByRole("button", { name: "删除 2026-09-01 的价格" }),
    ).toBeNull();
    expect(button(detail, "改上下文长度")).toBeTruthy();
    expect(button(detail, "恢复内置")).toBeTruthy();
    expect(within(detail).queryByRole("button", { name: "删除" })).toBeNull();
  });

  it("Given an untouched built-in entry and an admin-added one, Then only the latter can be deleted and neither offers restore without adjustments", async () => {
    renderModels();
    const builtin = await expand("example-small-5");
    expect(
      within(builtin).queryByRole("button", { name: "恢复内置" }),
    ).toBeNull();
    expect(within(builtin).queryByRole("button", { name: "删除" })).toBeNull();
    const series = await expand("example-large*");
    expect(button(series, "删除")).toBeTruthy();
    expect(
      within(series).queryByRole("button", { name: "恢复内置" }),
    ).toBeNull();
  });

  it("Given loading fails, Then the failure offers retry; Given nothing matches, Then an empty state", async () => {
    let fails = true;
    replies["GET /models"] = () => {
      if (fails) throw new ApiError(1, "boom", 500);
      return { today: TODAY, models: [], match: null };
    };
    renderModels();
    const retry = await screen.findByRole("button", { name: "重试" });
    expect(screen.queryByText("server msg")).toBeNull();
    fails = false;
    click(retry);
    expect(await screen.findByTestId("admin-models-empty")).toBeTruthy();
  });
});

describe("admin models add", () => {
  async function openAdd() {
    await row("example-small-5");
    click(screen.getByRole("button", { name: "添加" }));
    return dialog();
  }

  it("Given a series is typed, When the server previews it, Then covered models are listed with what stays their own", async () => {
    replies["GET /models/name-preview"] = () => ({
      name: "sample-*",
      series: true,
      existing: "",
      models: [
        {
          name: "sample-pro-2",
          vendor: "Sample Labs",
          own_price: true,
          own_context: true,
          uses_price: false,
          uses_context: false,
        },
        {
          name: "sample-flash-2",
          vendor: "Sample Labs",
          own_price: true,
          own_context: false,
          uses_price: false,
          uses_context: true,
        },
        {
          name: "sample-new",
          vendor: "Sample Labs",
          own_price: false,
          own_context: false,
          uses_price: true,
          uses_context: true,
        },
      ],
    });
    renderModels();
    await openAdd();
    type("模型名或系列", "sample-*");

    const preview = await screen.findByTestId("series-preview");
    await within(preview).findByText("sample-pro-2");
    expect(preview.textContent).toContain(
      "已有自己的价格和上下文长度，不受影响",
    );
    expect(preview.textContent).toContain("价格用自己的，不受影响");
    expect(preview.textContent).toContain("上下文长度用这个系列的");
    expect(preview.textContent).toContain("将使用这个系列的价格和上下文长度");
    expect(
      calls.some((c) =>
        c.path.startsWith("/v1/admin/models/name-preview?name=sample-*"),
      ),
    ).toBe(true);
  });

  it("Given the name already exists or is not a valid series, Then the form says which and cannot be saved", async () => {
    replies["GET /models/name-preview"] = (call) => {
      if (call.path.includes("name=*a*"))
        return fail(31410, {
          errors: [{ field: "name", code: "too_broad" }],
        })(call);
      return {
        name: "example-small-5",
        series: false,
        existing: "example-small-5",
        models: [],
      };
    };
    renderModels();
    const form = await openAdd();

    type("模型名或系列", "Example-Small-5");
    await within(form).findByText("名称与已有的 example-small-5 相同。");
    expect(button(form, "保存")).toHaveProperty("disabled", true);

    type("模型名或系列", "*a*");
    await within(form).findByText("除 * 外至少要有 2 个字母或数字。");
    expect(button(form, "保存")).toHaveProperty("disabled", true);
  });

  it("Given invalid fields, When saving, Then each is marked in place and nothing is sent", async () => {
    renderModels();
    const form = await openAdd();
    click(button(form, "保存"));
    await within(form).findByText("上下文长度和单价至少填一样。");

    type("模型名或系列", "sample-x");
    type("厂商", "Sample Labs");
    type("上下文长度", "999");
    type("输入", "20000");
    type("缓存读取", "0.1234567");
    type("来源网址", "ftp://example.com");
    click(button(form, "保存"));

    expect(
      within(form).getByText("填 1,000 到 100,000,000 的整数。"),
    ).toBeTruthy();
    expect(within(form).getByText("填 0 到 10,000 之间的数。")).toBeTruthy();
    expect(within(form).getByText("必填。")).toBeTruthy();
    expect(within(form).getByText("最多 6 位小数。")).toBeTruthy();
    expect(within(form).getByText("填 http 或 https 网址。")).toBeTruthy();
    expect(writes()).toHaveLength(0);
  });

  it("Given a price effective before today, When saving, Then it asks to confirm the recalculation before writing", async () => {
    replies["POST /models"] = (call) => ({
      ...NOTHING,
      recalculate_from: call.body!.effective_from,
    });
    renderModels();
    const form = await openAdd();
    type("模型名或系列", "sample-x");
    type("厂商", "Sample Labs");
    type("上下文长度", "1,050,000");
    type("输入", "2");
    type("输出", "10");
    type("生效日期", "2026-12-01");
    type("来源网址", SOURCE);
    click(button(form, "保存"));

    const confirm = await screen.findByTestId("model-confirm");
    expect(confirm.textContent).toContain(
      "这会重算所有账号从 2026-12-01 起的账单。",
    );
    expect(writes()).toHaveLength(1);
    expect(writes()[0].body).toMatchObject({
      dry_run: true,
      name: "sample-x",
      vendor: "Sample Labs",
      context_length: 1050000,
      input: 2,
      output: 10,
      cache_read: null,
      effective_from: "2026-12-01",
      source_url: SOURCE,
    });

    click(screen.getByTestId("model-confirm-submit"));
    await waitFor(() => expect(writes()).toHaveLength(2));
    expect(writes()[1].body).toMatchObject({
      dry_run: false,
      name: "sample-x",
    });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(listCalls().length).toBeGreaterThan(1);
  });

  it("Given only a context length, When saving, Then it saves without price fields or confirmation", async () => {
    renderModels();
    const form = await openAdd();
    type("模型名或系列", "sample-x");
    type("厂商", "Sample Labs");
    type("上下文长度", "200000");
    type("来源网址", SOURCE);
    click(button(form, "保存"));

    await waitFor(() => expect(writes()).toHaveLength(2));
    expect(writes()[1].body).toMatchObject({
      dry_run: false,
      input: null,
      effective_from: "",
    });
    expect(screen.queryByTestId("model-confirm")).toBeNull();
  });

  it("Given the server refuses, Then its field errors and the existing name land in the form", async () => {
    let reply: Reply = fail(31411, { name: "sample-x" });
    replies["POST /models"] = (call) => reply(call);
    renderModels();
    const form = await openAdd();
    type("模型名或系列", "sample-x");
    type("厂商", "Sample Labs");
    type("上下文长度", "200000");
    type("来源网址", SOURCE);
    click(button(form, "保存"));
    await within(form).findByText("名称与已有的 sample-x 相同。");

    reply = fail(31410, { errors: [{ field: "vendor", code: "too_long" }] });
    type("模型名或系列", "sample-y");
    click(button(form, "保存"));
    await within(form).findByText("内容太长。");
    expect(screen.queryByText("server msg")).toBeNull();
  });
});

describe("admin models changes", () => {
  it("Given 调价, Then the date defaults to today, an earlier one is refused, and a future one saves directly", async () => {
    renderModels();
    click(button(await row("example-large-5"), "调价"));
    const form = await dialog();
    expect(within(form).getByLabelText("生效日期")).toHaveProperty(
      "value",
      TODAY,
    );
    type("输入", "4");
    type("输出", "20");
    type("来源网址", SOURCE);
    type("生效日期", "2026-12-22");
    click(button(form, "保存"));
    expect(within(form).getByText("不能早于今天。")).toBeTruthy();
    expect(writes()).toHaveLength(0);

    type("生效日期", "2027-02-01");
    click(button(form, "保存"));
    await waitFor(() => expect(writes()).toHaveLength(2));
    expect(writes()[1].path).toBe("/v1/admin/models/reprice");
    expect(writes()[1].body).toMatchObject({
      name: "example-large-5",
      version: "7.2",
      dry_run: false,
      effective_from: "2027-02-01",
    });
    expect(screen.queryByTestId("model-confirm")).toBeNull();
  });

  it("Given the day already has a price, Then 调价 offers 更正 for that day keeping what was typed", async () => {
    replies["POST /models/reprice"] = fail(31412, {
      effective_from: "2027-01-01",
    });
    renderModels();
    click(button(await row("example-large-5"), "调价"));
    const form = await dialog();
    type("输入", "3");
    type("输出", "15");
    type("来源网址", SOURCE);
    type("生效日期", "2027-01-01");
    click(button(form, "保存"));
    await within(form).findByText("这一天已有价格，请改用「更正」。");

    click(button(form, "更正"));
    const correct = await dialog();
    expect(within(correct).getByLabelText("输入")).toHaveProperty("value", "3");
    click(button(correct, "保存"));
    await waitFor(() =>
      expect(writes().at(-1)!.path).toBe("/v1/admin/models/correct"),
    );
    expect(writes().at(-1)!.body).toMatchObject({
      price_date: "2027-01-01",
      input: 3,
    });
  });

  it("Given an effective price is corrected, Then it is prefilled and confirmed with the recalculation day", async () => {
    replies["POST /models/correct"] = () => ({
      ...NOTHING,
      recalculate_from: "2026-09-01",
    });
    renderModels();
    const detail = await expand("example-large-5");
    click(button(detail, "更正 2026-09-01 的价格"));
    const form = await dialog();
    expect(within(form).getByLabelText("输入")).toHaveProperty("value", "5");
    expect(within(form).getByLabelText("来源网址")).toHaveProperty(
      "value",
      SOURCE,
    );
    type("输入", "5.5");
    click(button(form, "保存"));
    const confirm = await screen.findByTestId("model-confirm");
    expect(confirm.textContent).toContain(
      "这会重算所有账号从 2026-09-01 起的账单。",
    );
    click(screen.getByTestId("model-confirm-submit"));
    await waitFor(() => expect(writes()).toHaveLength(2));
    expect(writes()[1].body).toMatchObject({
      price_date: "2026-09-01",
      input: 5.5,
      cache_read: 0.5,
      dry_run: false,
    });
  });

  it.each([true, false])(
    "Given the change reaches usage before the named day: %j, Then the confirmation says so only then",
    async (earlier) => {
      replies["POST /models/correct"] = () => ({
        ...NOTHING,
        recalculate_from: "2026-09-01",
        recalculates_earlier: earlier,
      });
      renderModels();
      const detail = await expand("example-large-5");
      click(button(detail, "更正 2026-09-01 的价格"));
      type("输入", "5.5");
      click(button(await dialog(), "保存"));
      const confirm = await screen.findByTestId("model-confirm");
      expect(confirm.textContent).toContain(
        "这会重算所有账号从 2026-09-01 起的账单。",
      );
      expect(
        confirm.textContent!.includes(
          "更早、没有其他生效价格的用量也会一起重算。",
        ),
      ).toBe(earlier);
    },
  );

  it("Given a pending price is deleted, Then it is confirmed without mentioning bills", async () => {
    renderModels();
    const detail = await expand("example-large-5");
    click(button(detail, "删除 2027-01-01 的价格"));
    const confirm = await screen.findByTestId("model-confirm");
    expect(confirm.textContent).toContain("2027-01-01");
    expect(confirm.textContent).not.toContain("账单");
    click(screen.getByTestId("model-confirm-submit"));
    await waitFor(() => expect(writes()).toHaveLength(2));
    expect(writes()[1].path).toBe("/v1/admin/models/delete-price");
    expect(writes()[1].body).toMatchObject({
      price_date: "2027-01-01",
      version: "7.2",
      dry_run: false,
    });
  });

  it("Given 改上下文长度, Then it explains the effect and an emptied field saves as unknown", async () => {
    renderModels();
    const detail = await expand("example-large-5");
    click(button(detail, "改上下文长度"));
    const form = await dialog();
    expect(
      within(form).getByText(
        "影响上下文用量条和自动压缩的时机。用户自己填过的不变。",
      ),
    ).toBeTruthy();
    type("上下文长度", "");
    click(button(form, "保存"));
    await waitFor(() => expect(writes()).toHaveLength(1));
    expect(writes()[0].path).toBe("/v1/admin/models/context");
    expect(writes()[0].body).toMatchObject({
      context_length: null,
      dry_run: false,
    });
  });

  it.each([
    ["", false],
    ["2026-09-01", true],
  ])(
    "Given 恢复内置 with recalculate_from %j, Then bills are mentioned only when they change",
    async (from, mentions) => {
      replies["POST /models/restore"] = () => ({
        ...NOTHING,
        recalculate_from: from,
      });
      renderModels();
      const detail = await expand("example-large-5");
      click(button(detail, "恢复内置"));
      const confirm = await screen.findByTestId("model-confirm");
      expect(confirm.textContent).toContain("全部调整会丢弃");
      expect(confirm.textContent!.includes("账单")).toBe(mentions);
    },
  );

  it("Given 删除, Then the confirmation lists affected models and what they fall back to", async () => {
    replies["POST /models/delete"] = () => ({
      model: null,
      recalculate_from: "2026-09-01",
      affected_models: [
        {
          name: "example-large-9",
          price_changes: true,
          price_entry: "*large*",
          context_changes: true,
          context_entry: "",
        },
        {
          name: "example-large-8",
          price_changes: true,
          price_entry: "",
          context_changes: false,
          context_entry: "",
        },
      ],
    });
    renderModels();
    const detail = await expand("example-large*");
    click(button(detail, "删除"));
    const confirm = await screen.findByTestId("model-confirm");
    expect(confirm.textContent).toContain(
      "这会重算所有账号从 2026-09-01 起的账单。",
    );
    expect(confirm.textContent).toContain("价格改按 *large* 计");
    expect(confirm.textContent).toContain("上下文长度变为未知");
    expect(confirm.textContent).toContain("价格变为未定价");
    expect(writes()).toHaveLength(1);
  });

  it("Given someone else saved first, Then the dialog asks to refresh and refreshing reloads the list", async () => {
    replies["POST /models/context"] = fail(31413);
    renderModels();
    const detail = await expand("example-large-5");
    click(button(detail, "改上下文长度"));
    const form = await dialog();
    type("上下文长度", "400000");
    click(button(form, "保存"));
    await within(form).findByText("这一项刚被别人改过，请刷新后再改。");
    expect(button(form, "保存")).toHaveProperty("disabled", true);
    const before = listCalls().length;
    click(button(form, "刷新"));
    await waitFor(() => expect(listCalls().length).toBe(before + 1));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("Given the pending price took effect meanwhile, Then the confirmation says why it cannot be deleted", async () => {
    replies["POST /models/delete-price"] = (call) =>
      call.body!.dry_run
        ? NOTHING
        : fail(31410, {
            errors: [{ field: "price_date", code: "already_effective" }],
          })(call);
    renderModels();
    const detail = await expand("example-large-5");
    click(button(detail, "删除 2027-01-01 的价格"));
    await screen.findByTestId("model-confirm");
    click(screen.getByTestId("model-confirm-submit"));
    expect(
      await screen.findByText("这条价格已经生效，不能删除。"),
    ).toBeTruthy();
  });

  it("Given the conflict happens at confirmation time, Then the confirmation asks to refresh", async () => {
    replies["POST /models/restore"] = (call) =>
      call.body!.dry_run ? NOTHING : fail(31413)(call);
    renderModels();
    const detail = await expand("example-large-5");
    click(button(detail, "恢复内置"));
    click(await screen.findByTestId("model-confirm-submit"));
    const form = await dialog();
    await within(form).findByText("这一项刚被别人改过，请刷新后再改。");
    expect(button(form, "刷新")).toBeTruthy();
  });
});

describe("admin models on a phone", () => {
  it("Given a narrow viewport, Then each entry is a block with context under the name and the search shares its row with 添加", async () => {
    mockMobileViewport();
    renderModels();
    const card = await row("example-large*");

    expect(screen.queryByRole("table")).toBeNull();
    expect(within(card).getByText("上下文长度")).toBeTruthy();
    expect(within(card).getByText("Example AI")).toBeTruthy();
    expect(within(card).getByText("写入 1 小时")).toBeTruthy();
    expect(button(card, "调价")).toBeTruthy();
    const toolbar = screen.getByTestId("models-toolbar");
    expect(within(toolbar).getByRole("searchbox")).toBeTruthy();
    expect(button(toolbar, "添加")).toBeTruthy();
    const detail = await expand("example-large-5");
    expect(
      within(detail).getByRole("button", { name: "删除 2027-01-01 的价格" }),
    ).toBeTruthy();
    expect(button(detail, "恢复内置")).toBeTruthy();
  });
});
