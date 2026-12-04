package session

import (
	"crypto/sha256"
	"encoding/hex"
)

// handleHexLen 是句柄的十六进制字符数：sha256 取前 64 位。清单里一眼分得出两条会话
// 就够了，而 64 位摘要撞上一条同账号会话的概率在任何现实规模下都可以忽略。
const handleHexLen = 16

// Handle 交出一次网页登录的对外句柄：sid 的 sha256 前 16 个十六进制字符。
//
// 后台看得见会话清单，但 sid 就是 cookie 里那枚凭据本身——控制台那边的清单刻意不返回
// 它（api/auth「SessionItem」），后台也一样：清单只能带一个句柄。句柄是稳定的（同一个
// sid 永远是同一个值，页面上第二次刷新认得出来）且不可反推（拿到句柄推不出 sid），
// 后续「结束这一条会话」按句柄指明目标，由服务层在账号名下的清单里找回 sid 再删。
func Handle(sid string) string {
	sum := sha256.Sum256([]byte(sid))
	return hex.EncodeToString(sum[:])[:handleHexLen]
}
