/** 手机页头左右两端的 44px 图标键（☰、‹、＋、•••）。 */
export const PHONE_HEADER_BUTTON_CLASS =
  "relative flex size-11 shrink-0 items-center justify-center rounded-md text-foreground outline-none hover:bg-rail-accent focus-visible:focus-outline";

/**
 * 贴边那一颗往外挪多少：让**图标的笔画**落在正文 16px 的左右沿上，而不是让 44px 的
 * 命中区对齐——‹ 的笔画离它自己的命中区左沿有 19px，只对齐命中区，返回键就比下面的
 * 卡片缩进去一截。
 */
export const PHONE_HEADER_EDGE_CLASS = {
  start: "-ml-[19px]",
  end: "-mr-4",
} as const;
