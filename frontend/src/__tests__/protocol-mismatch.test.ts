/**
 * 读懂 daemon 那句协议版本拒绝（`wireversion.Reject`），取出两端各自的版本。
 *
 * 那句话是 Go 侧 `fmt.Sprintf` 出来的英文，真正携带的信息只有两个版本号。横幅与失败说明
 * 据此把两个版本都摆出来、说「两端需要使用同一版本」，不判断哪一端更旧。
 */
import { describe, expect, it } from "vitest";

import {
  EXPECTED_REJECTION,
  readProtocolRejection,
} from "@/lib/protocolMismatch";

describe("读 daemon 的协议版本拒绝", () => {
  /**
   * 这条守卫盯的是本解析器唯一的失手方式：认不出就返回 null，而 null 是一条合法路径
   * （横幅退回原话），所以文案一漂，全部用例照样绿。`EXPECTED_REJECTION` 把「本 build
   * 预期收到的那句话」和读它的正则放进同一个文件，这里断言那一句解析得出结果——句式与
   * 正则从此只能一起改，不能一边悄悄错开。
   */
  it("本 build 预期的那种句子必须解析得出结果,不能静默退回 null", () => {
    expect(readProtocolRejection(EXPECTED_REJECTION.detail)).toEqual({
      page: EXPECTED_REJECTION.page,
      machine: EXPECTED_REJECTION.machine,
    });
  });

  it.each([
    ["0.3.0", "0.4.0"],
    ["0.5.0", "0.4.0"],
  ])("只取出两端的版本，不判断谁旧（%s / %s）", (page, machine) => {
    expect(
      readProtocolRejection(
        `peer speaks wire protocol version "${page}", this build speaks "${machine}"; both sides must use the same version`,
      ),
    ).toEqual({ page, machine });
  });

  it("认不出的句子不硬编一个版本号出来", () => {
    expect(readProtocolRejection("protocol version mismatch")).toBeNull();
    expect(
      readProtocolRejection(
        'peer reported no wire protocol version; this build speaks "0.1.0", and both sides must use the same version',
      ),
    ).toBeNull();
    expect(readProtocolRejection(undefined)).toBeNull();
    expect(readProtocolRejection("")).toBeNull();
  });
});
