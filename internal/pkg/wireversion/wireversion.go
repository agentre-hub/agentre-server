// Package wireversion 交出本次构建在 agentre ↔ agentred 握手里出示的两个版本。
//
// 协议版本的主人是协议 module 自己：它写在 .proto 的 (agentre.wire.protocol_version)
// 文件选项上，由 pkg/wire/protocolversion 从 descriptor 读出来。本仓库钉一个不可变
// revision 消费那个 module，schema 与它的版本号因此一同进来 —— Go 侧不再复述一份，
// Protocol 只是把它转出去，没有会漂的抄本。
//
// 本仓库拥有的只有窗口的下沿：MinSupported 是「这个 build 还接受多老的对端」，是本次
// 构建的策略而不是协议的属性（同一份协议，不同宿主可以把地板放在不同高度），所以它
// 留在这里，由 wireversion_test.go 盯着。
//
// 上游的对应物是桌面仓的 internal/pkg/wireversion。本仓库只**出示**版本（server 是
// daemon / 桌面端的调用方，中继那一跳只转发不透明字节，从不终结握手），所以这里没有
// 上游那套 Match / Reject 判定：对端按精确匹配校验，拒绝时把人话原样带回来。
package wireversion

import "github.com/agentre-hub/agentre/pkg/wire/protocolversion"

// Protocol 是每一次握手自报的 wire 协议版本，来自已钉住的协议 module 里 schema 自报的
// 那一格。它不是常量：值由 pkg/wire 的 pin 决定，改 pin 就跟着走。
var Protocol = protocolversion.Protocol()

// MinSupported 是本副本在 auth.account 握手里出示的、自己还能接受的最旧对端版本。
//
// 它是本次构建自己的策略，所以留成字面量：协议 module 说不了「谁还愿意跟多老的对端讲
// 话」。本轮它与 Protocol 相等，不产生宽限窗口——出示它是握手的前提：对端要求这个字段
// 能解析出一个版本，空串会被当作版本不匹配拒掉（spec「协议：版本窗口与自报版本」一节，
// 决策 3）。从下一轮只加字段、不改方法集的改动开始，这里可以让 floor 落后于 Protocol
// 而不必打断全网；在那之前，两者必须逐字相等，wireversion_test.go 盯着。
//
// 0.3.0：规格 2026-09-21-port-forward-subdomain 把 open 改成按映射 id 定位（决策
// 10），这条改动不向后兼容——旧的按端口 open 在新设备上已经读不到目标，所以这里必须
// 跟着 pkg/wire 的那次 pin 一起抬（AGENTS.md「协议版本…」那条 context）。
//
// 0.4.0：规格 2026-09-22-agrctl-resource-management 新增 relay 方法 toolApproval.answer
// （控制台答工具审批，决策 13），方法集变了，floor 随 pkg/wire 的 pin 一起抬。
//
// 0.6.0：规格 2026-10-26-cli-native-model-switch 新增 CLI 自带模型的列表 / 生效查询 /
// 切换调用，方法集变了，floor 随 pkg/wire 的 pin 一起抬。
//
// 0.7.0：规格 2026-10-27-agrctl-send-subagent-card 新增 RUNTIME_INJECT_SUBAGENT_EVENTS
// （往父会话转录注入 agrctl send 的子代理卡事件），方法集变了，floor 随 pkg/wire 的 pin
// 一起抬。
//
// 0.8.0：规格 2026-11-03-session-process-ports 新增 RUNTIME_LIST_SESSION_PROCESSES /
// RUNTIME_KILL_SESSION_PROCESS（会话留下的进程与监听端口），方法集变了，floor 随 pkg/wire
// 的 pin 一起抬。
//
// 0.9.0：规格 2026-11-25-agrctl-account-peer——agentred 拒绝在运行中的会话上再开一轮
// （RUNTIME_RUN 回 CodeRuntimeSessionRunning），并自己在轮末补发残留插话；控制台随之不再
// 在浏览器里补发。两边必须同版本切换，floor 随 pkg/wire 的 pin 一起抬。
//
// 0.10.0：规格 2026-11-25-decouple-member-engine-device——旧执行模型的 wire 字段删掉并保留编号
// （RuntimeRunRequest.backend、CtlBackend、CTL_KIND_BACKEND、CtlAgent.backend_ids、LLM_UPSERT），
// 开一轮只带引擎配置；跨代对端握手即拒，floor 随 pkg/wire 的 pin 一起抬。
const MinSupported = "0.10.0"
