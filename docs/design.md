# Design system

The frontend is React 19 + Vite + Tailwind 4 + shadcn components, embedded into the
Go binary at build time. It ships **light and dark**, **desktop and mobile**, and
**English and Simplified Chinese** — all four are supported, so all four have to work
in anything you add.

## Source of truth

This document records the design contract that is present in the tracked frontend:
tokens, reusable components, layout rules and their guard tests. The current code is what
ships; when it and this document disagree, verify the rendered result and update the owning
implementation and this contract together. Do not cite an untracked canvas or a deleted
spec as branch-verifiable evidence.

## Colour tokens

There is exactly one place colours are defined: the shared package's `styles/tokens.css`
(`@agentre-hub/agentre-ui`, pinned in `frontend/package.json`). `:root` holds the light
values, `.dark` overrides them, and its `@theme inline` block maps each to a semantic
utility name. `frontend/src/styles/globals.css` declares no colour and no alias; a second
alias of the same name would silently shadow the package's.

```
--background / --foreground     page surface + text
--card / --card-foreground      raised surface
--popover / --popover-foreground
--primary / --primary-foreground    brand, also --ring
--primary-soft / --primary-text     brand tint + readable brand text
--secondary / --muted / --accent    + their -foreground pairs
--subtle-foreground             the third text level, below muted
--border / --border-strong / --input
--destructive / --destructive-foreground / --destructive-soft
--status-running / -bg, --status-waiting / -bg / -foreground / -badge, --status-idle, --status-error
--code-surface / --code-foreground / --code-muted-foreground
--chrome / --sheet / --raised   the surface ladder: the frame, the work page, the selected item
--sheet-shadow                  the work page's lift (light theme only)  → content-sheet
--rail-accent                   hover on the chrome band
--field-fill / --button-fill    relative fills (+ -hover), 5/7% and 8/12% of --foreground
--fill-muted-foreground         muted text on those fills
--heat-0 … --heat-4             the overview heatmap's five-level scale
--overlay-shadow                elevation for dialogs   → shadow-overlay
--overlay-scrim                 the dim behind a dialog → bg-scrim
```

The two `--overlay-*` names are deliberate. Tailwind v4 derives utilities from the
`--shadow-*` and `--color-*` namespaces, so a root token literally named
`--shadow-overlay` would make the mapping `--shadow-overlay: var(--shadow-overlay)`,
which references itself.

**Write `bg-background`, `text-muted-foreground`, `bg-sheet`, `bg-scrim`.
Never write `bg-slate-900`, `text-white`, `#0f172a` or `rgba(...)` in a `.ts`/`.tsx` file.**

This is enforced — `no-restricted-syntax` in `frontend/eslint.config.js`, with the patterns
in `frontend/eslint-rules/design-tokens.js` and a guard test in
`frontend/src/__tests__/eslint-guardrails.test.ts`. The rule catches variants and opacity
modifiers too (`dark:bg-black/70`, `text-red-500/50`).

The reason is not tidiness. A literal colour does not change between themes, so it looks
correct in whichever mode you built it in and wrong in the other — and nobody notices until
a user in the other mode complains.

Need a colour that has no token? **Add the token to the shared package** — to both
`:root` and `.dark`, with its `--color-*` alias in `@theme inline` — and bump the pin, then
use it. This site declares no colour of its own. Use a name that has no alias and nothing
errors: the utility simply generates no rule, so the element renders with no colour at all.
`frontend/src/__tests__/design-token-contract.test.ts` guards that this site does not
re-declare a token the package already has, and that the source only uses declared tokens.

Only `eslint-rules/` is exempt from the literal-colour rule, because it is where the banned
colour names are listed. No `.ts`/`.tsx` file may hard-code a colour.

### A token has a role

Using a token is not enough; it has to be the token for that job. The same module and guard
test enforce four role rules, kept verbatim identical to the desktop repository's module so
that one class string is never legal in one host and banned in the other:

- **Text on a soft background takes the `-text` role.** A status, destructive or brand
  colour has a saturated fill (dots, solid backgrounds, a stand-alone icon) and a `-text`
  value for words. `bg-status-waiting-bg text-status-waiting` is rejected; write
  `text-status-waiting-text`. The rule only sees a soft background and its fill in one class
  string — coloured *words* written straight onto a card or a parent's soft background
  (`<p className="text-xs text-destructive-text">`) are the author's job to get right.
- **Keyboard focus is never hand-assembled.** Any `ring-ring` in `.ts`/`.tsx` is rejected;
  see [Accessibility](#accessibility) for the two shared looks.
- **Identity colours are not text.** `text-agent-N` is rejected; the 16 identity colours
  were tuned for a swatch with a white glyph (`bg-agent-N text-agent-foreground`).
- **Hover is `accent`, not a resting surface.** `hover:bg-muted` and `hover:bg-secondary`
  are rejected: each shares its value with another surface, so the feedback lands at 1.00.
  Use `hover:bg-accent`, or `hover:bg-accent/60 hover:on-accent` for a lighter touch —
  `on-accent` re-points muted text so it stays readable on the translucent fill.

### Structural lines

The console is borderless: areas are told apart by the surface ladder and by fills, never
by a line. Three surfaces make the ladder (all from the shared package, no local values):

- **`chrome`** — the frame: SideNav, TopBar, the admin console's phone drawer, the index column
  of a page that declares one, and the auth screens' page background.
- **`sheet`** — the work page that floats on the chrome (`content-sheet` on desktop,
  `bg-sheet` full-bleed on mobile), and the auth card.
- **`raised`** — the selected item on the chrome: the active `ConsoleNavItem`, and the
  selected row of an index column — Chat's session row, Org's index row and department
  header. Those rows come from the shared package; they are `raised` only because the
  shell puts the index column on the chrome (on the sheet, light `raised` is the same
  `#ffffff` and the selection disappears). Do not give them the blue
  `sidebar-selected-bg` instead: an org row's `text-destructive-text` tail falls to 3.85:1
  on it in dark, against 5.32:1 on `raised`.

Inside a sheet, a block (a metric tile, an empty state, a settings group, a code block, a
field) is a **relative fill**: `bg-field-fill` (hover `bg-field-fill-hover`) for fields and
passive blocks, `bg-button-fill` (hover `bg-button-fill-hover`) for buttons. They are
`--foreground` mixed over whatever is underneath, so they read on the sheet, on the chrome
and on another fill, in both themes. Do not give them an opacity suffix: the fill
utilities also re-point muted text at `--fill-muted-foreground`, and a suffix loses that.
Rows are separated by spacing, not by `divide-*`.

Three rules in `frontend/eslint-rules/design-tokens.js` enforce this (the regexes are
copied verbatim from the desktop repository's module, which owns them; they are not
shipped by the shared package):

- **Divider-coloured edge** — `border-border`, `border-b-border`, `border-l-sidebar-border`
  and any `border-*-border` except `control-border` and `field-border`. Only the *colour* is
  matched, not the width, so a bare `border-t` is not reported; the colour is what makes
  it a divider.
- **`divide-*`** — the utility exists only to draw a line between siblings.
- **Field edge** — `border-input` and `border-field-border`. Fields and outline buttons
  take a fill instead.

What stays legitimate, because the lines carry meaning: the focus ring
(`focus-visible:focus-outline`, `focus-outline-inset`), the unchecked edge of a checkbox,
radio or switch (`border-control-border`), a status colour bar (`border-l-2
border-l-status-running`), a drag-and-drop target (`border-dashed border-ring`) and the
"sending…" message that has left the browser but whose echo has not arrived yet
(`PendingSendBubble state="sending"`: `border-dashed border-muted-foreground/40`), which
the queued message shares on a phone (on desktop the queued one keeps its filled block) — none
of these is a divider colour, so the rules do not see them. A genuine keeper the class
table cannot recognise gets `// eslint-disable-next-line no-restricted-syntax -- <reason>`
on the line; the reason is mandatory. Tests and `eslint-rules/` are exempt, as for the other
rules. The guard test is `frontend/src/__tests__/eslint-guardrails.test.ts`.

### The canvas's names are not the code's names

The boards say `brand`, `surface`, `text`, `ok`, `warn`, `idle`. The code keeps shadcn's
names for the surfaces and the desktop app's `status-*` names for the states, so that a
palette fix lands once and both products get it. Holding a board, read across:

| On the board | Token (shared `tokens.css`) | What you type |
| --- | --- | --- |
| `bg` | `--background` | `bg-background` |
| `surface` | `--card` | `bg-card`, `text-card-foreground` |
| `surface-raised` | `--popover` | `bg-popover`, `text-popover-foreground` |
| `code-bg` | `--code-surface` | `bg-code-surface` |
| `chrome` (the frame) | `--chrome` | `bg-chrome` |
| `sheet` (the work page, auth card) | `--sheet` | `bg-sheet`, or `content-sheet` for the desktop page |
| (the session header band) | `--sheet-header` | `bg-sheet-header` |
| `raised` (selected item on chrome: nav item, session / org index row) | `--raised` | `bg-raised` |
| (relative fills) | `--color-field-fill`, `--color-button-fill` | `bg-field-fill`, `bg-button-fill` |
| `text` | `--foreground` | `text-foreground` |
| `text-muted` | `--muted-foreground` | `text-muted-foreground` |
| `text-subtle` | `--subtle-foreground` | `text-subtle-foreground` |
| `brand` | `--primary` | `bg-primary`, `border-primary`, `ring-primary` |
| `brand-fg` | `--primary-foreground` | `text-primary-foreground` |
| `brand-soft` | `--primary-soft` | `bg-primary-soft` |
| `brand-text` | `--primary-text` | `text-primary-text` |
| `ok` | `--status-running` | `text-status-running` |
| `ok-soft` | `--status-running-bg` | `bg-status-running-bg` |
| `warn` | `--status-waiting` | `text-status-waiting` |
| `warn-soft` | `--status-waiting-bg` | `bg-status-waiting-bg` |
| `warn-fg` | `--status-waiting-foreground` | `text-status-waiting-foreground` |
| `idle` | `--status-idle` | `text-status-idle` |
| `danger` | `--destructive` | `text-destructive`, `bg-destructive`, `border-destructive` |
| `danger-soft` | `--destructive-soft` | `bg-destructive-soft` |
| `danger-fg` | `--destructive-foreground` | `text-destructive-foreground` |
| `scrim` | `--overlay-scrim` | `bg-scrim` |
| `heat-0`…`heat-4` | `--heat-0`…`--heat-4` | `bg-heat-0` … `bg-heat-4` |

Two groups do not line up, and both are intentional:

- `chrome` is one tone: the console's nav, bars and index columns are `--chrome`
  from the shared package, and `--code-surface` keeps only the command/hook output
  surfaces. `--sidebar` still exists in the package for the desktop's own sidebar family,
  but no console surface is drawn on it. `warn-fg` has its own token,
  `--status-waiting-foreground`, the near-black text on an amber fill. `NavBadge` fills with
  `--status-waiting-badge`, the bright amber in both themes: light `--status-waiting` is
  darkened for small dots and reads as brown over a badge.
- `--heat-0`…`--heat-4` are also shared-package tokens. The heatmap itself is the shared
  package's `Heatmap`; it paints an empty day with `bg-button-fill`, which follows the
  surface under it, and levels 1–4 with `bg-heat-1…4`.
- The canvas also carries `proj-1`…`proj-5`. Nothing in this repo uses them — they belong
  to console surfaces outside this flow — so they are absent from `globals.css`. Adding a
  token nobody uses just creates a pair of values that silently drift apart between `:root`
  and `.dark`.
- The code carries tokens the boards never name: `--secondary`, `--muted`, `--accent`,
  `--border-strong`, `--input`, `--ring`, `--status-error`, `--code-foreground`,
  `--code-muted-foreground`. They are what shadcn's component styles and the desktop
  palette need. Leave them alone unless a component asks for them.

`design-token-contract.test.ts` holds the authoritative list of names *and* both values of
each. Change a colour there first — that is the test that goes red.

## Type scale

Tailwind's default `--text-*` steps are untouched, so `text-xs` is 12px, `text-sm` 14px,
`text-2xl` 24px. Two of the canvas's steps — 13 and 15 — are not Tailwind steps, and are
written as arbitrary values rather than rounded to the nearest one.

| Role on the board | Class | Size / weight | Where it lands |
| --- | --- | --- | --- |
| H1 | `text-2xl font-semibold` | 24 / 600 | every screen's `<h1>` |
| Name | `text-[15px] font-semibold` | 15 / 600 | product name in `AuthLayout`, device name in `DeviceApproval` |
| Eyebrow | `text-xs font-semibold` + `text-primary-text` | 12 / 600 | the "device authorization" line above the title |
| Body | `text-sm` | 14 / 400 | the paragraph under a title |
| Body strong | `text-sm font-semibold` | 14 / 600 | device name on the result screens |
| Small | `text-[13px]` | 13 / 400–500 | code-confirmation prompt, inline code error, countdown |
| Caption | `text-xs` | 12 / 400 | footer, hints, fine print, `platform · version` |
| Mono, inline | `font-mono` + `text-xs` / `text-[13px]` / `text-sm` | 12–14 / 400–600 | identifiers, see [Mono](#the-mono-font) |
| Mono, code box | `font-mono text-[22px] font-semibold sm:text-[26px]` | 22→26 / 600 | `CodeInput` |
| Mono, confirmation code | `font-mono text-[28px] font-semibold tracking-[7px] sm:text-[34px]` | 28→34 / 600 | `DeviceApproval` |
| Console wordmark | `text-[15px] font-semibold` | 15 / 600 | product name in `AppShell`'s Brand |
| Console title | `text-[15px] font-bold` | 15 / 700 | `AppShell` TopBar title slot |
| Console h1 / section title | `text-sm font-bold` | 14 / 700 | Overview stats-card titles |
| Console card title | `text-[13px] font-bold` | 13 / 700 | Account section card title |
| Metric value | `text-[23px] leading-none font-bold` | 23 / 700 | the shared `Metric` tiles (Overview) |
| Metric label / sub | `text-[11.5px]` / `text-[10.5px]` | 11.5 / 10.5 | the shared `Metric` label and optional sub |
| Empty-state title | `text-lg font-bold` | 18 / 700 | the shared `EmptyState` title |
| Console small | `text-xs` | 12 / 400–500 | rows, chips, TopBar counts |
| Console caption / mono meta | `text-[10px]` / `text-[11px]` | 10–11 / 400–600 | brand sub, account meta, badges, `online/total` Meta |

The canvas's scale also names `Display / 32 · 600` and `H2 / 18 · 600`. Neither has a use in
this flow, so no class carries one; add `text-[32px]` / `text-lg` at 600 when a screen
finally needs them, rather than stretching a step that is already spoken for.

Three things the table does not show:

- **Weights are 400, `font-medium` (500) and `font-semibold` (600), with `font-bold`
  (700) reserved for the console's titles** — the TopBar, section titles, `Metric` values
  and `EmptyState` titles. The auth canvas's headings are all 600.
- **Line height needs saying out loud.** Tailwind pairs `text-sm` with a 20px line height
  (≈1.43); the canvas asks for 1.5–1.6 on multi-line body copy. Where it matters the class
  is explicit — `leading-[1.5]` on the full-access risk paragraph in `DeviceApproval.tsx`.
- **The 404 numeral is not a type step.** It is `text-7xl font-semibold text-border-strong`
  and `aria-hidden`, i.e. a graphic that happens to be made of digits.

## Spacing

Tailwind's spacing scale is 4px per step, and the boards were drawn on the same grid, so
most measurements land on a step:

| px | Class | Typical use |
| --- | --- | --- |
| 8 | `gap-2` | icon ↔ its label |
| 10 | `gap-2.5` | rows inside a title block |
| 12 | `gap-3` | stacked buttons |
| 14 | `gap-3.5`, `p-3.5` | inline panel padding |
| 16 | `p-4` | the device panel, the code-surface block |
| 20 | `py-5` | top bar and footer, vertical |
| 24 | `p-6`, `gap-6`, `px-6` | card padding on mobile, block gaps inside a card, the shell's horizontal padding |
| 32 | `px-8` | top bar and footer, horizontal |
| 36 | `sm:p-9` | the login card from `sm:` up |
| 40 | `sm:p-10` | every other card's padding from `sm:` up |

A handful of values are off the grid and written as arbitrary utilities — `gap-[26px]`,
`gap-[18px]`, `gap-[11px]`, `gap-[9px]`, `gap-[7px]`, `py-[13px]`, `py-[11px]`,
`px-[18px]`. Those are measured off the boards. If one looks wrong, check the board rather
than rounding it to the nearest step.

## Radius

| Class | Value | Applies to |
| --- | --- | --- |
| `rounded-sm` | 4px | brand mark and device icon plates |
| `rounded-md` | 6px | buttons, inputs, code boxes, inline panels |
| `rounded-lg` | 8px | the cards |
| `rounded-xl` | 12px | `@/components/ui/card.tsx` and the `Dialog` panel |

**The scale comes from the shared package, and this site declares none of it.** The
package derives all four from one `--radius: 0.5rem` base
(`calc(var(--radius) ± n)` in its `@theme inline`), so the desktop app and this console
round every shared component identically.

Do not fork the scale here, not even to match literals measured off the boards. A site fork
rounds **every shared-package component** differently than on the desktop — the package
ships `MESSAGE_AVATAR_CLASS` as `size-7 rounded-lg`, and 28px against a 14px radius is a
circle where the desktop draws a rounded square. And it cannot be scoped back out of the
package's subtree: `@theme inline` bakes the literal **into the utility class** and emits no
`--radius-*` custom property. Shared components and site components round together or not
at all.

`design-token-contract.test.ts` asserts both halves: that the site's `@theme` declares no
`--radius-*` step, and that the package's chain still resolves to 4/6/8/12. The expected
values are computed from the package's own declaration rather than copied into a table, so
a deliberate change to `--radius` upstream flows through instead of going red.

`rounded-full` resolves to Tailwind's built-in. `rounded-xl` comes from the package's
`--radius-xl`, which happens to equal Tailwind's built-in 12px. `@/components/ui/card.tsx` (`rounded-xl`, no border, no shadow) is still *not*
the auth card. See [Components](#components).

## Cursors

**Do not write `cursor-pointer` on a component.** One rule in `@layer base` in
`globals.css` gives every clickable shape its hand cursor:

```css
button:not(:disabled),
[role="button"]:not([aria-disabled="true"]),
select:not(:disabled),
summary,
input:is([type="checkbox"], [type="radio"]):not(:disabled),
label:has(input:is([type="checkbox"], [type="radio"]):not(:disabled))
```

That rule exists because **Tailwind v4 dropped v3's preflight line**
`button, [role="button"] { cursor: pointer }` in favour of the browser's own
`cursor: default`. Nothing about the upgrade announces this: the DOM is unchanged, no
style errors, the suite stays green, and every button on the site quietly reverts to an
arrow. It is only visible to a mouse: a full-width clickable card reads as a dead panel.

Per-component `cursor-pointer` was the other option and it is the wrong one. The shared
package `@agentre-hub/agentre-ui` does it that way (every button class string carries its
own copy), so its components were unaffected while this site's were not — which is the
tell. Spelling the affordance out per call site means "this is clickable" depends on each
author remembering to repeat it, and one omission is a regression only a mouse can find.
One concept, one implementation.

Two exclusions in that selector list are deliberate:

- **Disabled things get no hand.** `:not(:disabled)` for `button` and `select`; a
  hand-rolled `role="button"` (the project group-header menu) has only `aria-disabled`
  to go on. Where a disabled control should read as refused rather than merely inert,
  add `cursor-not-allowed` at the call site, as the agent rows do.
- **A `label` only counts when it wraps a checkbox or radio.** The search and filter
  fields here are also written `<label><input …></label>` (the chat top bar, the org
  index); those want an I-beam. A bare `label` in the list would take them with it.

Forking is still done with a utility class — `base` sits before `utilities`, so layer
order settles it and you never have to reason about specificity. That is how the org drag
handles keep `cursor-grab`.

`cursor-affordance.test.tsx` guards it: it reads the selector list out of `globals.css`
and runs it against each shape with `Element.matches`, so it fails on a rule that was
deleted *and* on one written too wide, rather than just asserting the string is present.

## The auth shell

`@/components/AuthLayout` is the frame for the auth screens — the login flow, the `/terms`
`/privacy` `/status` placeholders (`@/pages/ComingSoon`) and 404. The privacy placeholder
also states the served credential policy: API keys are hosted for the account and stored
encrypted, synced only to the user's own desktop apps, and leased to agentred for a run
only in memory. The signed-in console uses its own frame, `AppShell` (see
[The console](#the-console)). It is a vertical
three-part layout — top bar, main, footer — on `flex min-h-screen flex-col bg-chrome`: the page background is the frame colour, the
same family as the console's chrome.

**Top bar.** Brand mark (a 28px `rounded-sm bg-primary` square holding a terminal glyph)
plus the product name at `text-[15px] font-semibold`, a flexible spacer, then `AppControls`
— the language and theme toggles, `Button size="icon-sm"` with the width and height
overridden to the board's 34px (`icon-sm` alone is 32). It sits **in the document
flow**. `frontend/src/__tests__/auth-layout.test.tsx` asserts the header is not `fixed`: an
overlay would float over whatever each page draws in that corner.

**Main.** `flex flex-1 items-center justify-center px-6` — centred both ways, and it owns
the horizontal safe margin for every page. The wrapper is
`min-h-screen`, not `h-screen`: content taller than the viewport makes the whole page
scroll instead of being clipped at the bottom.

**Footer.** One centred, wrapping row at `text-xs text-subtle-foreground`: copyright plus
links to `/terms`, `/privacy` and `/status`. Those three are public routes in `App.tsx`,
deliberately outside `RequireAuth` — the footer is also on the login screen, and a footer
link that bounces you to login is worse than no link.

**Cards.** A card is a plain element drawn as a sheet that stands on the chrome:
`rounded-2xl bg-sheet p-6 shadow-overlay sm:p-10` (Login is `sm:p-9`). No border — the
sheet/chrome step in colour and the `shadow-overlay` elevation lift it, the same rule as a
dialog. The width is per screen, and comes from the board:

| Screen | File | Width class | Rendered |
| --- | --- | --- | --- |
| Login | `pages/Login.tsx` | `w-full max-w-[424px]` | 424px |
| Device code entry | `pages/Device.tsx` | `w-full max-w-[496px]` | 496px |
| Authorization confirm | `components/DeviceApproval.tsx` | `w-full max-w-[576px]` | 576px |
| Success / denied / expired | `pages/Device{Success,Denied,Expired}.tsx` | `w-full max-w-[28rem]` | 448px |
| 404, coming soon | `pages/NotFound.tsx`, `pages/ComingSoon.tsx` | — | no card |

Login's "or" separator is the word alone; no rule is drawn on either side of it. The
device-code boxes follow the field rule: a resting `bg-field-fill` with no edge, and the
focus ring on focus.

### How it degrades on mobile

Everything is written mobile-first; `sm:` (640px) is the only breakpoint the auth screens
use, and it adds to the mobile shape rather than replacing it.

- Cards are `w-full max-w-*`, so below their maximum they fill whatever main leaves after
  `px-6`. Nothing else needs to change for them to fit.
- Card padding is `p-6 sm:p-10` — 24 on a phone, 40 on a desktop. (`Login.tsx` is the one
  exception, `p-6 sm:p-9`: its board is drawn at 36 rather than 40.)
- The six code boxes flex: `min-w-0 max-w-[54px] flex-1`, `h-14` → `sm:h-[66px]`,
  `text-[22px]` → `sm:text-[26px]`. `min-w-0` is load-bearing — without it a flex item
  refuses to shrink below its content and the row pushes a horizontal scrollbar.
- The confirmation code is `text-[28px]`, `sm:text-[34px]`.
- The approval actions stack: `flex flex-col gap-3 sm:flex-row-reverse`.
- The footer row wraps.

## The console

`@/components/AppShell` is the frame for signed-in console pages. It is a **chrome frame
holding a sheet**: on desktop a 224px SideNav plus a TopBar/work-area column, on mobile a
single column with a floating bottom menu (see [The phone's bottom menu](#the-phones-bottom-menu)).
SideNav and TopBar sit on `bg-chrome` with no line between them or between them and the work area;
the work area is one `sheet` page. See [The shell](#the-shell). The auth screens keep `AuthLayout`
(above); the two shells never nest.

### Formal UI vs design commentary

An element from a design board may enter the product only when **all four** hold:

1. it serves the user's real task on that page — it is not explaining the design, the
   review, or the capability to someone;
2. it shows data that can come from real frontend state or a backend endpoint, or is
   expressed as an honest empty state;
3. it offers an action that has a real result and real failure handling;
4. it belongs to the product information hierarchy of the corresponding desktop or mobile
   board (not a note, callout, number, connector, rule line or comparison caption).

Everything else is commentary and is **deleted from the contract, not deprecated**:
Note/Context/Prompt/Callout elements, the `p5Orc` "现状 vs 优化" explanation, `N1`/`N2`-style
rule lines, the audit "这里记什么" card, the device page's persistent "撤销这台设备"
explainer card, and any other region that only explains a capability or its consequences.
The one exception is the short danger-consequence copy inside a revoke-confirmation dialog:
it supports an irreversible decision, so it appears only after the user has already chosen
the dangerous action.

There is no mechanical shortcut — a frame-drawn card can still be commentary. The tests
pin the *consequences* instead: no persistent revoke card, no audit nav item, no fake
search affordance, no sample numbers.

### Server console primitives

Server-owned repeated shapes live in `frontend/src/components/console/` (exported from
`index.ts`) and pages compose them without copying their dimensions, status colours or
type steps. Cross-host components continue to belong to `@agentre-hub/agentre-ui` as
described in [architecture.md](architecture.md#shared-frontend-packages).

| Component | Board node | Shape (what it fixes, so no one re-measures) | Used by |
| --- | --- | --- | --- |
| `ConsoleNavItem` | `ZC7pI` nav item | `h-[34px] rounded-md px-2.5`, 17px icon, 13px label; active = `bg-raised text-primary-text`, idle = `text-muted-foreground hover:bg-rail-accent hover:text-foreground`; trailing `badge` (> 0 only) / `meta` are honest — the caller passes them only with real data. `collapsed` (the 56px rail): the label goes `sr-only`, the badge moves to the icon's corner, and the shared `Tooltip` on the right shows label, badge meaning and meta with no delay — no native `title` beside it | `AppShell` desktop SideNav, `AdminShell` |
| `PhoneMenu` | [its section](#the-phones-bottom-menu) | The floating bottom menu; geometry and behaviour in [its section](#the-phones-bottom-menu) | `AppShell` on a phone |
| `MobileDrawer` / `MobileNavButton` | — | The drawer is the admin console's only: on the shared `Dialog`, `w-[84%] max-w-[320px]`, `bg-chrome`, 220ms `ease-out` slide-in under `motion-safe:`, rows `ConsoleNavItem touch` (44px). `MobileNavButton` is a phone header's 44px left control: ☰ on an admin top-level path, nothing on a console top-level page reached from the menu, back (‹) elsewhere | `AdminShell`; pages that draw their own header |
| `StatusMark` | `zF5jv` status pill | `rounded-full px-2.5 py-[5px]`, 6px dot + `text-xs font-semibold` text in the same token; `tone` maps to `running`/`waiting`/`idle`/`error` semantic tokens only; the label is always visible text — colour is never the only signal | `Devices` row status |
| `Metric` | `IhldU` stat card | `rounded-md bg-field-fill px-3.5 py-3` (a fill, no edge), label `text-[11.5px]` + 13px icon, value `text-[23px] leading-none font-bold` + `text-xs` unit, sub `text-[10.5px]`; a data-less block renders `value="—"`, never a made-up number | `Overview` four stat tiles |
| `EmptyState` | the formal empty boards | 62px icon circle (`bg-primary-soft text-primary-text`, or warn), `text-lg font-bold` title, `text-[12.5px] leading-[22px]` body, optional action; only the shared hierarchy — page-specific content is assembled by the page from real data | `Overview` (the three distributions + the stats-unavailable state), `Devices` (no devices), the phone conversation index |
| `InlineEmpty` | an index column's empty state | `m-2.5 rounded-lg bg-field-fill p-6 text-center`, top-aligned (not vertically centred), 24px icon + `text-sm font-semibold` title + `text-2xs` body + optional action; a fill, no dashed frame; the action is omitted when the host gives no callback | `OrgIndexPanel` |

`frontend/src/__tests__/console-primitives.test.tsx` pins the sizes, states and the
"commentary must not become a component/locale key" boundary; `design-token-contract.test.ts`
pins the tokens those states use; `locale-parity.test.ts` keeps the two locale files
symmetric so commentary never enters the product copy either.

### The shell

`AppShell`'s root is `flex h-dvh flex-col overflow-hidden bg-chrome md:flex-row` —
column on mobile, two parts on desktop. The root is the **chrome**; nothing inside it
draws a line, and the work area is a separate `sheet` page floating on it (see **Main**).
**The page itself never scrolls**: scrolling lives inside `main`. That is what makes a pinned composer possible at all — with a root that grows
past the viewport, the SideNav, the TopBar and the session list scroll away with the
transcript.

**SideNav (desktop only).** `group/nav relative flex shrink-0 flex-col gap-3 bg-chrome`,
`w-[224px] p-3` (or `w-[56px] p-2` collapsed). It is the same `--chrome` as the root and
the TopBar, so it has no right border: it ends where the sheet begins. Selected item is
`bg-raised`, hover is `bg-rail-accent`. Top to bottom:

- **Brand.** A 40px row (`h-10`) holding the shared package's bare `agentreLogoUrl` mark
  (`size-8`, no backing tile — it carries its own brand blue), then the product name at
  `text-prose font-semibold` — the same `authLayout.brand` string the login screen uses —
  over a `text-3xs text-muted-foreground` line: `appShell.productSub`, "Console" (「控制台」).
  Collapsed it keeps the same 40px row and centres the mark; the words are what give way,
  not the shape.
- **The collapse handle.** A 24px `rounded-full bg-button-fill` button (hover
  `bg-button-fill-hover`; no border, no shadow, `focus-visible:focus-outline`) pinned to the
  sidebar's right edge (`absolute top-5 -right-3 z-10`), holding a
  `ChevronLeft` / `ChevronRight`. It is transparent until the pointer enters the nav
  (`group-hover/nav`) or it takes focus (`focus-visible`), so a settled sidebar spends no
  space on it. It is a child of `nav`, **not of the brand row**: there,
  collapsing would restack that row from 40px to 72px and move every destination and the
  control itself down. There is no keyboard shortcut for it: ⌘B belongs to the browser
  here and means bold inside an input, and this is a console you visit, not an editor you
  live in. The TopBar is not an option either: `ownHeader` pages draw no shell header, so
  the sidebar's way back would depend on which page you are on.
- **Nav.** Home, then the nine `DESTINATIONS` of `components/console/navDestinations.ts`, through
  the shared `ConsoleNavItem`: Home, Chat, Board, Reviews, Automations, Devices, Org,
  Plugins, Apps, Settings. Activity stats is a page under Home, not a destination. Audit is
  not among them — it has no backend.
  Trailing data is best-effort and honest (`hooks/use-nav-counts.ts`) — none of it blocks
  the shell and none is invented:
  - **Home** carries the "N things waiting for you" badge (`NavBadge`, hidden at 0 and while
    on `/home`, where the title says it): `needs_attention_online` from
    `GET /v1/agent-sessions/attention-count` (conversations waiting on a device that is
    online, no unread) plus the reviews that need you. Without both halves there is no
    number. Chat and Reviews carry none.
  - **Devices** carries a mono `online/total` Meta over the devices that run sessions
    (`runsSessions`), rendered only when `/v1/devices` resolves.
  - **Apps** carries the number of apps waiting for authorization.
  `app-shell.test.tsx` pins the order and the badges.
- A flexible spacer (the gap, not a divider line), then — only on `ownHeader` pages —
  `AppControls`, then `ConnectionEscape`, then **Account**: `h-[42px] rounded-md px-1.5` with a
  28px `rounded-full bg-primary-soft` avatar holding the first character of `display_name`
  at `text-sm font-semibold text-primary-text`, the name at `text-xs font-semibold`, and
  `appShell.accountMeta` at `text-[10px] text-subtle-foreground`. The row renders only once
  `/v1/auth/me` resolves — no account fetched, no fake avatar. The second line is always the
  email: identity and staleness do not compete for it.
- **Is this screen live**, in one place. The avatar carries an 8px pip
  (`ConnectionPip`, ringed in the surface it sits on) in all three states of the account
  relay channel — `connected` green, `connecting` amber and pulsing, `disconnected` neutral
  grey. Grey, not red: the data is still correct, only up to 30 seconds old. What needs a
  hand gets its own block instead — `ConnectionEscape`, directly above the account row and
  **only** while disconnected: expanded it is a full-width `bg-status-waiting-bg` button
  reading `appShell.connection.degraded` over `appShell.connection.retry` on two lines
  (side by side, English truncates the "every 30s" half away in 224px); collapsed and on the
  mobile TopBar it is a 32px amber icon button carrying both strings in its accessible name.
  One click reconnects. A settled channel costs the sidebar nothing: `connected` and
  `connecting` draw no block at all, and `connecting` heals itself — pressing anything there
  only interrupts its own backoff.

**TopBar.** `h-[calc(52px+env(safe-area-inset-top))] shrink-0 items-center gap-3
bg-chrome px-4` — the chrome colour, no bottom border and not `bg-card`: it is the same
surface as the SideNav, so the SideNav and TopBar read as one L-shaped frame around the
sheet. (The connection pip's ring is `ring-chrome` for the same reason.) Left to right: a title slot at `text-[15px] font-bold` (the page's `nav.*` label), a
flexible spacer, the page's `right` slot, then `AppControls`. On a phone the bar ends at
`right` and the disconnected escape (account, language and theme are on 「更多」), and the
home page passes `phoneHeader={false}`: no bar, its composer row is first. Both `title` and `right` are optional. `right` holds page controls, such as
Overview's range segment. A bare count does not go there: a number with no label next to it
cannot be read as what it counts, so the waiting count and device totals live on the SideNav,
where the destination names them. Liveness has exactly one outlet too, the pip on the
account block; no TopBar indicator repeats "some machine is online", which the SideNav's
Devices meta, the Devices page and Overview's online tile already answer.

A page can also take the whole band over with **`ownHeader`** — the shell then draws no
header at all. Chat does this: on mobile, 52px cannot hold title + page actions + account
+ language/theme (stacking them blew the bar out to ~100px with the title clipped to 「对.」),
so the page keeps identity and global controls on its first row and gives search its own.
On desktop the shell moves `AppControls` (language / theme) to the bottom of the SideNav —
vertical when collapsed — so they sit on the chrome, never in a corner of the sheet. The
row that holds the `index` column and the sheet then gets a `pt-2`: the sheet's top edge
still clears the chrome, and because the index column moves down with it, Chat's 56px list
head and 56px detail band stay on one horizontal line instead of sitting 8px apart.

**Phone page headers are one component.** On mobile every `ownHeader` page — Board, Agent and
department detail, Devices, Overview, Settings — draws its header with `PhonePageHeader`
(`frontend/src/components/PhonePageHeader.tsx`), and the shell's own mobile TopBar is the same
component. It is 52px plus `env(safe-area-inset-top)`, full-bleed `bg-sheet`, with 44×44 buttons
and 20px icons; back is ‹ (`ChevronLeft`) and more is ••• (`Ellipsis`). White, because an
installed iOS app draws its `default` status bar pure white, and any other fill between that bar
and the white page reads as a broken grey strip. It has two layouts, chosen from where the page
was opened:

- **Large** — a page on the bottom menu, opened from the menu. No back button; a left-aligned
  `text-2xl` title, the subtitle after it on the same baseline.
- **Centred** — anything opened from another page (back on the left), and pages whose title is
  itself a switcher (`centered`: the board's project picker, like the chat list's scope).

**The 16px gutter is measured to the ink.** Header icons sit in 44px buttons, so the button is
pulled outwards until the icon's stroke lines up with the content edge: `PHONE_HEADER_EDGE_CLASS`
here, `PageHeaderAction` in the shared package. Phone pages use `px-4`; a list whose rows carry
their own padding subtracts it.

The subtitle slot collapses when it renders nothing (an idle save status), so
the title stays vertically centred. Wrap the page in `PhonePage` under `AppShell flush ownHeader`
so the header sits outside the scroll area instead of inside `main`'s padding, where it would
render as an inset box that scrolls away. The conversation and draft bands are also 52px
with ‹ on `bg-sheet`. There is still no divider — text that
scrolls up under the band is faded out by the scroll area's `transcript-fade-top`. Their meta
line is `status · agent` only; the machine name lives in the ••• info sheet, because the three
parts shrink in proportion to their width and a long host name left the status as "空..".

**Pull to refresh.** Home, activity statistics and the data lists (`isRefreshablePath`) refresh
when pulled down from the top: an app on the home screen has no browser reload button. The shell
owns the gesture (`PullToRefresh`), so pages do nothing. The list itself moves with the finger,
with increasing resistance, and the ring is drawn in the gap it leaves, never over content; a
full ring means letting go will refresh. `pullRefresh` wakes every account-channel subscriber,
the same path as a reconnect; a page that does not subscribe registers with
`subscribePullRefresh`.

**Small text is 1px larger on phones.** `text-2xs` and `text-3xs` are 11px and 10px on desktop,
12px and 11px below `md`, through the package's `--ui-text-2xs` / `--ui-text-3xs`. Do not write
literal sizes below 12px.

**Page layout is declared to the shell.** A page is either a *whole sheet* (the default) or
an *index column plus a sheet*. The second is declared with **`index`**, a `ReactNode`
(`Chat` passes its session `ResizableSidebar`, `Org` its fixed index column). On desktop
the shell places `index` (`data-testid="app-index"`) on the chrome, to the left of the
sheet and, when there is a TopBar, below it; `children` is the detail, inside the sheet.
The index column paints no background of its own — what is under it is the chrome. On
mobile there is no room for side-by-side, so `index` is not rendered: the shell shows only
`children` as a full sheet, and the page decides whether this screen is the index or the
detail. Pages therefore never paint their own root background.

**Mobile session detail and draft: `immersive`** — when `immersive={true}` the shell hides
the TopBar and the bottom menu, and `main` handles safe-area insets at top and bottom.
The conversation detail page (`/chat/:conversationId`) and new-conversation draft render this
way on mobile, so a session occupies the full viewport with a single fixed 52px header band
(see [The detail's three bands](#the-details-three-bands)). Desktop and embedded forms ignore
`immersive`. Loading / not-found / error states keep the back link through the header band. A page rendered
`immersive` must not add its own top inset as well — the new-conversation draft therefore
leaves it to the shell.

**Main (the sheet).** The work area is `data-testid="app-sheet"`, holding `main`. On desktop
it is the shared `content-sheet` utility: `--sheet` background, 12px radius, `overflow:
hidden` to clip the radius, a right and bottom margin of 8px (the top butts the TopBar and
the left butts the SideNav or `index`), and the light-theme `--sheet-shadow`. On mobile it
is `bg-sheet` full-bleed — no gap, no radius, so the 375px width is not spent on a margin;
the chrome/sheet colour step still separates it from the bars. Because the sheet clips
overflow, scrolling lives in the `main` inside it. `main` is `min-h-0 min-w-0 flex-1
overflow-y-auto px-4 py-5 md:px-8 md:py-6`; each page owns its own `mx-auto w-full
max-w-[1200px]` column inside it. Pages that fill the sheet themselves pass **`flush`**:
`main` then drops its padding and its scrollbar (`overflow-hidden`) and the page bands the
space itself. Chat, Issues, Org and the full-screen session detail do this — that, not a
negative margin, is how they sit flush against the sheet's edges. A page that draws its own
sheet marks its root **`data-own-sheet`**: on desktop the shell then drops its background,
radius, shadow and margin (`has-[[data-own-sheet]]:…`) and leaves the bare chrome. Only the
open conversation does this, because its tool windows sit beside the conversation as sheets
of their own; loading and not-found keep the shell's sheet.

### The phone's bottom menu

Below `md` there is no SideNav and no drawer: `components/console/PhoneMenu.tsx` floats over
the page. 「首页」 is leftmost and 「更多」 rightmost; between them sit up to three
destinations the user picks (default Chat, Board, Devices), stored per browser under
`agentre.console.phoneMenu` (`lib/phoneMenu.ts`: unknown and repeated entries are skipped,
an unreadable value means the default, an empty list is a valid choice).

- **`/more`** (`pages/More.tsx`): account, every destination not on the menu (reviews waiting,
  devices online/total, apps waiting), then theme and language. **`/more/menu`**
  (`pages/EditMenu.tsx`) adds, removes, moves up and resets; changes apply at once. Both
  redirect to `/home` at desktop width.
- **Where it shows:** `/home`, `/home/stats`, `/more`, `/more/menu`, `/account` and each destination's
  top-level path (`hasPhoneMenu`). Not on deeper paths, on an `immersive` page or a page
  passing `phoneMenu={false}`, while the soft keyboard is up, or under an overlay. The shell
  sets `--phone-menu-clearance` so scrolled content clears it.
- **Switching:** menu destinations replace each other in history; a page opened from Home or
  「更多」 pushes one entry, keeps the mark there and gets a back button
  (`console/phoneNav.ts`; opened directly, `/home/stats` belongs to Home and any other page
  not on the menu to 「更多」).
  Tapping the current page scrolls to the top, and each top-level page keeps its scroll and
  filters (`console/phoneScroll.ts`, `lib/keptState.ts`). On return the position is held for
  5 s, or until the user touches anything, because blocks change height as they load.
- **Numbers:** Home carries the waiting count (not while on it), Apps its pending count, and
  「更多」 a dot when Apps is waiting and not on the menu.
- **Geometry:** `popover` pill above the home indicator, cells at least 44px, width by cell
  count so five fit 320px.

`phone-menu.test.tsx` pins the behaviour; `app-routes.test.tsx` pins that `/` lands on `/home` at
every width. The admin console keeps its own drawer (`admin-shell.test.tsx`).

### Home (`/home`)

`pages/Home.tsx` is the landing page at every width (`/` and login go there). Top to bottom:

- **「要做什么？」** (`newconv/HomeComposer.tsx`): one row with the Agent's avatar, or the
  kept draft. On desktop it opens in place into `DraftSession` (`variant="inline"`), closing
  on Esc or an outside press only while empty; on a phone it opens `/chat?compose=1`.
- **Title and waiting cards.** 「N 件事等你」 counts waiting conversations on online devices
  plus reviews that need you; no unread, and no number unless both were read in full. The
  cards are the shared `AttentionQueue` (at most 20, offline ones last), fed by
  `hooks/use-attention-items.ts` over `lib/attentionFeed.ts`, which reads each online device
  only while the page is visible. Stored content shows first and is read-only until current.
- **New results** (failed-and-unseen or unread, from the 50 latest conversations) and
  **in progress** (running or background work, not waiting): at most 3 rows each on desktop,
  5 on a phone, where each block folds. An empty block is not drawn.
- **Devices and today's automations** (absent when none), from `pages/home/OverviewBlocks.tsx`.
  On a phone only when nothing waits and there is little else to show.
- **Activity stats** (`pages/home/ActivityBlock.tsx`), always last. Desktop: one row with the
  shared `Heatmap`, conversations in 7 days and the streak on the left; today's tokens, seven
  bars and this month's cost on the right. Phone: the heatmap at the 13px cell size (the whole
  picture opens `/home/stats`, single days are read there) and one line of figures, the same
  whether or not the page is busy. The heatmap (`/v1/stats/overview`) and usage
  (`/v1/usage/*`) load and fail separately. With activity statistics off the heatmap still
  covers saved conversations and the usage half says how to turn it on; with no conversation
  either, one row says so.

Each block fails and retries on its own. An account with no device that runs sessions sees
only 「先连上一台设备」. Desktop restores the scroll position on return. `home-page.test.tsx`,
`home-composer.test.tsx` and `attention-items.test.tsx` pin this.

### Activity stats (`/home/stats`, `pages/Overview.tsx`; board `r5xRl` / `XwJfx` dark)

A page under Home: the desktop TopBar reads 「首页 › 活跃统计」 (`AppShell`'s `parent`), the phone
header has a back button, and the nav keeps Home marked.

`mx-auto w-full max-w-[1200px] space-y-4`. Four views share the page, switched by a segment
at the top of the content and named in the address (`?view=tokens|bill|prices`, the default
**Sessions** view has none), so reload, sharing and Back work. The control at the right of the
TopBar follows the view: the range for Sessions and Tokens, the month for Bill, nothing for
Prices. Below `md` the view segment and that control are the first two rows of the content,
with 44px hit areas.

**Tokens, Bill and Prices** are the shared package's `TokenUsageView`, `BillView` and
`PriceView`, always for the whole account (with the Devices ranking); the console only
supplies the data ports (`lib/usagePorts.ts`). Only the open view reads, once a minute while
the page is visible, and again on the account-channel signal (`usage_updated` for usage and
bill; sync version for bill and prices). With activity statistics off, Tokens and Bill say so
and link to the privacy tab; Prices works either way. With no registered device, Tokens and
Bill show the "register a device first" bar above the view. An unpriced row in the bill opens
Prices with that row expanded.

The rest of this section is the **Sessions** view, driven by
`GET /v1/stats/overview?range=7d|30d|all`.

- **TopBar**: a three-way range segment — Last 7 days / Last 30 days / All time,
  `role="group"` labelled `overview.stats.range.label`. **The range only governs the summary
  and the three distribution cards; the heatmap is always one year.** Below `md` it leaves
  the bar (at 390px the bar cannot hold it next to the title, the account and `AppControls`)
  and renders in the content, under the view segment.
- **Four stat tiles** through the shared `Metric`, `grid grid-cols-2 gap-3 md:grid-cols-4`:
  Conversations (range count, account total as the sub), Current streak, Active days
  (`active_days / window_days`), Devices online. All four have a real source, so none of
  them renders `—` — except streak and active days on an account with no history at all,
  where a `0` streak would be a claim rather than a fact.
- **Full-width activity heatmap**, the shared package's `Heatmap` and `HeatmapLegend`: 13px
  cells on a 3px gap (20px on touch), weeks as columns with row 0 = Sunday, month labels, and
  a Less→More legend. The column count follows the measured width of the card's left column
  (`useHeatmapWeeks`). The card header carries the covered months (or "Last N weeks" when a
  whole year does not fit) and, when `scope` is `full`, a **"Stats settings →"** link to
  `/settings?section=privacy`. Under `saved` that link is dropped: the page-level notice above
  already links to the same place. Two side highlights (busiest day, average per active day)
  render only when the response carries them, **with their unit** — a bare `11` next to
  "Busiest day" reads like an index. The card carries no explanatory notes; the one exception
  names the server's timezone, and only when its clock differs from the reader's.
  - **A cell counts the conversations *started* that day**, not the ones active that day
    (`docs/architecture.md`'s activity-statistics section owns why). A week-long
    conversation lights only its first cell.
  - **Days after `heatmap.to` are not drawn.** The cell keeps its slot so the last column
    does not collapse, but gets no colour: painting a future day `heat-0` says "you did
    nothing that day" about a day that has not happened.
  - **`heat-0` means "nothing started that day", not "no data".** Which is why the skeleton is
    the same grid: before the fetch resolves the grid is already there in `heat-0`, so an
    845px block does not appear out of nowhere and shove the page down.
  - **Phones never scroll horizontally.** They get as many weeks as fit, and tapping a cell shows that
    day on a fixed line under the grid, beside the legend (desktop uses a hover tooltip).
- **`scope`** has two values and both carry real data. `full` = activity reporting is on.
  `saved` = it is off, and the numbers cover only conversations saved to the account; a
  single `bg-primary-soft` notice at the top of the page says so once (not per card) and
  links to the privacy tab. **The heatmap still draws** — the saved slice is real, just
  sparser — it is never downgraded to an empty state.
- **Bottom row**, `flex flex-col gap-4 lg:flex-row`. Left, the **Agent usage** ranking
  (name, department chip, the machine it currently lands on, count, bar). The per-tier
  reordering is *not* here — it lives on the Org page (`OrgMemberExecution`); the
  overview keeps only "where does it currently land", and only when that tier is really
  available. Right, `w-full shrink-0 lg:w-[300px]`: **Backends & models** (stacked share
  bar + legend + top models) and **Projects**.
  - Two empties are two different facts and must not merge: an empty `backend_type` is
    **Not reported**; an empty `provider_key` *and* `model_key` is **Follows the agent
    binding**, a real configuration. An empty `project_sync_id` is **No project**.
  - A distribution with no rows renders the shared `EmptyState`, never sample numbers.
- **Three unstable states** (board `l2U9p`): loading paints the tile skeletons and the
  empty grid; a failed fetch replaces the whole stats area with an alert (carrying a real
  Retry) plus a warn `EmptyState` that states what is *not* affected and links to `/chat`
  — it never falls back to a summary of zeros; a brand-new account (0 devices, 0
  conversations) gets a "register a device first" guide bar and the all-grey grid with the
  line that says the grey is absence of activity, not breakage.
- The stat grid goes 2-up on mobile and 4-up on desktop; the bottom row stacks on
  mobile — no horizontal overflow (`overview.test.tsx`).
- Agent names, departments and landing targets come from `/v1/workspace/agents`; project
  names from `/v1/workspace/projects`. Neither blocks the page. Account-channel signals are
  subscribed one class each: device presence → devices, sync version → agents + projects,
  mirror changed → the stats fetch.

### Devices (boards `Q6qgs4` / `Ukz7i` desktop, `HUELX` mobile)

`mx-auto flex w-full max-w-[1200px] flex-col gap-5` — one device list, **no right-hand
column and no persistent "撤销这台设备" explainer card**.

- **Device rows**, `flex min-w-0 flex-1 flex-col gap-2.5`. Each `Card` forced to
  `gap-0 rounded-lg bg-field-fill py-4` — the shared fill, no edge. The desktop
  title row (`px-5`): status dot + device icon (`deviceKind.ts`'s `DEVICE_KIND_ICONS`,
  decorative and `aria-hidden`) + name at `text-[15px] font-semibold` + mono kind chip
  (`rounded-md bg-button-fill px-1.5 py-0.5 font-mono text-[10px]` — one fill above the row,
  so it does not vanish into it) + shared `StatusMark` (online / offline / revoked) +
  an expand chevron (absent on `web` rows — a browser holds no projects or agents) + a
  shared-package `DropdownMenu`. The sub-row (`px-5 pt-1.5`) holds the `font-mono text-xs` meta
  (`platform · version · last active`) and the `cardSummary` line
  ("{{projects}} projects · {{m}} conversations running") **only when both numbers are
  actually known** — the project count from the detail endpoint and the running count from
  the relay — and is otherwise omitted, not zeroed.
- **Expand (agentred).** Expanding an online `agentred` card mounts a relay session query
  and shows three labelled sections (`font-mono text-[10px]` labels, `gap-1.5` chips):
  **Agents that can run here** (with mono rank), **Projects** (configured →
  `bg-button-fill text-muted-foreground`, unconfigured → `bg-status-waiting-bg
  text-status-waiting` — path **content** is never shown, only whether it is configured,
  per the privacy boundary), and **Conversations** (relay counts plus a "View this
  machine's conversations" drill-down; an offline machine shows a destructive "Offline —
  conversations are unavailable" line instead). A desktop row lists every account project
  (configured or not) and has no agents section. Expanding a failed row retries on the next
  open rather than caching the error.
- **Revoke.** Each **active** device (`status === ACTIVE`) gets one `DropdownMenu` item,
  "Revoke", which opens a confirm `Dialog` before calling `POST /v1/oauth/token/revoke`.
  Failure keeps the dialog context open and shows the real error; success closes it and
  refreshes the device list. Revoked devices render no revoke action. The row menu is the
  *only* revoke entry; the short danger consequence copy lives in the dialog, where it
  supports the decision.
- **No fake capabilities.** No accept-work toggle, no concurrency load bar, no server-side
  device path — elements with no real backend are not rendered, not even as disabled
  controls (`devices.test.tsx`, `device-expand.test.tsx`).
- **Mobile (`HUELX`).** The mobile row starts with the icon box (`size-9 rounded-md
  bg-button-fill`), then name / kind chip / `StatusMark` / mono meta, expand and row menu — a
  different information order and density, not a squeezed desktop row. Status dot and name
  stay on one line (no `flex-wrap`); the name truncates to one line when collapsed, and wraps
  fully when expanded (`min-w-0 break-words`, so names without spaces wrap too). The expanded card shows "N projects · M conversations running" with
  the same copy and the same only-when-data-complete rule as desktop. Revoke still goes
  through the row menu + confirm dialog.
- TopBar: nothing of its own. The total is the SideNav's Devices meta, and "is a machine
  online" is what every row on this page already answers.

### Chat (desktop `X9Mjl` / `uqEha`, mobile `IC5sH` / `C87ty` / `j571mC` / `eh9zO`)

The desktop form fills the shell's work area (`AppShell` gets `flush ownHeader` and an
`index`, so there is no padding to cancel, no negative margin, and no shell TopBar — see
[The shell](#the-shell)).

- **Left — the session-list column**, the shared `ResizableSidebar` handed to the shell as
  `index`. It paints no background of its own: it sits on the chrome, to the left of the
  sheet. 320px is its starting width, draggable between 220 and 640 and remembered per
  machine. Its header is a 56px band (`h-14 shrink-0`, the same height as the detail
  header) with no line under it — whitespace separates it from the list: a **real search
  input** plus a 30px "new conversation" button (`chat.startNew`) that puts the **right
  pane** back on the new-conversation page. The list scrolls below it, and it never grows a row for a
  conversation that has not been started — a draft is not a session.
- **The search box** is the shared `SearchInput`, labelled `chat.searchSessions` ("Search
  conversations"), a fill with no edge like every field. The copy promises only
  conversations because search is title-only and server-side.
- **Right — the detail pane**, in the sheet, `flex min-w-0 flex-1 flex-col`, embedding the real
  `SessionDetailView` (`form="embedded"`) — the same implementation the mobile full-screen
  detail uses, so status, transcript, approval and composer behaviour are shared, never a
  static placeholder. Which conversation is open is the address, `/chat/:conversationId`
  (plus `?device=` for one not saved to the account).
- **Nothing selected = the new-conversation page** (`newconv/DraftSession.tsx`, no dialog):
  a centred title and the composer, with Agent, project, device and model changed inside it
  without touching the text. Below it `pages/chat/IdleAttention.tsx` shows the waiting cards,
  or up to three new results when nothing is waiting, and folds once you type. Group "+"
  buttons preselect their Agent or project. Sending turns the top band into the detail's
  `SessionHeaderBand`, titled `deriveTitle(message)` — the value dispatch puts on the wire —
  so the landed detail does not move or retitle. The page paints no background of its own.
  `new-conversation-page.test.tsx` pins it.
- TopBar: nothing of its own. The machine axis finds conversations on your devices **on this
  page**; its online group headers carry a 「在这台机器上找」 affordance.
- **Mobile** keeps the list → detail flow, never the two-pane layout. The index page owns its top band (`ownHeader`): scope name ⌄ with a
  one-line status subtitle · ⌕ · ✎ (new chat — there is no FAB). Under it the filter chips
  (All / Needs you / Running / Unread, counts only when > 0) and the list grouped by
  `phaseSections` (Needs you → Running → Today → Earlier) in `SessionRow variant="phone"` rows;
  the scope title raises the `ScopeList` sheet (project / Agent / machine). ✎ opens the
  full-screen `DraftSession` as its own history entry, laid out like the detail page; back
  returns to where it was opened from.

  Viewing a saved conversation opens `/chat/:conversationId` as a full-screen detail page
  (`AppShell immersive`, no TopBar, safe-area insets in `main`). The new-chat
  draft also renders immersive when accessed on mobile. The phone session header is one row
  — back · 1-line title · 工具 · ⋯ — with a subtitle 「● status · Agent · machine」; there is no stop
  button in it (stop, approvals and the read-only strip for an offline or removed device live in the bottom dock), and
  ⋯ opens the 「对话信息」 `DialogShell` (project, runs on, model, last active; copy id,
  delete). Loading / not-found / error states keep a back link through the header.

### The detail's three bands

`SessionDetailView` renders **header / transcript / composer**, and only the middle one
scrolls. Both forms use it, so the route page gets the same treatment.

One scroll region holding all three puts the composer below the fold on any real transcript
(measured on 1440×900: a 2145px page, the composer 1245px down, the transcript growing
underneath it). Banded, the document is exactly viewport height, the middle band scrolls
internally and the composer stays put (with a 3230px transcript: composer fixed at top 830 /
bottom 888).

- **Header** — the shared package's `SessionHeaderBand`, the same 56px shell the desktop
  app's `chat-panel-header` uses for all four of its states (open session / nothing said yet
  / loading / failed to load). Height is fixed (`h-14`), the title is one line (full text in
  its `title`) and the whole block is centred in it, so title length and whether the first
  message has been sent never move the transcript underneath. The header area paints its own
  layer, `bg-sheet-header`, across its full width (including the page form's back row), so it
  reads apart from the transcript without a line. There is no 32px identity block — that
  anatomy (avatar + bold line + mono line) is every message's, and made the header read as
  the first message. The band holds the title, a mono meta line, and a right-hand group;
  hosts compute what goes in each. Here the meta line is
  `Agent · project · relative time · machine online/offline`, with separators **between**
  parts that actually exist — a session with neither status nor activity time must not
  leave a stray leading `·`. When the carrying device was removed from the account the
  machine part shows the device's last name (or the first 12 fingerprint characters, full
  fingerprint in `title`) and the neutral word `Removed` instead of online/offline; the
  transcript still reads, the shared `MachineRemovedBanner` offers "Start a new conversation"
  (mobile included), and the composer is the read-only strip — never offline wording. The agent part starts with a 14px `AgentAvatar` (`xs`)
  carrying the status dot as a corner badge, none when idle (the shared package's
  `SessionHeaderAgentMark`, used by the detail, the draft and the desktop header); when the agent can't be resolved the part keeps a plain
  status dot and falls back to the visible status text. A **Stop** button appears only while the turn is actually
  running, and sends the real `runtime.abort`. The project segment is shown when the name
  resolves (`projectSyncId` on the wire, `project_sync_id` on the account mirror row) and
  omitted when it doesn't — never guessed.
- **Transcript** (`min-h-0 flex-1 overflow-y-auto`), `max-w-measure` centred. Its top 18px
  fades in (`transcript-fade-top`), so text scrolling under the header is not cut in half. On mobile,
  opening a file from transcript content renders a full-screen preview layer (fixed `inset-0`)
  with a back link and file header (name, directory, machine meta), the preview panel, and an
  `aria-modal` dialog role. Opening a file pushes one same-URL history entry with a marker in
  `location.state`. The back button and system `popstate` both close only the layer and keep
  the conversation tabs; closing the last tab pops that entry. A stale marker with no tabs
  counts as closed. Desktop puts the preview in a right column inside the conversation's sheet and adds no
  history entries: 420px, at most 60% of that sheet, always leaving the conversation 280px;
  when the sheet is under 560px (tool windows dragged wide) the preview covers the
  conversation until its tab is closed.
  A message you just sent is in the transcript at once, before `runtime.run` answers: its
  row is drawn by `PendingSendBubble state="sending"` (through `Transcript`'s
  `sendingRow`), the typing dots follow it and the header turns Running; Stop is offered
only once `runtime.run` answers, since before that there is no turn to stop. The machine's
  `user_message` echo takes the same row, so the message keeps its place and is never shown twice; a
  failed send turns it into the failure bubble and withdraws the dots and Running. That
  bubble and the queued one use the real user message's alignment: the end side on a
  phone, the start side on desktop.
- **Composer** (`SessionComposerBand`, `shrink-0 px-5 pt-2 pb-3`) — no top border and no
  background of its own: it shares the sheet with the transcript, and a short fade from
  `sheet` above it says "there is more below" when the transcript is not scrolled to the
  end. See below. Approvals are **not** repeated
  here: the transcript already renders the card, and `interactiveRequestIds` dedupes the two
  sources.

### The conversation's right sidebar

Where there is room the conversation is wrapped in the shared tool window skeleton
(`ToolWindowLayout`): the icon strip on the chrome at the far right, windows docked on the
right or at the bottom, floating, or maximised. The skeleton, menus and window contents
belong to the shared package; `components/session/toolwindows/` holds only what is the
console's:

- **`index.tsx` — `useConsoleToolWindows(session)`** is the one list of windows, used by the
  strip and by the header's 「工具」 picker. A window is one file exporting `useXxxWindow(session)`,
  registered there. Outline, review and session info read only saved conversation content,
  so they work with the device offline. A window whose data is
  not wired is not listed — no placeholder.
- **`session.ts` — `ConsoleToolWindowSession`** is everything `SessionDetailView` hands over.
  Window contents take props, not context: kept-alive content renders in a layer above the
  routes and cannot see the page's context.
- **`summary-query.ts` — `refreshCwd()`**: the session's directory can change on the desktop
  without a notification, so a window asks for it right before it reads. Concurrent and
  back-to-back asks share one request, including the ones the page makes on open, reconnect
  and turn end; when answers arrive out of order the latest question wins. An empty answer
  means the directory is gone — never fall back to the old one. Changes and Directory get all
  of this from `useSessionWorkspacePort` (`workspace.ts`). Terminal asks when a tab is opened:
  the tab stays in that directory, and without one no tab opens. Web preview uses no directory.
- **`app-panels.tsx` — `useAppPanels(session)`** adds the apps the user put beside the
  conversation, one window each, plus the 「添加应用」 button and picker. Which apps, their
  place and their device are kept in this browser per account and project; conversations
  without a project share one set. `lib/appPanelsPort.ts` is the host port. A program app is
  embedded only when `/v1/auth/me` says port forwarding is on and same-site with the page
  address, because the browser drops the forward cookie in a cross-site frame; otherwise the
  panel opens it in a new tab, or, with forwarding off, sends an administrator to the network
  settings. Web apps come from the account and need no device. The forwarded address is as
  good as a session: never log it, store it or put it in another DOM attribute.
  The apps page (`/apps/:appId`) follows the same rule and shares the frame port
  (`createConsoleAppFramePort`): embedded in its View tab when it can be, else opened in a new tab.
- **`layout.ts`** stores the layout in this browser (`agentre.console.toolWindowLayout`), one
  for all conversations; the right side is remembered separately for conversations without a
  project. Default order, slots and the windows open on the first visit match the desktop app:
  Changes above Directory for a conversation with a project, nothing for one without.
  A saved window that is not in the list keeps its record without being shown.
- **Shortcuts** are bound only where browsers do not claim the keys: with focus in a window,
  `Esc` returns to the composer and `⇧⌘'` / `Ctrl+Shift+'` maximises. The rest of the desktop
  set is not bound (`ConsoleToolWindowLayout.tsx` lists which browser feature owns each).
- **`KeepAliveProvider` sits above the routes** in `App.tsx`: switching conversations blanks
  the detail before the next one mounts, and leaving `/chat` unmounts the page, so anywhere
  lower would drop embedded pages. `AccountContent` removes kept content the moment the
  account signs out or changes.

Session info shows what is known and omits the rest: the pinned engine profile, carried
memory and working location are never sent to the browser; turn count and total usage appear
only once the whole history is loaded.

**Docked or full screen is decided by the conversation area, not the viewport**
(`toolwindows/surface.ts`). Below 618px — 360 for a readable conversation, 220 for the
narrowest right window, 38 for the strip — and always on a phone, the strip and docked windows
give way to 「工具」 in the header, with a dot when a window needs attention. It opens the shared
`ToolWindowSheet`; picking a window fills the screen with the shared `ToolWindowScreen`, whose
header can switch to another one. Nothing opens by itself in this form. Crossing the boundary
keeps the conversation mounted: docked windows keep their record and return when there is room,
a maximised one becomes the full-screen one, and a full-screen one docks.

- The picker and the window are one `useBackDismiss` layer each, so the back key closes the
  picker, then the window, then leaves the conversation. Open state lives in memory only;
  `useDropOrphanLayers` removes the entry a refresh or the forward key lands on.
- An action that needs the conversation (jump to a message, open a file) closes the window
  first — `useReturningSession` in `index.tsx`, so a window does not handle it.
- A window whose id starts with `app:` is listed in the picker's 「应用」 group.

### The composer

The shared package's `AIChatInput` (TipTap) — the same component the desktop app uses — in a
`rounded-lg` shell with a single-line footer: shortcut hint, spring, context meter,
send.

`SessionComposer` has **two** hosts: `SessionDetailView` and `DraftSession`. The first
message of a conversation and every message after it are the same act, so they get the same
box — mentions, slash menu, shortcut hint and the send button's enable rule are one
implementation, not two that drift. The draft host differs in three props only: `backendType`
comes from the chosen dispatch tier rather than a live session, there is no context meter to
draw (no window has been reported yet), and it passes `handleRef` so the quick-start chips can
`insertText` into the editor — rich-text content lives in the editor, not in React state, so
appending to a string outside it would not reach.

**The placeholder is not written here.** `AIChatInput` derives it from what this render
actually wired up — omit the `placeholder` prop and you get a string that is true by
construction. The derivation lives in the
package (`chat-input/placeholder.ts`) with its copy in the `agentreUi` namespace. Here the
inputs resolve to: `@` yes (agent mentions), `/` yes (`chat-input/slash/registry.ts`,
the package's `useSlashCommands`), `$` no
(listing skills is a Wails binding), `!` no (the wire has no PTY method).

`!` needs care twice over. With no `onCommandSubmit`, the package **clears** any line
starting with `!` without sending or saying anything — so "!!! this matters" vanishes; the
handler is wired purely to say so and put the text back. But wiring it would otherwise read
as "`!` works", so the composer also passes `localCommandsEnabled={false}` — the one bit of
this the package cannot infer.

The footer's **context meter** reads `context_window_updated` / `usage` off the relay stream
(`reduceSessionState`) — data that was already arriving and had nowhere to land. Window `<= 0`
means "not detected yet", so the meter is hidden rather than drawn against an invented
denominator; `>= 90%` turns `bg-status-error`.

**Mobile footer row.** On mobile (360/390px), the footer's `flex` container holds send,
permission controls and model chip on a single line without overflow. Send and permission
controls carry `shrink-0` and do not participate in width shrinkage. The model chip carries
`min-w-0` to allow shrinking and truncation via `truncate`; the leading-controls wrapper also
carries `shrink-[999]`, so the width deficit lands on the chip first instead of being shared
proportionally with the context meter. The reasoning/effort control uses `@max-[620px]` to
hide its label below a narrow width, keeping only the icon and staying clickable. The context
meter (when present) is the shared package's `min-w-0` yielder: it gives way only after the
chip has nothing left to give, and stays inside the box.

The composer is loaded with a plain dynamic `import()`, **not** `React.lazy` + `Suspense`:
TipTap costs 252 kB gzip that four other pages never touch, but Suspense's reveal path
(`reappearLayoutEffects`) re-runs the subtree's effects against a destroyed editor and takes
the whole React tree down — which StrictMode guarantees you hit in `make dev`.

### Session list UX (`p5Orc`)

`SessionIndex` (`components/session/SessionIndex.tsx`) is the list on both forms, and
`useSessionIndex` (`pages/chat/useSessionIndex.ts`) owns its data. The row, the group headers,
the axis picker and the grouping itself come from the shared package (`SessionRow`,
`RowLeadingSlot`, `RowSecondaryLine`, `AxisPicker`, `buildAxisGroups`), so the console and the
desktop app group and draw a conversation the same way.

- **Axis picker.** Four axes — project / agent / time / machine — from `INDEX_AXES`, the one
  list both the picker and the `?axis=` URL parameter check against. The desktop app offers
  three; which axes a host offers is the host's call. The machine axis lists **every**
  machine as a group, offline ones and ones with no conversation yet included: a machine
  missing from the index reads as "nothing on it". The project axis lists every project for a
  harder reason — its header is the only place to configure a project's paths, and a project
  without paths can never grow a row.
- **Filter chips.** `all / running / unread`, `h-6 rounded-md px-2 text-[11.5px]
  font-medium`, active = `bg-primary-soft text-primary-text`, `aria-pressed`; the same on all
  four axes. They narrow **rows**, and a group left with no rows disappears. `unread` is a
  **real read state**, not a rename of "waiting": `last_message_at > last_read_at`, the same
  predicate the desktop app's attention-store uses, backed by `agent_sessions.last_read_at`
  and written by `POST /v1/agent-sessions/read` when you open a conversation **and again at
  every turn boundary while it stays open** — a single stamp taken at open is overtaken by the
  very turn you are watching finish, and the row you are reading goes unread in front of you.
  A conversation you have read but which is parked waiting for input is not unread: it counts
  on Home, not on this chip. The chip shows an amber count
  (`bg-status-waiting text-status-waiting-foreground`) when unread > 0, whichever chip is
  selected. The only place the predicate runs client-side is the machine axis (that list
  comes live off the device and never passed through the server), and there it carries one
  extra clause: a conversation not yet saved into the account cannot be unread — it is not in
  your account at all.
- **Row.** The shared `SessionRow`: a status dot projected from the attention reason
  (`reasonToDisplayStatus` — an idle conversation with something unread draws as waiting, as
  on the desktop), the title, and the relative last-active time in the trailing slot, only
  when the daemon reported one. `RowSecondaryLine` picks the second line's fields by axis. On
  mobile the row end also carries a localized status label (`rowStatusLabel`), because the
  shared dot's accessible name is an English status code; the 320px desktop column leaves it
  to the dot.
- **Save and delete.** A conversation not yet in the account — the machine axis lists those
  live off the device — carries a text **Save** button (`POST /v1/saved-sessions`). A saved
  row gets a right-click menu with a single destructive **Delete**
  (`POST /v1/saved-sessions/delete`), confirmed by the host, whose copy depends on whether the
  executing machine is online. **Rename and "open in new tab" are deliberately absent**: the
  shared `SessionRow`'s own menu carries them, and this host can do neither.
- **Keyboard navigation.** `ArrowUp`/`ArrowDown` move **real focus** across the row links —
  the browser scrolls a long list and a screen reader announces the row — starting from the
  selected row and not wrapping; `Enter` opens the focused row. Keys that bubble up from the
  chips, the pickers or a row's Save button are left to those controls.
- **Search.** The search above the list (see Chat above) is server-side and matches titles
  only.

### Org

`/org` displays agents and departments. Desktop shows two columns side by side: the index list
is the shell's `index` column on the chrome, the detail pane sits in the sheet. Mobile replaces
this with one column at a time (index → detail → back).

- **Mobile layout.** The detail column carries `min-h-0` (at every width — its parent is a
  `flex-col` on desktop too, now that the index lives in the shell), so its own
  `overflow-y-auto` scrolls instead of the document. The agent detail's scroll region is also
  `relative`, so an absolutely positioned descendant is contained by it — an `sr-only`
  `role="status"` announcer is `position: absolute`, and without a positioned ancestor inside
  the region it is placed against the root, stretches the document, and a swipe past the
  region's end scrolls the page. A write-failure banner (same
  copy as the index footer) renders once, in whichever pane is visible — under the detail header
  on mobile, at the index footer otherwise.
- **Mobile toolbar (`+`).** The desktop toolbar "+" button opens a `CreateAgentDialog` directly.
  On mobile, it opens a two-item menu (New agent / New top-level department), with the latter
  opening the same parentless `CreateDepartmentDialog` as the desktop empty-detail
  "New department" button.
  Desktop "+" stays a single direct action.

### Settings

`/settings` is the last desktop SideNav destination and is also linked from `UserMenu`;
on a phone it is on 「更多」 unless put on the bottom menu. The page has three sections —
**LLM providers**, **Engine profiles** and **Privacy**. The first two are the shared
`@agentre-hub/agentre-ui` engine panels (`LlmProvidersPanel`, `EngineProfilesPanel`); this host
supplies only the account shell, section navigation, sync notice and `EngineSettingsPorts`
adapter. The phone's section list adds **Appearance** and **Language** as full-screen
sections. The section lives in the address at both widths, and the value is the section id
itself — `?section=privacy` opens Privacy (what the two overview links point at) and
`?section=engine-profiles` opens Engine profiles; switching sections pushes it, so reload
and back land on the same section. `?tab=` is the older spelling: still read, never written.
An unknown value opens the default section.

- Provider and engine-profile CRUD use `/v1/engine/providers` and `/v1/engine/profiles`.
  A provider's browser view model carries only `masked_tail` for its key — never the
  plaintext — and an update drops `api_key` when it still equals that mask. CLI paths are
  not part of an engine profile: they are per-`(runtime, device)` overrides read from
  `/v1/engine/device-cli-paths`.
- Provider test, model discovery and the CLI model list select an online `agentred` from
  `/v1/devices`, then call `engine.test`, `engine.discover` or `cliModelsList` through the
  existing browser relay client (an engine profile's test asks the first device that can run
  it). No server outbound probe exists. With no online `agentred`, the action fails with a
  visible translated reason; saving account objects remains available.
- With no registered execution device, an honest alert says configuration remains in the
  account and will sync after registration; the panel never gains an action it cannot run.

#### Privacy (board `I5Gb5y`)

`components/settings/ActivityStatsPanel.tsx`, read and written through
`GET`/`PUT /v1/stats/settings`. It is fetched **only when the tab is opened** — the other
two sections must not pay a request for a page they do not show.

- **"View activity stats"**, on or off, goes to `/home/stats`: with no device Home shows no
  statistics, so this is where existing ones stay reachable.
- **Activity stats**: a `Switch`, the one-line explanation of what is reported daily, the
  current state, and the per-machine reporting progress. Everything the response omits is
  simply not drawn — no per-machine list means no section, not a row of "unknown".
- **The switch state always comes from the server's reply**, never an optimistic flip. The
  other half of turning it off is deleting the daily counts already stored; flipping the
  control and then failing the write tells the user their data is gone when it is not.
- **Both directions confirm**, for different reasons. Turning it *on* opens a `DialogShell`
  carrying the reported / never-reported comparison and the backfill checkbox, because the
  `PUT`'s `backfill` flag is a decision the user has to have seen. Turning it *off* — from
  the switch or from the danger zone, the same dialog either way — is a `danger` shell with
  a destructive submit, because it is irreversible. The danger zone is absent when the
  feature is already off: there is nothing left to turn off.
- **Saved conversations** is an explanation block, not a switch: only conversations the
  user explicitly saved live in the account, and unsaving happens per conversation on the
  Chat page. The count renders only when the response carries it.

### Account

`/account` displays session information and account settings. The page holds passkey and login
session cards that render account session details.

- **Mobile narrow-screen layout.** Email label and value render in two columns with the value
  wrapping; login time, last activity and IP each render on separate lines without truncation.
  Passkey created and last-used timestamp lines wrap across lines rather than truncating.

### Decisions

The status and copy rules shared with the desktop (no explanatory banners, no machine text, what a
setup guide contains) are in the desktop repository's `docs/design.md`, section 9.

| Decision | What the code does | Why |
| --- | --- | --- |
| Formal UI vs design commentary | Only elements that serve a real task with real data and real actions enter the product; notes/callouts/rule lines/explainer cards are deleted from the contract | The boards mix product and review commentary; only the four-part test above separates them |
| Shared console primitives | The repeated shapes (nav item, nav badge, status pill, metric, empty state, inline empty) are one implementation in `components/console/`; pages compose, never re-measure | A single contract stops per-page drift and lets pages be built in parallel |
| One index on both forms | Desktop and mobile render the same `SessionIndex` — same axes, same groups, same shared row; mobile only adds a localized status label at the row end | The shared dot's accessible name is an English status code, so a phone row needs one visible localized status; on the 320px desktop column the dot carries it and a second badge only narrows the row |
| Mobile navigation is a floating bottom menu the user edits | Home and 「更多」 are fixed, up to three destinations between them are chosen per browser | A drawer made every page change two taps; the floating bar carries the waiting number and the user decides how much of it there is |
| Honest empty states | `—` in tiles and data-less cards, and the shared `EmptyState` in data-less sections; a missing source renders the real layout, never a fabricated number | A made-up number reads as a product promise that has to be un-made later |
| The overview is stats-first | `GET /v1/stats/overview` backs all four tiles, the heatmap and the three distributions; waiting actions live on Home and the three data-less cards are gone | Two of four tiles rendered `—` and half the page said "no data"; the endpoint made the honest layout possible, and a page whose job is to say "here is what happened" should not be mostly absence |
| A failed stats fetch is not a summary of zeros | The whole stats area is replaced by an alert with a real Retry plus a warn `EmptyState` naming what is unaffected | Zeros are a claim the user cannot falsify; "could not load" is one they can act on |
| The heatmap skeleton is the heatmap | Before data arrives the same grid is already painted in `heat-0` | An 845px block that appears at fetch time shoves the whole page down once per visit |
| Never fake a backend | Only actions with a real endpoint exist: revoke on devices, allow/deny/reply in the session detail, save/delete on the list — **no rename, no delete, no fake success, no disabled-looking future controls**. No audit route, nav item, or dead "go to audit" link | A button that claims success it cannot deliver is worse than no button |
| Revoke lives in the row menu | Revoke is a shared-package `DropdownMenu` item → confirm `Dialog` → real `POST /v1/oauth/token/revoke`, with failure keeping the dialog and success refreshing the list; no persistent explainer card | A dangerous action must be discoverable without dominating the page |
| Desktop chat embeds the real detail | The right pane renders `SessionDetailView` (`form="embedded"`), the same implementation the mobile full-screen detail at `/chat/:conversationId` uses; unselected is the new-conversation page | A static placeholder would drift from the real page; one implementation keeps relay/approval/composer behaviour shared |
| Search is honest | Chat's list search really filters rows, server-side and by title only, and its copy says exactly that | A search affordance that promises more than it matches is a fake control either way |
| Unread is a real column, not a relabel | `last_read_at` on the mirror row; opening a conversation writes it, and so does every turn that lands while it is open; the chip filters on `last_message_at > last_read_at` | "Unread" over a waiting-for-input predicate would be a relabel; a real read state makes the name true, and it matches what the desktop app already means by "unread" |
| The composer is pinned, not appended | `SessionDetailView` bands header / transcript / composer; only the middle scrolls, and `AppShell` stops the page scrolling at all | Measured: 2145px page against a 900px viewport put the input 1245px below the fold, and the transcript kept growing under it |
| The placeholder states capabilities, not a backend | `AIChatInput` derives it from what this render wired up; the host passes no `placeholder` | A `backendType` table promises `@ / !` to hosts that wired neither — the desktop app had a call site hand-writing a replacement string for exactly that reason |
| The frame is one surface, not three | Nav, TopBar and the admin console's phone drawer are all `bg-chrome`; the work area is `sheet` | A nav `--sidebar` plus a `bg-card` bar would be two surfaces that have to be told apart with lines |
| Shell data is best-effort | Badge, Meta and Account render only when their source resolves | The shell must not block the page on a number it cannot get |

## Theming

Three pieces, and they only work as a set:

1. `globals.css` defines `.dark { ... }`.
2. `globals.css` declares **`@custom-variant dark (&:is(.dark *))`**.
3. `@agentre-hub/agentre-ui`'s `ThemeProvider` toggles the `dark` class on `<html>`.

Miss the second and Tailwind's `dark:` variant falls back to the `prefers-color-scheme`
media query and stops following the class, so the whole `.dark` block becomes dead code —
silently, since light mode still looks fine.

`ThemeProvider` wraps the app in `main.tsx`. `useTheme()` gives `{ theme, resolved, setTheme }`,
where `theme` is the user's choice (`'light' | 'dark' | 'system'`) and `resolved` is what is
actually showing. The choice persists to `localStorage` under `agentre.theme`, and `'system'`
follows `prefers-color-scheme` live.

```tsx
import { useTheme } from '@agentre-hub/agentre-ui';

const { theme, resolved, setTheme } = useTheme();
```

Verify both modes by hand: no automated test covers theme persistence in a real browser,
and none could tell you the result looks right.

## Responsive

Both form factors are supported, so build mobile-first and add `sm:`/`md:` upward.

- **The shell already gives you full height and horizontal padding.** `AppShell`'s root
  is `h-screen` and `main` scrolls inside it (see [The shell](#the-shell)); `AuthLayout`
  and `RequireAuth`'s loading state carry their own `min-h-screen` because they render
  without the shell. Do not add a `min-h-screen` inside main: main is already the viewport
  minus the bars, so such a child only gives every page a scrollbar worth the TopBar.
- **The console's mobile form is a different tree, not a squeezed desktop.** Below `md` the
  SideNav is replaced by the floating bottom menu; device and chat
  rows regroup (devices by their own mobile row shape, chat by status); Overview's stat
  grid goes 2-up and its two-column row stacks.
  Each page reorders without horizontal overflow (`overview.test.tsx`).
- Dialogs need `w-[calc(100%-2rem)]` alongside `max-w-*`, or they touch both edges — see
  the package's `dialog.tsx`.
- A row of actions stacks on mobile: `flex flex-col gap-3 sm:flex-row-reverse`
  (`DeviceApproval.tsx`). The DOM order puts the primary action first, so keyboard and
  screen-reader users reach it first; `row-reverse` puts it back on the right on desktop.
- Controls must stay reachable — see `AppControls`, which uses icon-sized buttons rather
  than labelled ones so it fits a narrow viewport.

The e2e suite runs **every spec against `desktop-chromium` and `mobile-chromium`**, and
one spec asserts no horizontal overflow on `/login`, `/home/stats`, `/device` and `/account` —
under the mobile project, that is the assertion that catches a card sitting edge-to-edge
or a flex row that refuses to shrink. A desktop-only pass tells you nothing about mobile,
and a jsdom unit test tells you nothing at all here: it computes no layout.

### Touch tier and toasts on the phone

`App` wraps the whole console in the package's `TouchProvider touch={isMobile}` (the same
≤767px query that picks the phone shell), so the touch tier is on for the phone form and
absent at desktop width. It turns on 44px / 15px menu rows, the pressed (darker) state on
`Button` and focus returning to the trigger when a dialog closes. The long-press menu on a
phone session row is the package's `ContextMenuContent`, so its rows follow the tier. Under
touch the package's `SessionRow` anchors that menu to its own row: below it, right-aligned,
flipped above when there is no room (observable as `data-anchor-side` on the menu), and the
pressed row stays fully visible. The menu is a layer for the system back key: `PhoneChatIndex`
tracks the open row through `onMenuOpenChange` / `menuOpen` and `useBackDismiss`, so back with
a menu open closes only the menu and stays on the page, and picking an item (the menu closes
before its action runs) leaves no stray history entry. Desktop never passes these props and
the menu keeps opening at the pointer. The phone index's load-failure Retry is 44px tall. Copy
toasts do not pick their own position; the host's `Toaster` does: `top-center` on the
phone (a bottom toast would cover the composer for 5–7 seconds), `bottom-right` on desktop.
On the phone the `Toaster` also carries a `clip-path` that keeps toasts out of the top 8px while
they slide in and out: an iOS home-screen app colours its status bar from the point 4px below the
page's top edge and never re-samples it for the full-screen shell, so a toast crossing that point
would leave the bar tinted.

On the phone the document itself never scrolls, so `AppShell` sets `overscroll-behavior-y: none`
on `<html>`, and the transcript scroller is `overscroll-y-contain`. Otherwise iOS hands a drag past
the end to the page, which rubber-bands while the transcript ignores further drags.

The same controlled-open pattern covers the board's package overlays (`Issues`,
`TaskFormDialog`): the filter sheet (`BoardFilterBar` `open` / `onOpenChange`), the project
scope sheet (`ProjectScopePicker`), a card's move menu (`IssueBoard` `openCardMenuId` /
`onCardMenuOpenChange`) and the task page's ⋯ menu (`TaskFormShell` `moreMenuOpen` /
`onMoreMenuOpenChange`). Each is a `useBackDismiss` layer; only the phone instances pass the
props, so desktop adds no history entries. The project delete dialog renders in the package's
touch tier on the phone (`TouchProvider` already covers it): a bottom sheet with the red
destructive button on top, then Cancel, both full-width 44px.

Create timeouts do not re-read on their own. A project or label create that times out shows the
package's one-line "network timed out, may already be created" with a **Refresh** button; the
button calls the host's recheck (`createProjectCreatePorts().recheckCreate` for projects,
`useBoard().recheckLabelCreate` for labels), which re-reads the full list and looks for a
"not seen before submit, same name (and parent)" entry. Found: treated as created (the project
dialog calls `onCreated(id)` and closes; the label panel clears its input). Not found: say so and
allow resubmitting. The re-read failing is still "unknown": the timeout line and Refresh stay,
the line says the refresh failed, and pressing create again re-runs the check instead of
creating a second one. No raw English error text reaches the screen.

The "before submit" baseline must be a read that has already been answered: a read sent
alongside the POST has no ordering guarantee on the server (several replicas, separate
connections) and can include the new row, which would then read as "already there". The board
starts its unfiltered baseline read when the new-task form opens (`useBoard().prepareCreate`)
and the POST waits for it; after a "not found" recheck, that recheck's full read is the next
baseline.

### PWA and the offline shell

The console is installable. The whole surface is:

| File | What it is |
| --- | --- |
| `public/manifest.webmanifest` | `name`/`short_name` `Agentre`, `start_url`/`scope` `/`, `standalone`, `theme_color`/`background_color` equal to the light `--background` token (the same colour as `index.html`'s light `theme-color`), `any` + `maskable` 192/512 icons |
| `public/icons/*.png` | `any` icons keep the plate's transparent margin; `maskable`/apple-touch are full-bleed and opaque. Rasterization commands live in `public/icons/README.md` |
| `public/sw.js` | Classic (non-module) service worker — see below |
| `public/offline.html` | Self-contained fallback page with an `offline` and a `server` variant; no dependency on the bundle |
| `index.html` | Besides the install metadata, the boot shell (below) and a pre-paint theme script |
| `src/lib/service-worker.ts` | Registration seam; `main.tsx` calls it with `import.meta.env.PROD` and, once registered, starts `startUpdateWatch()` |
| `src/hooks/use-update-available.ts` | The page side of update detection: `startUpdateWatch()`, `useUpdateAvailable()`, `reloadPage()` |
| `src/components/UpdateAvailableBar.tsx` | 「控制台有新版本 · 重新加载」, rendered by `AppShell` |

**The manifest is static**: nothing generates it at runtime, so it ships in the embedded
`dist` like any other asset and the Go handler must send it as `application/manifest+json`
(the extension is not in Go's MIME table).

**The shell is cache-first, and a new version is announced, never forced.** Identity and lists live on the device (the account-scoped
local store), so a cached shell is enough to open the console with no network. `sw.js`
therefore:

- answers every app-route navigation (no file extension, not `/v1/`) with the one cached
  `index.html`, stored under `/`, and stores that navigation's network response back in the
  background — the next launch, or 「重新加载」, gets it. Storing a shell also precaches the
  `/assets/` files it references, so a fresh install can relaunch offline;
- without a cached shell (first install, cache cleared) goes to the network but waits at
  most **10 s**; a timeout or network error answers with `offline.html`, a **5xx** with
  its 「服务器暂时不可用」 variant (`data-reason="server"`, rewritten by the worker), never
  the proxy's bare error page. The address bar keeps the original URL, so the page returns
  there by reloading;
- answers a page's `check-update` message (sent with the page's own entry script) by
  fetching `/` with `cache: "no-store"`: if the server's entry differs from the page's it
  stores the new shell and replies `update-available`. The comparison is against the
  **running page**, not the cache — an earlier navigation may already have replaced the
  cached shell while this page is still the old build;
- keeps the content-hashed `/assets/**` cache-first, never touches API/JSON or the `/v1/`
  relay, and never calls `skipWaiting` (a new worker waits until the open pages are gone).
  Changing the caching strategy means renaming `CACHE`; `activate` drops the others.

The page asks on start and on every return to the foreground (`startUpdateWatch`). An
answer of `update-available` shows `UpdateAvailableBar` under the header — in the shell's
own header flow, or, on a phone page that draws its own 52px header, overlaid at its lower
edge next to the 「网络不稳定」 strip. It can be dismissed; the next return to the
foreground shows it again, because the page is still the old build. Nothing reloads until
the user taps 「重新加载」 (`reloadPage()`); drafts and unsent messages are restored by
their own local stores. The protocol-mismatch banner offers the same 「重新加载」 next to
its link to the device page: it shows both versions and says both sides must use the same
one, but never which side is older.

**The offline page comes back by itself.** `offline.html` shows one language (the app's
`agentre.lang`, else `navigator.language`), says 「网络恢复后会自动回来」, and probes
`GET /` (`no-store`, 10 s timeout) on the `online` event and every 15 s — `navigator.onLine`
lies on captive and lossy networks. A 2xx switches it to 「网络恢复了」 and reloads into the
original address; a 5xx switches it to the server variant. Its 「重试」 button is 44px high.

**The boot shell covers the screen until the app's first real screen is painted.**
`index.html` carries `#boot-shell`, outside `#root` and fixed above it. It has the shape
of the page being opened, picked from the address by the head script before first paint
(`<html data-boot>`, matched case-insensitively against the routes in `App.tsx`): home for
`/` and `/home` (the composer row, a title, a card and rows); the conversation index for
`/chat` (the real title 「全部」 and the real filter chips, the `SessionRowSkeleton` phone
geometry and a progress line on the header's bottom edge); a conversation for `/chat/<id>`
(back, `TranscriptSkeleton`, the touch composer); a `PhonePageHeader`-shaped header and cards
for the other console pages; and only the `chrome` background for the public pages and
unknown addresses, which render in `AuthLayout`. On a phone it also draws the bottom menu
with the stored number of cells (`data-boot-menu`) on top-level addresses, and the header's
back button on pages that are not on it (`data-boot-sub`). At desktop width it draws the
rail (56px when `agentre.console.navCollapsed` says collapsed) and the content sheet, plus
the index column on `/chat` at the width stored in `agentre.sidebarWidth.chat`.
Its words follow the app's language detection order (`?lang=`, `agentre.lang`, the
browser). Its geometry is measured against those real components; when one of them
changes shape, change the shell with it. An inline script removes it two
animation frames after `#root` first contains something readable or actionable (`main`,
`header`, `nav`, `form`, a heading, a button, a link or a field) — `RequireAuth`'s one-line
「加载中…」, sonner's empty `<section>` and a code-split page still in flight do not count,
so there is no 「加载中…」 flash followed by a blank. After 8 s it adds
「网络较慢，仍在加载…」 at the bottom. A head script applies the stored theme (`agentre.theme`)
before first paint so the shell is in the right scheme. A code-split page whose chunk
fails to load (`lazyPage`) renders 「页面没加载出来 · 重新加载」 in place instead of an
empty viewport; reloading picks up the shell the worker has stored meanwhile.
The composer is its own chunk, warmed together with the chat page; `ComposerFallback` holds
its place while it loads and says 「输入框没加载出来 · 重新加载」 when it fails.
A page that throws while rendering is caught where `RequireAuth` returns it: the fallback
draws its own `AppShell` (each page's shell dies with the page), says the page ran into an
error, keeps the raw error in a collapsed detail, and clears when the address changes. A
second boundary around the whole app in `main.tsx` covers the login screens and the shell
itself. All three failures share `ReloadNotice`.

**Static files copy tokens and a test keeps them equal.** `offline.html` and the boot
shell are plain HTML painted before the bundle and its stylesheet, so they cannot use
Tailwind or `tokens.css`. Each declares the tokens it uses as same-named custom properties
in a `:root` and a `.dark` block and uses only `var(--token)` elsewhere;
`src/__tests__/pwa-install.test.ts` compares every copied value with the pinned package's
`tokens.css`, rejects any other colour literal in their styles, and pins the manifest and
`theme-color` colours to `--background`. The token-literal lint does not cover `public/` or
`index.html`; this test is what does.

**Zoom is disabled only in the installed app**: `index.html` keeps a
zoomable viewport (no `user-scalable=no`, no `maximum-scale`), so a Safari tab and desktop
browsers can still zoom. When the page runs as a Home Screen app (`display-mode:
standalone`), `src/lib/standaloneZoomLock.ts` appends `maximum-scale=1, user-scalable=no`
to the viewport, cancels WebKit's `gesturestart`/`gesturechange` (iOS ignores
`user-scalable=no` for pinch since iOS 10) and sets `touch-action: manipulation` on the root
to stop double-tap zoom, so the installed app feels
native; the trade-off is that pinch-zoom is unavailable there (the OS-level Zoom
accessibility feature still works). iOS's focus auto-zoom is a separate thing and is avoided by
keeping every focusable control at 16px on small screens; that floor belongs to the shared
package (`agentre-ui` primitive `Input`/`Textarea`/`SearchInput` and the composer editor),
because a host cannot reach into a shared component's DOM contract — this host inherits it
when its pinned revision moves up.

**The status bar style is `default`, and both shells own a fixed/sticky top edge.** From
iOS 26 a Home Screen app gets a system blur over the top of its web view. Native apps keep
their bars out of it; a page only escapes it when WebKit's top-edge hit test (4px in, at the
horizontal midpoint) lands inside a `fixed` or `sticky` ancestor at least 90% of the
viewport wide — a full-screen one counts — and then the area is filled with a solid colour
instead (`LocalFrameView::fixedContainerEdges`). That check only runs under `default`;
`black-translucent` disables it, so no CSS can save the header. Hence `AppShell`'s root is
`fixed inset-x-0 top-0 h-dvh`, covering every page whatever its header looks like, and
`AuthLayout` wraps its top bar in a `sticky top-0 bg-chrome` edge because those pages scroll
the document. Under `default` the web view starts below the status bar, so
`env(safe-area-inset-top)` is 0 in an installed app and the existing insets are harmless.
The style is fixed at install time: existing installs keep the blur until they are removed
and re-added. This was confirmed on an iPhone with side-by-side installed variants;
neither half alone (`default` with an ordinary header, or `black-translucent` with a
fixed header) removed the blur.

**The shell follows the visual viewport while the iOS keyboard is up.** iOS does not shrink
the layout viewport for the soft keyboard (`interactive-widget=resizes-content` in
`index.html` is honoured by Android Chrome only); it slides the visual viewport up instead,
which carried the whole fixed `h-dvh` root — header included — off the top of the screen and
left the bottom safe-area gap between the composer and the keyboard. `useKeyboardViewport`
(`src/components/use-keyboard-viewport.ts`) reports the visual viewport's height and
`offsetTop` whenever it is at least 120px shorter than the layout viewport at scale 1 (pinch
zoom is not a keyboard), and `AppShell` then sets the root's inline `height`/`top` to that
area and marks it `data-keyboard="open"`. The root stays `fixed inset-x-0`, so the top-edge
check above still holds. Bottom insets that only exist to clear the home indicator drop out
under `group-data-[keyboard=open]/shell:` (the immersive `main`, the composer band). In an
installed app on an iPhone, iOS 26 and later float the system form bar (∧ ∨ ✓) over the page
just above the keyboard, the page cannot turn it off, and the visual viewport does not
exclude it. The hook reports the covered strip as `covered` (58px, measured from a
screenshot: no API exposes it); the content sheet pads its bottom by that much and the phone
tool window shortens by it. A Safari tab already excludes the bar, so nothing is added there.
jsdom can only pin this with a fake `visualViewport`; confirm a change here by focusing the composer
in an installed app on an iPhone.

`sw.js` and the inline scripts of `offline.html` and `index.html` are tested by running
their source text against injected fakes (`sw-script.test.ts`, `pwa-install.test.ts`);
that pins their logic, not a browser's service-worker lifecycle. iOS install behaviour — the
"Add to Home Screen" surface, the safe-area treatment on a notched device, a cold start in
airplane mode and the update prompt — still needs a real device. No jsdom test can stand
in for it: there is no layout engine, no safe-area inset and no service-worker runtime there.

## The mono font

`font-mono` resolves to JetBrains Mono, self-hosted from
`frontend/src/assets/fonts/jetbrains-mono/` (`@font-face` in `globals.css`, `--font-mono`
in `@theme inline`). Body copy stays on the system sans stack set on `body`; nothing else
is self-hosted, because this bundle is `//go:embed`-ed into the Go binary and every KB
ships in the image.

Mono is for strings the user has to compare character by character, or that a machine
emitted. In this flow that is exactly:

| What | Where |
| --- | --- |
| `user_code` in the six boxes | `components/CodeInput.tsx` |
| the large confirmation code | `components/DeviceApproval.tsx` |
| the `user_code` echoed back on the login screen | `pages/Login.tsx` |
| `platform · version` | `components/DeviceApproval.tsx`, `pages/DeviceSuccess.tsx` (the title above it is the device's hostname, not mono) |

Everything else — titles, body, buttons, footer — is the UI font. Two reasons for the
boundary, and both are about the font file rather than taste:

1. **Only the Latin subset is hosted, at weights 400 and 600.** Put mono on a string that
   can contain Chinese and the CJK glyphs fall through to the next family in the stack,
   producing one line in two typefaces at two metrics. Nothing in the table above can:
   every item is a code or a machine-reported identifier. Translated copy never gets
   `font-mono`.
2. **`font-medium` has no face.** With only 400 and 600 available, a 500 on mono text is
   matched to whichever neighbour the browser picks. Use 400 or `font-semibold`.

## i18n

All UI copy goes through `t()`. Locale files are split by module, one file per top-level
key, under `frontend/src/i18n/locales/{en,zh-CN}/`; each directory's `index.ts` merges them
into the one bundle i18next receives. **`en` is the reference** for the key set.

```
locales/en/device.json        ->  t('device.entry.title')
locales/en/sessionIndex.json  ->  t('sessionIndex.…')
locales/en/index.ts           ->  merges all of them into one bundle
```

**The filename is the top-level key** — `device.json` holds the subtree *under* `device`,
without repeating that level inside the file. Adding a module means adding the json to both
language directories and one import line to each `index.ts`; forgetting the import, or
mounting a file under the wrong key, is caught by `locale-modules.test.ts`
(`locale-parity` cannot see it — a module missing from *both* languages is still in parity).

```tsx
import { useTranslation } from 'react-i18next';

const { t } = useTranslation();
return <h1>{t('device.entry.title')}</h1>;
```

Enforced by `i18next/no-literal-string` (`mode: 'jsx-only'`), which also covers
`aria-label`, `title`, `placeholder` and `alt` — those are user-visible too, and they are
the ones that get forgotten.

Adding copy: add the key to **both** languages' module file.
`locale-parity.test.ts` fails on a key present in one and missing from the other,
because i18next's response to a missing key is to silently serve the English one.

### Two things that will bite you

**`i18n.language` is not `i18n.resolvedLanguage`.** i18next will happily set `language` to
`'zh-CN'` while resolving to `'en'` and serving English. Nothing errors. Assert on
`resolvedLanguage` and on what `t()` actually returns — that is what
`language-switch.test.ts` does.

**Do not use `nonExplicitSupportedLngs: true` to map variants.** It works the opposite way
round from what the name suggests: it reduces the *requested* language to its base code
(`zh-CN` → `zh`) before checking `supportedLngs`. With `supportedLngs: ['en', 'zh-CN']`,
`zh` is not in the list, so `zh-CN` is judged unsupported and falls back to English —
silently. Map variants with an explicit `fallbackLng` object instead — see
`frontend/src/i18n/index.ts`.

`<html lang>` is driven from the `languageChanged` event; `index.html` only carries the
fallback value.

## Components

Use the shadcn primitives exported by `@agentre-hub/agentre-ui`; `@/components/ui/` holds
only what is genuinely server-only (today: `card.tsx`). Compose class names with `cn()`
from the same package — it merges Tailwind classes correctly, which naive string
concatenation does not.

```tsx
import { cn } from '@agentre-hub/agentre-ui';

<div className={cn('rounded-md bg-field-fill p-4', className)} />
```

Prefer a variant on the existing component over a one-off wrapper. `Button` already has
`variant` (default / destructive / outline / secondary / ghost / link) and `size`
(default / xs / sm / lg, plus `icon`, `icon-xs`, `icon-sm`, `icon-lg`).

Two shapes that look interchangeable and are not:

- **`Card` is not the auth card.** `@/components/ui/card.tsx` is `rounded-xl bg-card py-6`
  with no border and no shadow. It is what the device list and the add-device guide use.
  An auth card is written out: `rounded-2xl bg-sheet p-6 shadow-overlay sm:p-10`, standing
  on the `AuthLayout`'s chrome (see [The auth shell](#the-auth-shell)).
- **`Alert` has content slots; text is not one of them.** `Alert` is a two-column grid
  whose first column exists for an icon and is **zero-wide when there is none**; only
  `AlertTitle` and `AlertDescription` carry `col-start-2`. Text placed directly in
  `<Alert>` lands in that zero-wide column and renders as a single column of characters
  — measured at 28px wide by 457px tall on the live console before this was fixed. Put
  the copy in `<AlertDescription>` (and a heading in `<AlertTitle>`); the icon, if any,
  stays a direct child. A lint rule enforces it (`eslint-rules/alert-slots.js`).
- **`Dialog` is not a screen.** The approval step is a region of `/device`, not a dialog,
  because `role="dialog"` tells a screen reader the rest of the page is inert when it is
  the whole page. Reach for `Dialog` for a confirm-and-dismiss interaction, as the device
  list does.

## Dialogs

Two kits come out of `@agentre-hub/agentre-ui`, and which one you reach for is not a
matter of taste:

- **`DialogShell` — use this for anything new.** It is the spec below.
- The bare `Dialog` / `DialogContent` primitives — the older single-size shell. Still used by
  `MobileDrawer` (which repositions it into a side drawer), the board's label panel
  (`pages/Issues.tsx`) and `pages/issues/TaskFormDialog.tsx`. Use `DialogShell` elsewhere.

### The spec

**Three sizes, chosen by purpose.** `sm` 420 for a single decision, `md` 560 for the
form of one thing, `lg` 760 for anything with a browsing panel. Pass `size`; do not
push a width in through `className` at the call site — that is how a confirm box ends
up as wide as a directory picker.

**Below 640px it is a bottom sheet, and that is the base style.** Full width, pinned
to the bottom, top corners rounded, at most `90dvh`, footer above the safe area, grip
visible. The centred card is the `sm:` override, not the other way round — writing the
card as the base and overriding with `max-sm:` paints one frame of the card first.
Same component, same props: the form is not written twice.

**Only the body scrolls.** Header and footer are `shrink-0`; the body is
`min-h-0 flex-1 overflow-y-auto`. Leave out `min-h-0` and the flex child refuses to
shrink, so long content pushes the header and footer out of view instead of scrolling.

**Errors land inside the dialog.** A whole-dialog error goes in the footer, on the
left, on the same line as the buttons — that is where the eyes of whoever pressed the
button already are. Field-level errors go under their field, which is the caller's job.
Do not hang the failure on the page behind the dialog.

**The primary button carries its own busy state** — spinner plus disabled, via
`DialogShellSubmit busy`. While busy, neither `Esc` nor a click on the overlay closes
the dialog: the write is in flight, and closing only makes the user think it never
went out.

**A dangerous confirm is a shape, not a sentence.** `danger` on the shell and the
header, `variant="destructive"` on the submit. The consequences go in the body; the
title stays one line.

**On a phone the dangerous confirm is a bottom sheet (`ConfirmSheet`).** Sign out and
delete conversation open `components/console/ConfirmSheet` below `md`: title, one line of
consequence, then full-width 44px buttons stacked, the destructive one on top and the
cancel below it. A failed action writes its reason as one `role="alert"` line inside the
sheet and the buttons come back enabled. Desktop keeps the centred `DialogShell` (and
one-tap sign out in the user menu). A confirm whose success makes the host replace the
route (delete, back to the list) passes `backDismiss={false}`: the history marker the
sheet pushes would fight that replace for the back step.

**A dialog that saves as you go has no Save button.** Its footer holds only Done, and
the save state (`saving` / `saved` / `error`) sits at the top right of the header via
`saveState` — the same shape the org detail header already uses.

```tsx
<DialogShell open={open} onOpenChange={setOpen} size="md" busy={saving}>
  <DialogShellHeader title={t('project.create.title')} onClose={close} busy={saving} />
  <DialogShellBody>{/* fields */}</DialogShellBody>
  <DialogShellFooter error={error}>
    <Button variant="ghost" onClick={close}>{t('common.cancel')}</Button>
    <DialogShellSubmit busy={saving} onClick={submit}>
      {t('project.create.submit')}
    </DialogShellSubmit>
  </DialogShellFooter>
</DialogShell>
```

**Check the narrow variant in a real narrow viewport.** `sm:` reads the *viewport*
width, not the container's, so shrinking a box inside a wide window shows you a
centred card that no phone will ever render. Use the browser's device toolbar, or a
real device.

## Async state

**There is no shared query layer.** Each page or feature hook owns its own `loading` /
`error` state and calls `api()` directly. The exception is the lists that are asked for from
several places or painted from the last stored copy — devices, agents, projects, the waiting
count, Home's sources and the like. They go through `frontend/src/lib/rosterFetch.ts`
(`createRoster`; `useLiveRoster` is the page-side reader): callers at the same moment share one in-flight
request, and a result is reused for 10 seconds. It is deliberately not a library or a
cache of arbitrary endpoints, and its invalidation is part of the contract — the matching
account-channel signal (`use-account-channel` invalidates before it wakes subscribers),
`refresh(null)`, and every write the owning module makes (`renameDevice`, the project
writes) drop it; a failure is never cached. A read that must see this moment, such as a
re-read after a write elsewhere or the reconnect probe, calls the plain `fetch*` function
instead. Page tests get a clean cache per case from `src/test/setup.ts`. The other shared
piece is `useAliveEffect`
(`frontend/src/hooks/use-alive-effect.ts`): it stops a round's callbacks from writing state
once that round no longer counts. Its own doc comment owns why, including the fetch race
it prevents. Mount-guard + loading + error are deliberately *not* folded into a shared
read hook: `Promise.all`, relay calls and post-success work each need a different shape,
and forcing them through one only adds a shell.

**Pending → empty → data, at the container that changed.** `Account`'s passkey card:

```tsx
{passkeysError ? (
  <CardLoadError /* … */ />
) : passkeys === null ? (
  <CardListSkeleton rows={2} />
) : passkeys.length === 0 ? (
  <EmptyState /* … */ />
) : (
  <ul className="flex flex-col gap-1">{/* … */}</ul>
)}
```

**Skeleton for a first paint, spinner for something in flight.** A list or grid whose
shape is already known paints that shape — `SessionRowSkeleton`, `SessionLinesSkeleton`,
`DeviceListSkeleton`, `CardListSkeleton`, `OrgIndexSkeleton`,
`OrgDetailSkeleton`, `ActivityStatsSkeleton`, the `Overview` tiles and heatmap. A spinner
is only ever a small marker on a live control or status: `SessionConnectionIndicator`, the
transient state in `SessionIndex`, `OrgDetailHeader`'s save state, `DialogShellSubmit busy`,
and the composer's own submit key while a send is in flight (`ChatComposer sending`).

**The bar itself is not written here.** Every one of those skeletons is built from
`Skeleton`, the primitive exported by `@agentre-hub/agentre-ui`; it carries the fill, the
pulse, the reduced-motion form and `aria-hidden`, and the caller supplies only size, radius
and — where the placeholder is a card face rather than a bar — a different surface. Do not
re-declare that class string locally: it had been inlined at ten sites across the two hosts
and the package, and two of them had already drifted to `bg-muted`, which is nearly
invisible against `--background` in light mode and reads as a broken render rather than a
placeholder. `src/__tests__/shared-ui-package.test.tsx` guards that the copies do not grow
back.

**A skeleton has to hold the space it is standing in.** A single centred "Loading…" line
occupies almost no height, so the page jumps once when the real content lands — and it
looks identical to "this account has nothing here". Shape the placeholder like the rows it
replaces.

**A re-fetch over content already on screen does not go back to the skeleton.**
`useOrgData.reload()` sets data and error but never raises `loading` again, so the account
channel's `sync_version` signals refresh the org chart in place; only the first load
paints the skeleton.

**Nor does a change of range: the old rows stay, dimmed, until the new ones replace
them.** The Chat session list (desktop index column and phone home, both through
`useSessionIndex`) treats a change of scope, filter or search as a range change. While the
new range is in flight (`refreshing`), the previous rows stay in place at `opacity-55` and
stay clickable, the list carries `aria-busy`, and a thin indeterminate bar
(`IndexRefreshBar`, sharing the `session-connect` keyframe in `globals.css` and going still
under `motion-reduce`) sits under the filter row. It is positioned absolutely, so it does
not push the list. The answer replaces the rows in one swap. A range already seen on this
page is shown from an in-memory cache straight away, without the dim, while it re-fetches
in the background (the cache lives for the page's lifetime and is never written to
storage). If the new range fails, the old rows return to full opacity under the existing
load-failure banner and its retry; only a list with nothing in hand falls back to the
error empty state. The skeleton is left for the first load, or for a range change with no
rows in hand. A refresh signal never aborts an in-flight round. It is queued as a single
follow-up fetch for when that round lands. The by-machine axis follows the same rule per
group: a machine that is re-listing keeps the rows it already handed over, dimmed and
`aria-busy` (the phone list dims as a whole), and the answer replaces them in one swap;
only a machine group with nothing in hand yet shows its skeleton.

**Nor does its label move before its numbers do.** `Overview` keeps the range that the
figures on screen actually came from (`loadedRange`, settled with the response) and labels
them with that, not with the range the user just clicked. Flipping the label first leaves a
window where four tiles read "Last 7 days" over 30-day numbers — legible and wrong, which
is worse than a moment of skeleton. The same shape answers "is this round still in
flight": compare the answer's key with the current one instead of keeping a `loading` flag
that some path forgets to raise (`OrgMemberSkills`'s catalogue and
`DraftSession`'s dispatch plan are the other two).

**An error is not a slow load, and it always has a way back.** Test the error branch
*before* the not-yet-arrived branch: a failed round typically leaves the data `null`, so
ordering `data === null` first parks the card on a "Loading…" that never ends and renders
the translated failure copy nowhere (`Account`'s passkey and session cards both did). Every
load failure carries a retry next to it — `CardLoadError`, the `Overview` and privacy
alerts, `Org`'s two columns, the device detail panel, `SessionScrollBody`'s earlier-messages
row — because the alternative is asking the reader to reload a page whose other cards are
fine. A retry that is already in flight disables its own button; otherwise a second failure
changes nothing on screen and the reader just clicks again.

**A failed round must not be readable as a finished one.** Silence at the top of a
transcript reads as "this is the beginning of the conversation"; a dispatch placeholder
that unmounts on failure takes the user's typed message with it. Say the round failed, keep
what the reader wrote, and offer the retry.

## Accessibility

**Never encode meaning in colour alone.** Selection carries `aria-pressed`
(`AddDeviceGuide`'s device/OS buttons, the `SessionIndex` filter, the `Overview` range),
position in a flow carries `aria-current` (`"step"` on `AddDeviceGuide`'s step bar,
`"page"` on the bottom menu's marked item), and a collapsible row carries
`aria-expanded` (`Devices`, `Account`).

**A control with nothing behind it is not rendered** — not as a disabled button, and not
as a look-alike display element taken out of the focus order.

**Icons are decoration; text is the name.** An icon beside its own label carries
`aria-hidden="true"`; an icon that *is* the control carries `aria-label`. When
`ConsoleNavItem` collapses, its label drops to `sr-only` instead of unmounting — a link's
accessible name must not change with the sidebar's width.

**Announce by urgency.** In-place, non-urgent state uses `role="status"`
(`PendingSendBubble` in both states, so a screen reader reads "Sending…" or "Will send
once connected" with the message, `DecisionPanel`, the composer's model and effort controls, and
`SessionConnectionIndicator`, which adds `aria-live="polite"`). A failure uses
`role="alert"` (`SendFailureBubble`, `DraftSession`, `Issues`, `Org`, `ChatIndexPanel`).
When the change has no visible text of its own, add an `sr-only` announcer, as
`DeviceApproval` does.

**Fetching is announced once, by the container being filled.** `aria-busy` sits on that
region — Home's title, the new-conversation page, `SessionScrollBody`, `Chat`'s panes, the `Overview` tile grid and its three
distribution cards, the device list and each expanded device panel, `Account`'s two cards,
the privacy panel, `Org`'s index and detail columns, and the group overflow popover — and
the skeleton inside it stays silent. A dozen grey bars read aloud add nothing the container
has not already said; the shared `Skeleton` is `aria-hidden` by default and records why at
its definition, so the only thing a caller has to remember is the `aria-busy` on the
container above it.

**Every animation has a reduced-motion form.** Skeleton pulses and spinners carry
`motion-reduce:animate-none` — for skeletons the primitive carries it, so it cannot be
forgotten one placeholder at a time. Degrade, do not delete: `SessionConnectionIndicator`'s
travelling bar becomes a static full-width line at 40% opacity, because the connection is
still live and the indicator still has something to say.

**Keyboard focus has two shared looks, defined once in the shared package's `tokens.css`.**
A hand-written button-like control writes `outline-none focus-visible:focus-outline` — a
solid 2px ring with a 2px gap, as `UserMenu`, `ConnectionStatus` and `OrgIndexPanel` do. An
element flush against a clipping container draws the same ring inward with
`focus-visible:focus-outline-inset`, as the expandable session rows in `Account` do; the
outward ring would be cut off there. A shell that wraps a text field takes
`focus-within:focus-outline` and turns its fill back to `bg-sheet` while focused — fields
have no edge for a halo to sit on. Shadcn primitives from `@agentre-hub/agentre-ui` already carry
theirs; do not restyle those. Hand-assembling a ring out of `ring-ring/NN` is rejected by
lint — the translucent versions composite to roughly 2:1.

## Adding a page

1. Component under `frontend/src/pages/`, route in `App.tsx`. Wrap in `<RequireAuth>` if
   it needs a session.
2. Copy into **both** locale files; use `t()` from the first line — retrofitting i18n is
   much worse than starting with it.
3. Semantic token classes only.
4. Wrap the page in `<AuthLayout>` and render **one** child into it: a card if the page
   asks for something, a bare centred block if it only tells you something (`NotFound`,
   `ComingSoon`). Do not write your own full-height wrapper — see
   [Responsive](#responsive) for what that costs.

   ```tsx
   import { useTranslation } from 'react-i18next';

   import AuthLayout from '@/components/AuthLayout';

   export default function Thing() {
     const { t } = useTranslation();
     return (
       <AuthLayout>
         <div className="w-full max-w-[496px] rounded-2xl bg-sheet p-6 shadow-overlay sm:p-10">
           <h1 className="text-2xl font-semibold text-foreground">
             {t('thing.title')}
           </h1>
         </div>
       </AuthLayout>
     );
   }
   ```

5. Sizes, spacing and radii from the three scale tables above; the width from the board.
6. Check light **and** dark, desktop **and** mobile, keyboard focus order, and the
   pending → empty → data transition.
7. Run the frontend lint, test and build gates. Use `make e2e` when real browser coverage
   is required; [verification.md](verification.md) owns how to choose and report that run.
