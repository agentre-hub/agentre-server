/**
 * 管理后台的宿主小件（规格决策 3：管理页属于服务端宿主，不进共享包）。
 *
 * 只放真组件之间的拼法与格式化：分页、标签输入、账号格、禁用原因、取数壳与
 * 体积 / 时间格式。页面自己组织业务内容，不在这里加某一页才用的东西。
 */
export { AccountCell } from "./AccountCell";
export { DisabledReason } from "./DisabledReason";
export {
  formatBytes,
  formatDate,
  formatDateTime,
  formatRelativeTime,
} from "./format";
export { Pagination } from "./Pagination";
export { TagInput } from "./TagInput";
export { useAdminQuery, type AdminQuery } from "./useAdminQuery";
