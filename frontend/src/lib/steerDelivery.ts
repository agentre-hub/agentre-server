/**
 * 运行中发的消息会怎么送达：一条会话此刻的能力（执行端自报）。能力与应答怎么对成排队条上的
 * 样子在共享包里（`expectedSteerMode` 与排队状态 `message-queue`）。
 *
 * 能力按**会话**问（`runtime.capabilities` 带 `conversationId`）：同一个后端在不同会话上可以
 * 不同，claudecode 要看那条会话跑的 CLI 版本。
 */
import type {
  SteerDeliveryMode,
  SteerDeliveryProfile,
} from "@agentre-hub/agentre-ui";

/** 解 `runtime.capabilities` 的 `delivery` 那一格；没答时为 null。 */
export function decodeDeliveryProfile(
  raw: unknown,
): SteerDeliveryProfile | null {
  const delivery = (raw as { delivery?: unknown } | null | undefined)?.delivery;
  if (typeof delivery !== "object" || delivery === null) return null;
  const d = delivery as {
    modes?: SteerDeliveryMode[];
    nowKeepsCommands?: boolean;
    imagesMidTurn?: boolean;
  };
  return {
    modes: d.modes ?? [],
    nowKeepsCommands: d.nowKeepsCommands ?? false,
    imagesMidTurn: d.imagesMidTurn ?? false,
  };
}
