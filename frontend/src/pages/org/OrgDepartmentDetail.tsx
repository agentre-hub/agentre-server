/**
 * 详情主区，选中一个部门组头时出现：名称、简介、图标 key、强调色、上级部门、
 * 负责人。上级部门候选按 `isValidOrgDepartmentDrop` 过滤掉自己与自己的后代——
 * 判据与拖拽的非法落点同一条（规格「详情」：置灰判据与拖拽非法落点同一条；这里
 * 没有拖拽，但成环这条硬约束不因为换了交互方式就不管）。
 *
 * 负责人下面是「成员默认引擎」（规格 2026-11-25「部门」）：与成员同一张共享引擎卡，第一项
 * 跟随上级部门（顶层跟随账号默认）。
 */
import * as React from "react";

import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";

import { useIsMobile } from "@/components/use-is-mobile";

import OrgDeleteConfirm from "./OrgDeleteConfirm";
import { useOrgIdentityText } from "./useOrgIdentityText";
import type { RowMenuItem } from "./OrgDetailHeader";
import {
  IdentityFields,
  isValidOrgDepartmentDrop,
  OrgEngineField,
  Select,
  SelectContent,
  SelectItem,
  SELECT_NONE,
  SelectTrigger,
  type OrgAgentModel,
  type OrgDepartmentModel,
} from "@agentre-hub/agentre-ui";

import type { EngineProvider } from "@/lib/engineCatalog";

import type { OrgIdMaps } from "./adapter";
import {
  buildEngineOptions,
  departmentFollow,
  departmentInheritedSyncId,
  type OrgEngineProfileItem,
} from "./engine";
import { engineProfileCreatePath } from "@/lib/engineProfileCreate";
import {
  OrgDetailChip,
  OrgDetailHeader,
  useOrgSaveState,
} from "./OrgDetailHeader";
import type { DepartmentFields, OrgDepartmentItem } from "./types";

export interface OrgDepartmentDetailProps {
  department: OrgDepartmentItem;
  departmentModel: OrgDepartmentModel;
  agents: OrgAgentModel[];
  departments: OrgDepartmentModel[];
  departmentBySync: ReadonlyMap<string, OrgDepartmentItem>;
  engineProfiles: readonly OrgEngineProfileItem[];
  providers: readonly EngineProvider[];
  maps: OrgIdMaps;
  onUpdate: (fields: DepartmentFields) => Promise<void>;
  onDelete: () => Promise<void>;
  /** 移动端下钻回索引；桌面端不传（索引一直并排摆着，返回没有可去之处）。 */
  onBack?: () => void;
  onClose: () => void;
  /** 移动端看这一屏时的失败提示（删除失败），落在头部下方；桌面端不传——
   * 那条错误只在索引底部出现，形态不变（宿主内部约定，见 Org.tsx）。 */
  alert?: React.ReactNode;
}

export function OrgDepartmentDetail(props: OrgDepartmentDetailProps) {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const { department, departmentModel } = props;
  const navigate = useNavigate();
  const engine = React.useMemo(
    () => buildEngineOptions(props.engineProfiles, props.providers),
    [props.engineProfiles, props.providers],
  );
  const inheritedId = engine.idOf(
    departmentInheritedSyncId(
      department,
      props.departmentBySync,
      props.engineProfiles,
    ),
  );

  const [deleteOpen, setDeleteOpen] = React.useState(false);

  const saveState = useOrgSaveState();
  const identityText = useOrgIdentityText(
    department,
    saveState,
    props.onUpdate,
  );
  const save = (fields: DepartmentFields) =>
    saveState.run(
      () => props.onUpdate(fields),
      Object.keys(fields).sort().join(","),
    );

  // 与 Agent 详情同一条：危险动作收进 `⋮`，不常驻版面（部门可删，所以这里
  // 总有一项）。
  const menuItems: RowMenuItem[] = [
    {
      key: "delete",
      label: t("org.detail.actions.delete"),
      danger: true,
      onSelect: () => setDeleteOpen(true),
    },
  ];

  const parentOptions = props.departments.filter(
    (d) =>
      d.id !== departmentModel.id &&
      isValidOrgDepartmentDrop(
        departmentModel.id,
        { kind: "department", departmentId: d.id },
        { agents: props.agents, departments: props.departments },
      ),
  );

  /*
    触发器上显示的是**名字**，而下拉的值是 sync id —— 两者的对应只有这里查得到
    （id ↔ sync id 的映射住在 props.maps 里）。查不到就落回「无」：一个刚被删掉的
    上级留在字段里时，显示一个空白比显示它的 sync id 好。
  */
  const parentName = props.departments.find(
    (d) => props.maps.deptSyncOf(d.id) === department.parent_sync_id,
  )?.name;
  const leadName = props.agents.find(
    (a) => props.maps.agentSyncOf(a.id) === department.lead_agent_sync_id,
  )?.name;

  const renderIdentity = (saveStatus: React.ReactNode) => (
    <IdentityFields
      kind="department"
      testIdPrefix="org-department-identity"
      touch={isMobile}
      {...identityText}
      mark={{
        iconKey: department.icon ?? "",
        color: department.accent_color ?? "",
        onPickIcon: (key) => save({ icon: key }),
        onPickColor: (color) => save({ accent_color: color }),
      }}
      meta={
        <div className="flex flex-wrap items-center gap-1.5">
          <OrgDetailChip>
            {t("org.detail.header.memberCount", {
              n: departmentModel.memberCount ?? 0,
            })}
          </OrgDetailChip>
          {saveStatus}
        </div>
      }
    />
  );

  return (
    <div
      data-slot="org-detail-department"
      className="flex h-full min-w-0 flex-col"
    >
      <OrgDetailHeader
        identity={renderIdentity}
        // 手机上与 Agent 详情同形（2026-11-20 第 1 项）：页头「‹ · 部门名 · •••」，
        // 身份编辑挪进正文「身份」段；桌面不传，形态不变。
        compactTitle={isMobile ? identityText.name : undefined}
        save={saveState}
        menuItems={menuItems}
        onBack={props.onBack}
        onClose={props.onClose}
      />

      {props.alert}

      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-5">
        <div className="flex max-w-md min-w-0 flex-col gap-4">
          {isMobile && (
            <section
              aria-label={t("org.detail.columns.identity")}
              data-slot="org-detail-col-identity"
              className="flex min-w-0 flex-col gap-4"
            >
              <h3 className="font-mono text-2xs font-semibold uppercase tracking-wide text-muted-foreground">
                {t("org.detail.columns.identity")}
              </h3>
              {renderIdentity(null)}
            </section>
          )}
          <div className="space-y-1.5">
            {/* 字段名不用 <label htmlFor>：Radix 的触发器是一颗 <button>，
                点在字段名上会转发一次点击，弹层开了又立刻关。 */}
            <p className="block text-2xs text-muted-foreground">
              {t("org.detail.fields.parentDepartment")}
            </p>
            <Select
              value={department.parent_sync_id || SELECT_NONE}
              onValueChange={(next) =>
                save({ parent_sync_id: next === SELECT_NONE ? "" : next })
              }
            >
              <SelectTrigger
                id="org-dept-parent"
                aria-label={t("org.detail.fields.parentDepartment")}
                className="font-normal"
              >
                <span className="truncate">
                  {parentName ?? t("org.detail.fields.none")}
                </span>
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={SELECT_NONE}>
                  {t("org.detail.fields.none")}
                </SelectItem>
                {parentOptions.map((d) => (
                  <SelectItem key={d.id} value={props.maps.deptSyncOf(d.id)}>
                    {d.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="space-y-1.5">
            <p className="block text-2xs text-muted-foreground">
              {t("org.detail.fields.leadAgent")}
            </p>
            <Select
              value={department.lead_agent_sync_id || SELECT_NONE}
              onValueChange={(next) =>
                save({ lead_agent_sync_id: next === SELECT_NONE ? "" : next })
              }
            >
              <SelectTrigger
                id="org-dept-lead"
                aria-label={t("org.detail.fields.leadAgent")}
                className="font-normal"
              >
                <span className="truncate">
                  {leadName ?? t("org.detail.fields.none")}
                </span>
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={SELECT_NONE}>
                  {t("org.detail.fields.none")}
                </SelectItem>
                {props.agents.map((a) => (
                  <SelectItem key={a.id} value={props.maps.agentSyncOf(a.id)}>
                    {a.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <OrgEngineField
            scope="department"
            value={engine.idOf(department.default_engine_profile_sync_id)}
            profiles={engine.options}
            inherited={
              inheritedId > 0 ? (engine.options[inheritedId - 1] ?? null) : null
            }
            follow={departmentFollow(department)}
            onChange={(id) =>
              save({ default_engine_profile_sync_id: engine.syncOf(id) })
            }
            onCreateProfile={() => navigate(engineProfileCreatePath())}
          />
        </div>
      </div>

      <OrgDeleteConfirm
        open={deleteOpen}
        onOpenChange={setDeleteOpen}
        titleKey="org.detail.delete.departmentTitle"
        name={department.name}
        onConfirm={() => void props.onDelete()}
      />
    </div>
  );
}
