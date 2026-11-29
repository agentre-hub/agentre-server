import { useState } from "react";

import type { SkillCommandSource } from "@agentre-hub/agentre-ui";

import { useAliveEffect } from "@/hooks/use-alive-effect";
import { api } from "@/lib/api";
import {
  fetchSkillCommands,
  type SkillAuthorization,
} from "@/lib/skillCatalog";
import { memberSkillGrantsOf } from "@/pages/org/engine";
import type { OrgAgentItem } from "@/pages/org/types";

/**
 * 输入框里那份 Skill 补全:问**这条会话跑的那台机器**「你此刻叫得动哪些 skill」。
 *
 * 它要拼齐三样来路不同的事实,这正是它存在的理由 —— 三样都不在同一个地方:
 *
 *   · **问哪台机器**:会话的目标设备指纹(中继按 `machine:<fp>` 寻址)。
 *   · **带哪份授权**:成员的技能授权存在**组织架构库**里(Agent 的
 *     engine.skill_grants_json,按授权时的运行时认),那台机器上没有那个库。谁掌握谁
 *     报进去 —— 这是 `skills.commands` 协议注释点名的一条。
 *   · **在哪个目录**:项目级 skill(`<cwd>/.claude/skills`)只在这一轮的 cwd 下
 *     才解析得出来,机器不该去猜。
 *
 * 拼不齐(没指纹 / 还不知道 backend)就一次都不问:发一次注定答错的调用,代价是
 * 菜单里出现一批叫不动的名字。
 *
 * **任何一步失败都软降级成空清单**:输入框照常能用,只是没有补全。这与
 * `fetchSkillCommands` 自己「拨不通就抛」不矛盾 —— 那一层保真,这一层是界面策略,
 * 而在输入框这个位置,「没有补全」比「整块报错挡住用户正在打的那句话」正确。
 *
 * 交出的是**目录**而不是命令:前缀、去重、按 backend 解析归共享包
 * (`useSlashCommands`),两端同一份实现。
 */
export interface SessionSkillCommandsInput {
  /** 这条会话的 Agent 同步标识。空 = 认不出是哪个 Agent,按空授权问。 */
  agentSyncId?: string;
  /** 这条会话的后端类型。空 = 还不知道,不问。 */
  backendType?: string;
  /** 目标机器的 agentred 指纹。空 = 没有可拨的对象,不问。 */
  fingerprint?: string;
  /** 这一轮的工作目录。 */
  cwd?: string;
}

/**
 * 成员对这种运行时的授权(组织读端点里 Agent 的 engine 对象)。授权是对另一种运行时做的
 * 就当空授权:同一个包名在另一种 CLI 上不是同一件东西,把它报过去等于把用户在别处授权、
 * 甚至显式关掉的包注入一个从没授权过它们的运行时(规则与组织页「技能」同一份)。
 */
export function findMemberAuthorizations(
  agents: OrgAgentItem[],
  agentSyncId: string,
  backendType: string,
): SkillAuthorization[] {
  const agent = agents.find((a) => a.sync_id === agentSyncId);
  return agent ? memberSkillGrantsOf(agent, backendType).grants : [];
}

export function useSessionSkillCommands({
  agentSyncId,
  backendType,
  fingerprint,
  cwd,
}: SessionSkillCommandsInput): SkillCommandSource[] {
  const [commands, setCommands] = useState<SkillCommandSource[]>([]);

  useAliveEffect(
    (alive) => {
      if (!fingerprint || !backendType) {
        setCommands([]);
        return;
      }

      // 授权拿不到不是不问的理由:那台机器仍答得出它自己解析的那一半 skill,
      // 而那一半恰恰是日常打得最多的。空授权只是让插件那一半退回「继承全局」。
      const authorizations = agentSyncId
        ? api<{ agents?: OrgAgentItem[] }>("/v1/workspace/org")
            .then((res) =>
              findMemberAuthorizations(
                res.agents ?? [],
                agentSyncId,
                backendType,
              ),
            )
            .catch((): SkillAuthorization[] => [])
        : Promise.resolve<SkillAuthorization[]>([]);

      void authorizations
        .then((authorized) =>
          fetchSkillCommands({
            fingerprint,
            backendType,
            cwd: cwd ?? "",
            authorized,
          }),
        )
        .then((result) => {
          if (alive()) setCommands(result.commands);
        })
        .catch(() => {
          if (alive()) setCommands([]);
        });
    },
    [agentSyncId, backendType, fingerprint, cwd],
  );

  return commands;
}
