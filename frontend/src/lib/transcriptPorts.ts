import type {
  AnswerToolApprovalInput,
  AnswerToolPermissionInput,
  AnswerUserQuestionInput,
  CallPluginPageInput,
  CallPluginPageResult,
  FillComposerInput,
  PreviewAnchor,
  SendCardAnswerInput,
  TranscriptPorts,
} from "@agentre-hub/agentre-ui";

import { consolePluginNames } from "@/lib/pluginNames";

/**
 * 浏览器端的对话流端口实现 —— 与桌面端 `transcript-ports-desktop.ts` 对位。
 *
 * 包的端口文档把这条边界说得很清楚：「渲染什么进包，**按下去会发生什么由宿主
 * 注入**」。桌面端注入 Wails 绑定，这边注入 relay RPC。
 *
 * ## 为什么从常量改成了工厂
 *
 * 此前这里是一个模块级常量，五个必需端口全是 `notWiredYet()` 抛错，理由写的是
 * 「交互卡只在 block 带 canonical 时才渲染，而中转事件流里没有 canonical，所以
 * 这条链路上它们不可达」。归约器改成产出包的 DTO（共享包的 `reduceFrames`）之后
 * 那个前提不成立了：canonical 现在真的会产出来，授权卡与提问卡会带着**能点的
 * 按钮**渲染出来。再留着抛错的桩，就是给用户一个点下去必炸的按钮。
 *
 * 所以能做的三个接到真的 RPC 上，做不到的两个如实保留抛错 —— 见下。
 */

/** 包没导出 `PreviewFileTarget`，从端口签名上取。 */
type PreviewFileTarget = Exclude<
  Parameters<NonNullable<TranscriptPorts["previewFile"]>>[1],
  string
>;

/** 宿主注入的转录动作集合。sessionId / peerFingerprint 由调用方自己闭包进去。 */
export interface ServerTranscriptPortDeps {
  submitToolPermission(input: AnswerToolPermissionInput): Promise<unknown>;
  submitAnswer(input: AnswerUserQuestionInput): Promise<unknown>;
  /**
   * 答内置写工具与插件工具的审批卡（`tool_approval`）。中继上共用 `toolApproval.answer`，
   * 插件四选审批通过 `input.decision` 传明确决议。
   */
  submitToolApproval(input: AnswerToolApprovalInput): Promise<unknown>;
  /**
   * 请宿主接手预览这个文件。**给不给这个动作本身就是能力探测**：不给就不装这个
   * 端口，包里的文件链接因此整个不出入口，而不是出一个点了没反应的入口。
   *
   * 返回 true 表示宿主接手了。路径是会话级 relPath —— 「读哪台机器的哪个工作根」
   * 由宿主自己闭包带着。
   */
  previewFile?(path: string, anchor?: PreviewAnchor): boolean;
  /** 对话卡片按钮提交：把结构化答案与可读正文发回当前会话。不给则卡片按钮不可提交。 */
  sendCardAnswer?(input: SendCardAnswerInput): Promise<unknown>;
  /** 插件页面向输入框填文本（不自动发送），带来源标记。不给则插件页面禁用发消息。 */
  fillComposer?(input: FillComposerInput): void;
  /** 读取对话卡片未发送的本机草稿。 */
  loadCardDraft?: NonNullable<TranscriptPorts["loadCardDraft"]>;
  /** 保存或清除对话卡片未发送的本机草稿。 */
  saveCardDraft?: NonNullable<TranscriptPorts["saveCardDraft"]>;
  /** 插件页面发起的 tools/call，经中继发往会话所在设备并走工具闸门。 */
  callPluginPage?(input: CallPluginPageInput): Promise<CallPluginPageResult>;
  /** 打开指定插件的设置页（插件不可用提示条的处理入口）。 */
  openPluginSettings?(pluginSyncId: string): void;
}

/**
 * 这两个动作**中继上没有对应方法**。
 *
 * OpenClaw 的 exec 审批与计划动作都是桌面端经 Wails 直连本机 runtime 做的，没有
 * 走中继的形态。
 *
 * 抛错而不是 no-op：一个点了什么都不发生的按钮只有用户能发现，而抛错当场暴露。
 * 目前这两条也确实到不了 —— 归约器不产带 actions 的计划块，exec 审批卡在没有
 * `allowedDecisions` 时是只读的。哪天它们能点了，这里就是那次改动的入口。
 */
function notWiredYet(action: string): never {
  throw new Error(
    `Transcript port "${action}" has no relay method on the browser host`,
  );
}

export function createServerTranscriptPorts(
  deps: ServerTranscriptPortDeps,
): TranscriptPorts {
  return {
    // 契约：失败要**冒泡**给卡片自己的错误态，包内不吞异常、不做 toast。
    // 所以这里不 catch —— 吞掉的话按钮会显示成功，而那台机器上的工具还阻塞着。
    async answerToolPermission(input) {
      await deps.submitToolPermission(input);
    },
    async answerUserQuestion(input) {
      await deps.submitAnswer(input);
    },
    async answerToolApproval(input) {
      await deps.submitToolApproval(input);
    },

    // exec 审批与计划动作：中继没有对应方法。
    resolveExecApproval: () => notWiredYet("resolveExecApproval"),
    resolvePlanAction: () => notWiredYet("resolvePlanAction"),

    pluginNames: consolePluginNames,

    // 外链是浏览器**本来就有**的能力，如实提供。
    openExternalURL(url) {
      window.open(url, "_blank", "noopener,noreferrer");
    },

    // 预览是浏览器里**做得到**的：正文经中继从那台机器直传过来（规格 2026-09-08）。
    // 但仍然按能力探测装：宿主没给动作就没有这个端口。
    ...(deps.previewFile
      ? {
          // 定位目标（链接里写的 `:311-330`）原样转交：包解析、宿主执行，中间这
          // 一层不解释也不补默认值——包没给就是「这次不定位」。
          //
          // 包的 `path` 现在可以是 `{ root, path }`，但那只在宿主给了工作根时出现；
          // 网页端不给（根固定为会话 cwd），所以只认字符串，对象形状谢绝接手。
          previewFile: (
            _sessionId: number,
            path: string | PreviewFileTarget,
            anchor?: PreviewAnchor,
          ) =>
            typeof path === "string" ? deps.previewFile!(path, anchor) : false,
        }
      : {}),

    // 卡片、插件页面与插件设置入口全部遵循能力探测：不提供就不挂，组件按缺席态渲染。
    ...(deps.sendCardAnswer
      ? {
          async sendCardAnswer(input: SendCardAnswerInput) {
            await deps.sendCardAnswer!(input);
          },
        }
      : {}),
    ...(deps.fillComposer
      ? {
          fillComposer(input: FillComposerInput) {
            deps.fillComposer!(input);
          },
        }
      : {}),
    ...(deps.loadCardDraft
      ? {
          loadCardDraft: (key: string) => deps.loadCardDraft!(key),
        }
      : {}),
    ...(deps.saveCardDraft
      ? {
          saveCardDraft: (
            key: string,
            values: Record<string, unknown> | null,
          ) => deps.saveCardDraft!(key, values),
        }
      : {}),
    ...(deps.callPluginPage
      ? {
          callPluginPage: (input: CallPluginPageInput) =>
            deps.callPluginPage!(input),
        }
      : {}),
    ...(deps.openPluginSettings
      ? {
          openPluginSettings(pluginSyncId: string) {
            deps.openPluginSettings!(pluginSyncId);
          },
        }
      : {}),

    // openPath / readWorkspaceFile 是桌面能力（在文件管理器里打开、读工作区文件），
    // 浏览器里不存在。按包的约定，**不提供**就等于告诉组件「宿主没有这个能力」，
    // 组件会把对应入口整个不渲染 —— 而不是渲染出来点下去失败。
  };
}
