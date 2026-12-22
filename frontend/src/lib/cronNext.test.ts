import { describe, expect, it } from "vitest";

import { nextCronRun } from "./cronNext";

// 期望值由执行设备用的 robfig/cron v3.0.1 实际算出（同样的 5 段解析器），不是手推的。
// 两地换夏令时的那一夜、「日」「周」都写了限制、五年内不到点、它不认的写法都在里面。
const CASES: [string, string, string, string | 0][] = [
  ["0 9 * * 1-5", "Asia/Shanghai", "2026-12-22T01:00:00Z", "2026-12-23T01:00Z"],
  [
    "*/15 * * * *",
    "Asia/Shanghai",
    "2026-12-22T01:00:00Z",
    "2026-12-22T01:15Z",
  ],
  ["*/15 * * * *", "Asia/Kolkata", "2026-03-08T06:30:00Z", "2026-03-08T06:45Z"],
  ["0 0 1 * *", "Asia/Shanghai", "2026-12-22T01:00:00Z", "2026-12-31T16:00Z"],
  ["0 9 13 * 5", "Asia/Shanghai", "2026-12-22T01:00:00Z", "2026-12-25T01:00Z"],
  ["0 9 */2 * 1", "Asia/Shanghai", "2026-12-22T01:00:00Z", "2026-12-23T01:00Z"],
  [
    "30 2 * * *",
    "America/New_York",
    "2026-03-08T06:30:00Z",
    "2026-03-09T06:30Z",
  ],
  [
    "30 2 * * *",
    "America/New_York",
    "2026-11-01T05:45:00Z",
    "2026-11-01T07:30Z",
  ],
  ["30 2 * * *", "Europe/London", "2026-10-25T00:45:30Z", "2026-10-25T02:30Z"],
  [
    "30 2 * * *",
    "Australia/Lord_Howe",
    "2026-12-22T01:00:00Z",
    "2026-12-22T15:30Z",
  ],
  [
    "30 1 * * *",
    "America/New_York",
    "2026-03-08T06:30:00Z",
    "2026-03-09T05:30Z",
  ],
  [
    "30 1 * * *",
    "America/New_York",
    "2026-11-01T05:45:00Z",
    "2026-11-01T06:30Z",
  ],
  ["30 1 * * *", "Europe/London", "2026-10-25T00:45:30Z", "2026-10-25T01:30Z"],
  [
    "30 1 * * *",
    "Australia/Lord_Howe",
    "2026-12-22T01:00:00Z",
    "2026-12-22T14:30Z",
  ],
  ["0 9 29 2 *", "Asia/Shanghai", "2026-12-22T01:00:00Z", "2028-02-29T01:00Z"],
  ["0 9 30 2 *", "Asia/Shanghai", "2026-12-22T01:00:00Z", 0],
  [
    "0 9 * jan,jul mon",
    "Asia/Shanghai",
    "2026-12-22T01:00:00Z",
    "2027-01-04T01:00Z",
  ],
  [
    "5/20 8-10 * * ?",
    "Asia/Shanghai",
    "2026-12-22T01:00:00Z",
    "2026-12-22T01:05Z",
  ],
  ["0 9 * * 7", "Asia/Shanghai", "2026-12-22T01:00:00Z", 0],
  ["0 9 * * 5-1", "Asia/Shanghai", "2026-12-22T01:00:00Z", 0],
  [
    "59 23 31 12 *",
    "Asia/Shanghai",
    "2026-12-22T01:00:00Z",
    "2026-12-31T15:59Z",
  ],
  ["0 9 */1 * 1", "Asia/Shanghai", "2026-12-22T01:00:00Z", "2026-12-28T01:00Z"],
  ["0 9 */1 * 1", "Asia/Kolkata", "2026-03-08T06:30:00Z", "2026-03-09T03:30Z"],
];

describe("nextCronRun", () => {
  it.each(CASES)("%s @ %s，从 %s 起", (expr, timezone, now, want) => {
    expect(nextCronRun(expr, timezone, Date.parse(now))).toBe(
      want === 0 ? 0 : Date.parse(want),
    );
  });

  it.each([
    ["", "UTC"],
    ["0 9 * *", "UTC"],
    ["0 9 * * L", "UTC"],
    ["60 9 * * *", "UTC"],
    ["*/0 * * * *", "UTC"],
    ["0 9 * * *", ""],
    ["0 9 * * *", "Local"],
    ["0 9 * * *", "Mars/Base"],
  ])("算不出就给 0：%s @ %s", (expr, timezone) => {
    expect(nextCronRun(expr, timezone, Date.UTC(2026, 0, 1))).toBe(0);
  });
});
