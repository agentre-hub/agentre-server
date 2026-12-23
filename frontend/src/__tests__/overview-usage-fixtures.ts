/**
 * GET /v1/usage/overview 与 /v1/usage/bill 的答复样本，照抄自同步契约的
 * pkg/syncwire/syncwiretest/testdata（agentre 仓库），两端按同一份形状测。
 */
export const usageOverviewAnswer = {
  status: "ready",
  overview: {
    empty: false,
    today: "2026-12-22",
    from: "2026-11-23",
    heatmap: [
      {
        day: "2026-11-10",
        main: {
          input: 2000000,
          output: 1000000,
          cache_read: 0,
          cache_write: 0,
        },
        subagent: {
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        day: "2026-11-30",
        main: {
          input: 100000,
          output: 50000,
          cache_read: 3000000,
          cache_write: 0,
        },
        subagent: {
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-01",
        main: {
          input: 1100003,
          output: 820000,
          cache_read: 40000000,
          cache_write: 310000,
        },
        subagent: {
          input: 90001,
          output: 400000,
          cache_read: 11000000,
          cache_write: 50000,
        },
      },
      {
        day: "2026-12-03",
        main: {
          input: 10150000,
          output: 551000,
          cache_read: 9000000,
          cache_write: 120000,
        },
        subagent: {
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-14",
        main: {
          input: 333333,
          output: 41000,
          cache_read: 5000000,
          cache_write: 0,
        },
        subagent: {
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-20",
        main: {
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
        },
        subagent: {
          input: 333333,
          output: 41000,
          cache_read: 5000000,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-21",
        main: {
          input: 160000,
          output: 1430000,
          cache_read: 41000000,
          cache_write: 810000,
        },
        subagent: {
          input: 7,
          output: 1,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-22",
        main: {
          input: 12000,
          output: 3000,
          cache_read: 0,
          cache_write: 0,
        },
        subagent: {
          input: 1000,
          output: 17,
          cache_read: 0,
          cache_write: 0,
        },
      },
    ],
    days: [
      {
        day: "2026-11-30",
        main: {
          input: 100000,
          output: 50000,
          cache_read: 3000000,
          cache_write: 0,
        },
        subagent: {
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-01",
        main: {
          input: 1100003,
          output: 820000,
          cache_read: 40000000,
          cache_write: 310000,
        },
        subagent: {
          input: 90001,
          output: 400000,
          cache_read: 11000000,
          cache_write: 50000,
        },
      },
      {
        day: "2026-12-03",
        main: {
          input: 10150000,
          output: 551000,
          cache_read: 9000000,
          cache_write: 120000,
        },
        subagent: {
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-14",
        main: {
          input: 333333,
          output: 41000,
          cache_read: 5000000,
          cache_write: 0,
        },
        subagent: {
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-20",
        main: {
          input: 0,
          output: 0,
          cache_read: 0,
          cache_write: 0,
        },
        subagent: {
          input: 333333,
          output: 41000,
          cache_read: 5000000,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-21",
        main: {
          input: 160000,
          output: 1430000,
          cache_read: 41000000,
          cache_write: 810000,
        },
        subagent: {
          input: 7,
          output: 1,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        day: "2026-12-22",
        main: {
          input: 12000,
          output: 3000,
          cache_read: 0,
          cache_write: 0,
        },
        subagent: {
          input: 1000,
          output: 17,
          cache_read: 0,
          cache_write: 0,
        },
      },
    ],
    agents: [
      {
        key: "a-front",
        kind: "",
        name: "前端工程师",
        avatar_color: "agent-1",
        avatar_icon: "code",
        avatar_hash: "9f2c",
        tokens: {
          input: 1303011,
          output: 1273018,
          cache_read: 54000000,
          cache_write: 360000,
        },
      },
      {
        key: "deleted",
        kind: "deleted",
        name: "",
        tokens: {
          input: 410000,
          output: 1461000,
          cache_read: 43000000,
          cache_write: 930000,
        },
      },
      {
        key: "a-back",
        kind: "",
        name: "后端工程师",
        tokens: {
          input: 10566666,
          output: 602000,
          cache_read: 17000000,
          cache_write: 0,
        },
      },
    ],
    projects: [
      {
        key: "p-mall",
        kind: "",
        name: "示例商城",
        tokens: {
          input: 1451004,
          output: 2700017,
          cache_read: 95000000,
          cache_write: 1170000,
        },
      },
      {
        key: "p-tool",
        kind: "",
        name: "内部工具",
        tokens: {
          input: 1566673,
          output: 202001,
          cache_read: 17000000,
          cache_write: 0,
        },
      },
      {
        key: "none",
        kind: "none",
        name: "",
        tokens: {
          input: 9012000,
          output: 403000,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        key: "deleted",
        kind: "deleted",
        name: "",
        tokens: {
          input: 250000,
          output: 31000,
          cache_read: 2000000,
          cache_write: 120000,
        },
      },
    ],
    models: [
      {
        key: "claude-opus-5-6",
        kind: "",
        name: "claude-opus-5-6",
        tokens: {
          input: 1700011,
          output: 2731001,
          cache_read: 97000000,
          cache_write: 1290000,
        },
      },
      {
        key: "gpt-6.2-sol",
        kind: "",
        name: "gpt-6.2-sol",
        tokens: {
          input: 666666,
          output: 82000,
          cache_read: 10000000,
          cache_write: 0,
        },
      },
      {
        key: "example-preview",
        kind: "",
        name: "example-preview",
        tokens: {
          input: 9000000,
          output: 400000,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        key: "ds-lite",
        kind: "",
        name: "ds-lite",
        tokens: {
          input: 900000,
          output: 120000,
          cache_read: 7000000,
          cache_write: 0,
        },
      },
      {
        key: "none",
        kind: "none",
        name: "",
        tokens: {
          input: 12000,
          output: 3000,
          cache_read: 0,
          cache_write: 0,
        },
      },
      {
        key: "ds-mini",
        kind: "",
        name: "ds-mini",
        tokens: {
          input: 1000,
          output: 17,
          cache_read: 0,
          cache_write: 0,
        },
      },
    ],
    devices: [
      {
        key: "d-laptop",
        kind: "",
        name: "示例笔记本",
        device: {
          kind: "desktop",
          online: true,
          reported_through: "2026-12-22",
        },
        tokens: {
          input: 1373010,
          output: 2303018,
          cache_read: 84000000,
          cache_write: 1120000,
        },
      },
      {
        key: "d-build",
        kind: "",
        name: "构建服务器",
        device: {
          kind: "agentred",
          online: true,
          reported_through: "2026-12-22",
        },
        tokens: {
          input: 9990001,
          output: 920000,
          cache_read: 18000000,
          cache_write: 50000,
        },
      },
      {
        key: "d-home",
        kind: "",
        name: "家里的台式机",
        device: {
          kind: "desktop",
          online: false,
          reported_through: "2026-12-20",
        },
        tokens: {
          input: 916666,
          output: 113000,
          cache_read: 12000000,
          cache_write: 120000,
        },
      },
    ],
  },
};

export const usageBillAnswer = {
  status: "ready",
  bill: {
    month: "2026-12",
    this_month: "2026-12",
    first_month: "2025-10",
    from: "2026-12-01",
    to: "2026-12-22",
    total: {
      usd: "119.424548621811",
      cents: 11942,
      under_one_cent: false,
    },
    providers: {
      usd: "56.974488621811",
      cents: 5697,
      under_one_cent: false,
    },
    unbound: {
      usd: "62.45006",
      cents: 6245,
      under_one_cent: false,
    },
    days: [
      {
        day: "2026-12-01",
        providers: {
          usd: "38.250012",
          cents: 3825,
          under_one_cent: false,
        },
        unbound: {
          usd: "0",
          cents: 0,
          under_one_cent: false,
        },
      },
      {
        day: "2026-12-03",
        providers: {
          usd: "6.49",
          cents: 649,
          under_one_cent: false,
        },
        unbound: {
          usd: "0",
          cents: 0,
          under_one_cent: false,
        },
      },
      {
        day: "2026-12-14",
        providers: {
          usd: "10.994666",
          cents: 1099,
          under_one_cent: false,
        },
        unbound: {
          usd: "0",
          cents: 0,
          under_one_cent: false,
        },
      },
      {
        day: "2026-12-20",
        providers: {
          usd: "1.239521921811",
          cents: 124,
          under_one_cent: false,
        },
        unbound: {
          usd: "0",
          cents: 0,
          under_one_cent: false,
        },
      },
      {
        day: "2026-12-21",
        providers: {
          usd: "0",
          cents: 0,
          under_one_cent: false,
        },
        unbound: {
          usd: "62.45006",
          cents: 6245,
          under_one_cent: false,
        },
      },
      {
        day: "2026-12-22",
        providers: {
          usd: "0.0002887",
          cents: 0,
          under_one_cent: true,
        },
        unbound: {
          usd: "0",
          cents: 0,
          under_one_cent: false,
        },
      },
    ],
    groups: [
      {
        provider: {
          key: "relay",
          kind: "",
          name: "示例中转",
        },
        cost: {
          usd: "38.250012",
          cents: 3825,
          under_one_cent: false,
        },
        rows: [
          {
            model: "claude-opus-5-6",
            tokens: {
              input: 1190004,
              output: 1220000,
              cache_read: 51000000,
              cache_write: 360000,
            },
            cost: {
              usd: "38.250012",
              cents: 3825,
              under_one_cent: false,
            },
            source: "custom",
            series: "",
          },
        ],
      },
      {
        provider: {
          key: "ds",
          kind: "",
          name: "示例模型商",
        },
        cost: {
          usd: "14.499476621811",
          cents: 1450,
          under_one_cent: false,
        },
        rows: [
          {
            model: "gpt-6.2-sol",
            tokens: {
              input: 666666,
              output: 82000,
              cache_read: 10000000,
              cache_write: 0,
            },
            cost: {
              usd: "12.234187921811",
              cents: 1223,
              under_one_cent: false,
            },
            source: "official",
            series: "",
          },
          {
            model: "ds-lite",
            tokens: {
              input: 900000,
              output: 120000,
              cache_read: 7000000,
              cache_write: 0,
            },
            cost: {
              usd: "2.265",
              cents: 227,
              under_one_cent: false,
            },
            source: "custom",
            series: "ds-*",
          },
          {
            model: "ds-mini",
            tokens: {
              input: 1000,
              output: 17,
              cache_read: 0,
              cache_write: 0,
            },
            cost: {
              usd: "0.0002887",
              cents: 0,
              under_one_cent: true,
            },
            source: "custom",
            series: "ds-*",
          },
          {
            model: "example-preview",
            tokens: {
              input: 9000000,
              output: 400000,
              cache_read: 0,
              cache_write: 0,
            },
            cost: {
              usd: "0",
              cents: 0,
              under_one_cent: false,
            },
            source: "unpriced",
            series: "",
          },
        ],
      },
      {
        provider: {
          key: "gone",
          kind: "deleted",
          name: "",
        },
        cost: {
          usd: "4.225",
          cents: 423,
          under_one_cent: false,
        },
        rows: [
          {
            model: "claude-opus-5-6",
            tokens: {
              input: 250000,
              output: 31000,
              cache_read: 2000000,
              cache_write: 120000,
            },
            cost: {
              usd: "4.225",
              cents: 423,
              under_one_cent: false,
            },
            source: "official",
            series: "claude-opus*",
          },
        ],
      },
      {
        provider: {
          key: "",
          kind: "none",
          name: "",
        },
        cost: {
          usd: "62.45006",
          cents: 6245,
          under_one_cent: false,
        },
        rows: [
          {
            model: "claude-opus-5-6",
            tokens: {
              input: 160007,
              output: 1430001,
              cache_read: 41000000,
              cache_write: 810000,
            },
            cost: {
              usd: "62.45006",
              cents: 6245,
              under_one_cent: false,
            },
            source: "official",
            series: "claude-opus*",
          },
          {
            model: "",
            tokens: {
              input: 12000,
              output: 3000,
              cache_read: 0,
              cache_write: 0,
            },
            cost: {
              usd: "0",
              cents: 0,
              under_one_cent: false,
            },
            source: "unpriced",
            series: "",
          },
        ],
      },
    ],
    agents: [
      {
        key: "deleted",
        kind: "deleted",
        name: "",
        cost: {
          usd: "66.675",
          cents: 6668,
          under_one_cent: false,
        },
      },
      {
        key: "a-front",
        kind: "",
        name: "前端工程师",
        avatar_color: "agent-1",
        avatar_icon: "code",
        avatar_hash: "9f2c",
        cost: {
          usd: "38.2503607",
          cents: 3825,
          under_one_cent: false,
        },
      },
      {
        key: "a-back",
        kind: "",
        name: "后端工程师",
        cost: {
          usd: "14.499187921811",
          cents: 1450,
          under_one_cent: false,
        },
      },
    ],
    projects: [
      {
        key: "p-mall",
        kind: "",
        name: "示例商城",
        cost: {
          usd: "100.7003007",
          cents: 10070,
          under_one_cent: false,
        },
      },
      {
        key: "p-tool",
        kind: "",
        name: "内部工具",
        cost: {
          usd: "14.499247921811",
          cents: 1450,
          under_one_cent: false,
        },
      },
      {
        key: "deleted",
        kind: "deleted",
        name: "",
        cost: {
          usd: "4.225",
          cents: 423,
          under_one_cent: false,
        },
      },
      {
        key: "none",
        kind: "none",
        name: "",
        cost: {
          usd: "0",
          cents: 0,
          under_one_cent: false,
        },
      },
    ],
    devices: [
      {
        key: "d-laptop",
        kind: "",
        name: "示例笔记本",
        device: {
          kind: "desktop",
          online: true,
          reported_through: "2026-12-22",
        },
        cost: {
          usd: "90.9803577",
          cents: 9098,
          under_one_cent: false,
        },
      },
      {
        key: "d-home",
        kind: "",
        name: "家里的台式机",
        device: {
          kind: "desktop",
          online: false,
          reported_through: "2026-12-20",
        },
        cost: {
          usd: "16.459187921811",
          cents: 1646,
          under_one_cent: false,
        },
      },
      {
        key: "d-build",
        kind: "",
        name: "构建服务器",
        device: {
          kind: "agentred",
          online: true,
          reported_through: "2026-12-22",
        },
        cost: {
          usd: "11.985003",
          cents: 1199,
          under_one_cent: false,
        },
      },
    ],
  },
};

export const usageNotEnabledAnswer = {
  status: "not_enabled",
};
