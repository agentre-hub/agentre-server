// Package wireversion 交出本次构建在 agentre ↔ agentred 握手里出示的版本。
//
// 协议版本的主人是协议 module 自己：它写在 .proto 的 (agentre.wire.protocol_version)
// 文件选项上，由 pkg/wire/protocolversion 从 descriptor 读出来。本仓库钉一个不可变
// revision 消费那个 module，schema 与它的版本号因此一同进来 —— Go 侧不再复述一份，
// Protocol 只是把它转出去，没有会漂的抄本。
//
// 上游的对应物是桌面仓的 internal/pkg/wireversion。本仓库只**出示**版本（server 是
// daemon / 桌面端的调用方，中继那一跳只转发不透明字节，从不终结握手），所以这里没有
// 上游那套 Match / Reject 判定：对端按精确匹配校验，拒绝时把人话原样带回来。
package wireversion

import "github.com/agentre-hub/agentre/pkg/wire/protocolversion"

// Protocol 是每一次握手自报的 wire 协议版本，来自已钉住的协议 module 里 schema 自报的
// 那一格。它不是常量：值由 pkg/wire 的 pin 决定，改 pin 就跟着走。
var Protocol = protocolversion.Protocol()
