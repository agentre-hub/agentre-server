import {
  AgentAvatar,
  cn,
  loadRecentCombos,
  resolveInitialSelection,
} from "@agentre-hub/agentre-ui";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import { useIsMobile } from "@/components/use-is-mobile";
import { useAliveEffect } from "@/hooks/use-alive-effect";
import {
  draftStore,
  NEW_CONVERSATION_DRAFT_KEY,
  type Draft,
} from "@/lib/drafts";

import { DraftSession, type DraftSessionProps } from "./DraftSession";
import { toPickerAgents, toPickerProjects } from "./pickerOptions";
import type { DraftEntry } from "./useDraftSelection";

const PLAIN_ENTRY: DraftEntry = {};

/**
 * 嵌在别的页里的「要做什么？」：收着时是一行。桌面宽度点开
 * 原地变成新建对话的输入框，没写字时按 Esc 或点别处收回；手机上点开整屏的新建对话页。
 * 草稿与新建对话页是同一份，写了一半的在这一行上看得到。
 */
export function HomeComposer({
  dialogs,
  expanded = false,
  ...props
}: Pick<
  DraftSessionProps,
  | "agents"
  | "agentsStatus"
  | "projects"
  | "projectsStatus"
  | "onStarted"
  | "onNewProject"
  | "onOpenProjectPaths"
  | "onProjectsChanged"
> & {
  /** 从选择列表里打开的对话框（新建项目等）。摆在里面，它们开着时输入框才不会收。 */
  dialogs?: ReactNode;
  /** 桌面宽度上直接展开、不收起；变回 false 后仍开着，照常按 Esc 或点别处才收。 */
  expanded?: boolean;
}) {
  const { t } = useTranslation();
  const nav = useNavigate();
  const isMobile = useIsMobile();
  const [open, setOpen] = useState(expanded);
  if (expanded && !open) setOpen(true);
  const boxRef = useRef<HTMLDivElement>(null);
  const rowRef = useRef<HTMLButtonElement>(null);
  /** 写了一半、或正在发出：不收。 */
  const emptyRef = useRef(true);

  const { agents, projects } = props;
  /** 点开会选中的那个 Agent。 */
  const agent = useMemo(() => {
    const picked = resolveInitialSelection({
      recents: loadRecentCombos(),
      agents: toPickerAgents(agents, t),
      projects: toPickerProjects(projects, agents),
    });
    return agents.find((a) => a.sync_id === picked?.agentId);
  }, [agents, projects, t]);

  const [draft, setDraft] = useState<Draft>();
  useAliveEffect(
    (alive) => {
      if (open) return;
      void draftStore.get(NEW_CONVERSATION_DRAFT_KEY).then((stored) => {
        if (alive()) setDraft(stored);
      });
    },
    [open],
  );
  const draftText =
    draft?.text.trim() ||
    (draft?.images.length ? t("chat.phone.draftImageOnly") : "");

  /*
    点到别处、焦点移到别处就收回。选择列表与对话框画在 body 上，DOM 里看是「别处」；
    它们在 React 树里仍是这里的后代，事件先经过下面的捕获处理器，据此认出来。
  */
  const insideRef = useRef(false);
  useEffect(() => {
    if (!open || expanded) return;
    // 输入框刚摆出来就拿到焦点，那一下早于这里开始听，留下的标记不作数：不清掉的话，
    // 头一次点别处会被当成点在里面。
    insideRef.current = false;
    const onOutside = () => {
      const inside = insideRef.current;
      insideRef.current = false;
      if (!inside && emptyRef.current) setOpen(false);
    };
    document.addEventListener("pointerdown", onOutside);
    document.addEventListener("focusin", onOutside);
    return () => {
      document.removeEventListener("pointerdown", onOutside);
      document.removeEventListener("focusin", onOutside);
    };
  }, [open, expanded]);
  const markInside = () => {
    insideRef.current = true;
  };

  const returnFocusRef = useRef(false);
  useEffect(() => {
    if (open || !returnFocusRef.current) return;
    returnFocusRef.current = false;
    rowRef.current?.focus();
  }, [open]);

  if (open && !isMobile) {
    return (
      <div
        ref={boxRef}
        onPointerDownCapture={markInside}
        onFocusCapture={markInside}
        // 在捕获阶段接：编辑器对每一个 Esc 都 preventDefault，冒泡上来时分不清有没有人
        // 用过它。没写字时编辑器里没有开着的菜单，不会抢了谁的。
        onKeyDownCapture={(event) => {
          if (
            expanded ||
            event.key !== "Escape" ||
            event.nativeEvent.isComposing ||
            !emptyRef.current ||
            // 弹层里的 Esc 只关弹层。
            !boxRef.current?.contains(event.target as Node)
          )
            return;
          returnFocusRef.current = true;
          setOpen(false);
        }}
      >
        <DraftSession
          {...props}
          entry={PLAIN_ENTRY}
          variant="inline"
          onEmptyChange={(empty) => {
            emptyRef.current = empty;
          }}
        />
        {dialogs}
      </div>
    );
  }

  return (
    <button
      ref={rowRef}
      type="button"
      data-testid="new-conversation-entry"
      onClick={() => (isMobile ? void nav("/chat?compose=1") : setOpen(true))}
      className={cn(
        "flex h-12 w-full cursor-text items-center gap-3 bg-field-fill text-left text-sm text-muted-foreground outline-none transition-colors hover:bg-field-fill-hover focus-visible:focus-outline",
        isMobile ? "rounded-xl px-4" : "rounded-2xl px-3.5",
      )}
    >
      {agent ? (
        <AgentAvatar
          name={agent.name}
          color={agent.avatar_color}
          iconKey={agent.avatar_icon}
          size="sm"
        />
      ) : null}
      <span
        className={cn(
          "min-w-0 flex-1 truncate",
          draftText && "text-foreground",
        )}
      >
        {draftText || t("chat.newPage.heading")}
      </span>
      {draftText ? (
        <span className="shrink-0 text-xs">{t("chat.newPage.draft")}</span>
      ) : null}
    </button>
  );
}
