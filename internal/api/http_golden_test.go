// http_golden_test.go 用**真实服务端**录 /v1/sync/* 等端点（引擎、设备情况、派发计划）的
// HTTP 契约样本，并守它们的新鲜度。
//
// # 为什么要有它
//
// HTTP 契约的真理在本仓的 internal/api/：那里的 request / response 结构体决定了线上
// 到底发出什么 JSON。消费方是**另一个仓的 Go 代码**（桌面端 agentre 的
// internal/service/server_svc/ 手抄了一份镜像结构体），因此走不了 wire 那条
// 「生成一个 npm 包」的路。两边之间目前只有人的记性：桌面端那批 httptest 假服务端
// 里的响应体是各写各的 JSON 字面量，没有任何东西保证它们与本仓真实返回一致。
//
// 这一层先把**真理这一侧**钉死：把真实服务端跑出来的响应逐字节录成样本提交进仓，
// 再用一个总是运行的守卫盯着它们不过期。样本因此不是「某人认为服务端会返回什么」，
// 而是「服务端此刻确实返回了什么」——这个测试本身就是「服务端遵守契约」的证明。
//
// # 怎么跑的服务端
//
// 真实路由树 + 真实中间件 + 真实 controller + 真实 sync_svc，只把 repository 换成
// mockgen 生成的 mock（事务的 Begin/Commit 走 sqlmock）。也就是说：除了数据库那一层，
// 每一段决定 JSON 形状的代码都真的执行了——路由绑定、DeviceJWT 鉴权、mux 的请求绑定
// 与校验、controller 的 svc→api 结构映射、service 的判定分支、cago 的
// httputils.JSONResponse 信封、i18n 错误文案。
//
// 备选方案是把 sync_svc 也换成桩（隔壁 internal/controller/sync_ctr/sync_test.go 就是
// 那么做的）。这里刻意**不**那么做：resync-required 与 cursor-unknown 这两个错误码是
// 由 service 判出来的，桩掉 service 就等于在测试里手写一遍 i18n.NewError，样本便不再
// 证明 Push 真的会返回那个码——而那正是本文件要证明的东西。另一头的 make e2e 会连真
// MySQL/Redis，但它既不逐字节可复现，也进不了 `go test ./...`。
//
// # 三个测试各司其职
//
//   - TestHTTPGoldenSamples —— 录制自检：每条样本当场断言 HTTP 状态码与业务码就是它
//     声明的那个。少一个 mock 期望会让请求 500，这里立刻红，而不是把一份 500 悄悄录
//     进样本。不写盘。
//   - TestHTTPGoldenSamplesFresh —— 新鲜度守卫，总是运行：重录到临时目录，与已提交的
//     样本比文件集 + 逐字节内容。改了 json tag 或加了字段却忘了重新生成，这里变红。
//   - TestWriteHTTPGoldenSamples —— 重新生成这个动作本身，带 HTTP_GOLDEN_WRITE=1 才
//     执行，让 `go test ./...` 不写盘。
//
// 重新生成的命令：
//
//	HTTP_GOLDEN_WRITE=1 go test ./internal/api/ -run TestWriteHTTPGoldenSamples
//
// # 样本里哪些是契约、哪些只是这一次运行的偶然产物
//
// 这是这类样本最容易做砸的地方，边界划在这里：
//
//   - **是契约**：字段名、嵌套结构、JSON 类型、以及**字段在不在**（omitempty 的取舍）。
//     `results[].version` 永远出现、`overwritten_payload` 只在 conflict 时出现、
//     `items` 空页是 `[]` 而不是 `null`、错误信封没有 `data` 键而鉴权中间件的 401 有
//     ——桌面端的镜像结构体必须逐条对得上的就是这些。
//   - **不是契约，只是这次录制挑的常量**：sync_id、version、cursor、device_id、
//     content_hash、payload 正文。它们全部由本文件里的字面量经 repo mock 注入，一个都
//     不来自时钟、随机数或数据库自增。换一组值样本会变，但契约没变。
//   - **`msg` 是给人看的，不是给机器看的**。桌面端一律 switch `code`，从不读 `msg`。
//     它照样原样录进样本（删字段就是蒙混过关），只是它变了只说明文案改了。
//   - **`request_id` 在这里一律不出现**。cago 的 httputils.Error 给它挂了 omitempty，
//     值取自 trace span；本测试没有装 trace 组件，线上装了。所以样本钉的是「没有 trace
//     时的形状」，消费方必须容忍多出这一个键——这一条无法由样本本身表达，只能写在这里。
//
// 逐字节可复现靠三件事：(1) 值全是字面量；(2) 时钟不进任何响应体——sync_svc 的 now()
// 只用于落库字段（Createtime/Updatetime/DeletedAt）与 R6a 的窗口判定，一个都不出现在
// 应答里，因此不必把它钉死；R6a 那条判定则用「设备状态为 nil」（永远不超窗口）和
// 「LastSyncAt = 1」（1970 年，永远超窗口）这两个与当前时刻无关的极端值来选分支；
// (3) Authorization 头不录——JWT 里带 iat/exp，录进去就是一个每次都变的值。
package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo/mock_agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo/mock_automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo/mock_device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo/mock_plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/engine_svc"
	"github.com/agentre-hub/agentre-server/internal/service/sync_svc"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// goldenDirRel 样本在本仓里的位置（相对仓库根）。放在 internal/api/ 底下是因为契约的
// 真理就住在这里：改了 internal/api/sync/sync.go 的结构体，样本的 diff 会出现在同一次
// review 里。
const goldenDirRel = "internal/api/testdata/http-samples"

// regenCmd 样本过期时重新生成的确切命令，原样出现在守卫的失败信息里。
const regenCmd = "HTTP_GOLDEN_WRITE=1 go test ./internal/api/ -run TestWriteHTTPGoldenSamples"

// otherContractVersion 是「另一端的另一个版本」：由当前契约版本推导，升版本时永远不会与它
// 相等。写死一个字面量只会在下一次升版本时让 426 那条样本莫名其妙地变成两端同版本。
const otherContractVersion = syncwire.ContractVersion + "-other"

// 录制用的账号与设备。它们只经 device JWT 的 claims 进服务端，请求体里没有身份入口。
const (
	goldenUserID   = int64(7)
	goldenDeviceID = int64(2)
)

// 录制用的固定标识与正文。全是字面量：换一组值样本会变，契约不变。
const (
	projectSyncID  = "01JZ7W2A8KZ4R5T6Y7U8I9O0P1"
	locationSyncID = "01JZ7W2A8KZ4R5T6Y7U8I9O0P2"
	losingSyncID   = "01JZ7W2A8KZ4R5T6Y7U8I9O0P3"
	agentFingerpr  = "fp-agentred-01"
	// avatarContent / avatarHash 必须互为 sha256，否则 PutAvatar 会走 30503 那条分支。
	// 录制自检里的 wantCode 就是这一对是否配对的检查。
	avatarContent = "data:image/png;base64,iVBORw0KGgo="
	avatarHash    = "e1e10747c2374f621aa59fefede6ef99dc6acdb41b267ab4af408d5529f89ea8"
	// goldenFingerprint 是录制这一批往返的那台桌面端自己的指纹：上行落库时
	// origin_fingerprint 记的就是它（决策 14）。
	goldenFingerprint = "fp-desktop-01"
	// otherFingerprint 是账号里另一台机器：冲突与合并的应答要指出被覆盖/被合并的
	// 那一版来自谁，R5 的「追回」记录靠它。
	otherFingerprint = "fp-desktop-02"
)

// syncMocks 是这一次录制的数据层。service 之上的每一层都是真的，只有这里是 mock。
type syncMocks struct {
	object       *mock_sync_repo.MockSyncObjectRepo
	state        *mock_sync_repo.MockSyncStateRepo
	avatar       *mock_sync_repo.MockSyncAvatarRepo
	localPath    *mock_sync_repo.MockSyncLocalPathRepo
	device       *mock_device_repo.MockDeviceRepo
	facts        *mock_device_facts_repo.MockDeviceFactsRepo
	runs         *mock_automation_repo.MockRunRepo
	inbox        *mock_automation_repo.MockInboxRepo
	webhook      *mock_automation_repo.MockWebhookRepo
	pluginUIFile *mock_plugin_ui_repo.MockFileRepo
	saves        *mock_agent_session_repo.MockSaveRepo
	savedList    *mock_agent_session_repo.MockCleanupRepo
	summaries    *mock_agent_session_repo.MockSummaryRepo
}

// authKind 决定这次请求带哪一份 Authorization。token 本身不进样本。
// 零值（不写这个字段）= 一份有效的桌面端 device JWT，绝大多数往返都是它。
type authKind int

const (
	// authExpired 一枚已过期的设备 access token：桌面端 access token 到期时真实会碰到的那条路。
	authExpired authKind = iota + 1
	// authBrowser 用 SessionAuth + CSRF 跑浏览器专属的引擎读取契约。
	authBrowser
)

// exchange 是一次要录的往返：怎么发、数据层给什么、期望落在哪条分支上。
type exchange struct {
	name   string
	method string
	// path 含 query，GET 的入参就在这里。
	path string
	// body 请求体原文；GET 留空。
	body string
	auth authKind
	// arrange 布置数据层。nil = 这次请求根本到不了 service（例如 401）。
	arrange func(m *syncMocks)
	// wantStatus / wantCode 是录制自检的判据：录下来的必须确实落在声明的这条分支上。
	// 少布置一个 mock 期望会让请求 500，这两行让它当场红，而不是把 500 录进样本。
	wantStatus int
	wantCode   int
	// version 非空时代替要发的同步版本，用来录「版本不同」的那一条。
	version string
}

// recorded 是一条样本的落盘形状。
//
// 只有响应体是不够的：状态码同样是契约的一部分（400 的业务错误、404 的头像缺失、401
// 的鉴权失败，桌面端的重试与刷新逻辑全看它），而 .json 文件名里塞状态码是有损的。
// 请求原样带上，样本因此自解释——不必回头翻生成器就知道这是打哪个端点、发了什么。
// 请求头**刻意不录**：Authorization 里的 JWT 每次都不同，录了样本就永远不可复现。
type recorded struct {
	Request  recordedRequest  `json:"request"`
	Response recordedResponse `json:"response"`
}

type recordedRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
	// Body 是发出去的原文；GET 没有请求体，键直接省略。
	Body json.RawMessage `json:"body,omitempty"`
}

type recordedResponse struct {
	Status int `json:"status"`
	// Body 是服务端写回的原始字节。用 json.RawMessage 承接，MarshalIndent 只重排缩进、
	// 不重排键序——录下来的键序就是服务端真实发出的键序（结构体按声明序，gin.H 按字典序）。
	Body json.RawMessage `json:"body"`
}

// goldenEncryptionKey 是 base64("0123456789abcdef0123456789abcdef")，只给录制用：供应商
// 那几行的 key 在库里是密文，真实 service 要解得开。密文每次都不同，但它进不了任何响应。
const goldenEncryptionKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

// sealedGoldenProvider 把供应商载荷里的 key 换成落库的样子，绑在录制账号与这个供应商上。
// 只在 arrange 里调用：那时 record 已经装好录制用的密钥。
func sealedGoldenProvider(syncID, payload string) string {
	out, err := providerkey.SealPayload(providerkey.Default(), providerkey.Ref{UserID: goldenUserID, SyncID: syncID}, payload)
	if err != nil {
		panic("seal golden provider fixture: " + err.Error())
	}
	return out
}

// goldenExchanges 列出全部要录的往返。
//
// 第一刀只覆盖 /v1/sync/*：它的载荷最复杂、桌面端镜像得最多，也最容易漂。其余端点组
// 之后照这个形状加即可。
func goldenExchanges() []exchange {
	return []exchange{
		// ---------- 上行：三种处置各录一条 ----------
		{
			// server 从未见过这个同步标识：正常受理，分配新版本号。omitempty 的那一批
			// （reason / overwritten_* / merged_*）在这条里全部缺席，这就是「干净的
			// accepted 长什么样」。
			name:   "sync-push-accepted",
			method: http.MethodPost,
			path:   "/v1/sync/push",
			body: `{"items":[{"kind":"project","sync_id":"` + projectSyncID + `",` +
				`"base_version":0,"updated_at":1700000000000,"payload":{"name":"Alpha","default_device_fingerprint":""}}]}`,
			arrange: func(m *syncMocks) {
				firstSyncDevice(m)
				m.object.EXPECT().FindMany(gomock.Any(), goldenUserID, []string{projectSyncID}).
					Return(map[string]*sync_entity.SyncObject{}, nil)
				m.state.EXPECT().NextVersion(gomock.Any(), goldenUserID, int64(1)).Return(int64(12), nil)
				m.object.EXPECT().CreateBatch(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// R4a/R5：基版本落后 → 判冲突。本次上行照常生效，应答带回被覆盖的版本、
			// 来源设备**和正文**——被覆盖的那一版只有 server 手上有，桌面端拿它落
			// 「被覆盖」记录。overwritten_payload 是整份样本里最要紧的一个字段。
			name:   "sync-push-conflict",
			method: http.MethodPost,
			path:   "/v1/sync/push",
			body: `{"items":[{"kind":"project","sync_id":"` + projectSyncID + `",` +
				`"base_version":8,"updated_at":1700000000000,"payload":{"name":"Alpha (本机改名)","default_device_fingerprint":""}}]}`,
			arrange: func(m *syncMocks) {
				firstSyncDevice(m)
				m.object.EXPECT().FindMany(gomock.Any(), goldenUserID, []string{projectSyncID}).
					Return(map[string]*sync_entity.SyncObject{projectSyncID: {
						ID: 31, UserID: goldenUserID, Kind: sync_entity.KindProject, SyncID: projectSyncID,
						Payload: `{"name":"Alpha (另一端改名)","default_device_fingerprint":""}`, Version: 11, OriginFingerprint: otherFingerprint,
					}}, nil)
				m.state.EXPECT().NextVersion(gomock.Any(), goldenUserID, int64(1)).Return(int64(12), nil)
				m.object.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// 单条被拒：类型不属于同步组。整批不受影响（整批拒会把桌面端的出站队列永久
			// 堵死），version 回 0 表示 server 上没有这一行。
			name:   "sync-push-rejected-kind",
			method: http.MethodPost,
			path:   "/v1/sync/push",
			body: `{"items":[{"kind":"chat_session","sync_id":"` + projectSyncID + `",` +
				`"base_version":0,"updated_at":1700000000000,"payload":{"title":"某次会话"}}]}`,
			arrange:    firstSyncDevice,
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// 单条被拒：载荷带了桌面端的本地自增 ID。守卫本身（syncwire.GuardPayload）
			// 与它的向量归共享 module，这里钉的是**本仓这一层**：HTTP 路径确实调了它，
			// 而且把拒绝落成单条 rejected + payload_rejected，不是整批失败。
			name:   "sync-push-rejected-payload",
			method: http.MethodPost,
			path:   "/v1/sync/push",
			body: `{"items":[{"kind":"agent","sync_id":"` + projectSyncID + `",` +
				`"base_version":0,"updated_at":1700000000000,"payload":{"memory_enabled":true,"engine":{"exec_constraint":{"mode":"any"}},"agent_backend_id":12}}]}`,
			arrange:    firstSyncDevice,
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// R4b：两端各为同一个（项目, agentred 指纹）建了一行，server 按 R4 合并成
			// 一行。落败那份的同步标识/版本/来源设备随应答回去，桌面端据此落 R5 记录。
			// merged_* 只有这条路径会出现。
			name:   "sync-push-location-merged",
			method: http.MethodPost,
			path:   "/v1/sync/push",
			body: `{"items":[{"kind":"project_location","sync_id":"` + locationSyncID + `",` +
				`"base_version":0,"updated_at":1700000000000,"scope_sync_id":"` + projectSyncID + `",` +
				`"agentred_fingerprint":"` + agentFingerpr + `","payload":{"configured":true}}]}`,
			arrange: func(m *syncMocks) {
				firstSyncDevice(m)
				m.object.EXPECT().FindMany(gomock.Any(), goldenUserID, []string{locationSyncID}).
					Return(map[string]*sync_entity.SyncObject{}, nil)
				// 两次取号：先给墓碑（较小的那个），胜者再取一个更大的——下行按版本升序，
				// 接收端先看到墓碑，自然键上不会有一瞬间两行存活。
				m.state.EXPECT().NextVersion(gomock.Any(), goldenUserID, int64(1)).Return(int64(20), nil)
				naturalKey := sync_repo.NaturalKey{
					Kind: sync_entity.KindProjectLocation, ScopeSyncID: projectSyncID, AgentredFingerprint: agentFingerpr,
				}
				m.object.EXPECT().FindLiveByNaturalKeys(
					gomock.Any(), goldenUserID, []sync_repo.NaturalKey{naturalKey},
				).Return(map[sync_repo.NaturalKey]*sync_entity.SyncObject{naturalKey: {
					ID: 33, UserID: goldenUserID, Kind: sync_entity.KindProjectLocation,
					SyncID: losingSyncID, ScopeSyncID: projectSyncID, AgentredFingerprint: agentFingerpr,
					Payload: `{"configured":true}`, Version: 9, OriginFingerprint: otherFingerprint,
				}}, nil)
				m.state.EXPECT().NextVersion(gomock.Any(), goldenUserID, int64(1)).Return(int64(21), nil)
				m.object.EXPECT().Tombstone(gomock.Any(), int64(33), int64(20), gomock.Any()).Return(int64(1), nil)
				m.object.EXPECT().CreateBatch(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// ---------- 上行：整批被拒的那一个码 ----------
		{
			// R6a：这台设备距上次「把增量消费干净」已超过墓碑保留窗口，上行一律被拒，
			// 它必须先拉一份全量快照。桌面端把这个码翻成 syncwire.ErrResyncRequired；
			// 不翻的话它跟网络抖动无从区分。
			//
			// LastSyncAt = 1（1970-01-01T00:00:00.001Z）让这条判定与当前时刻无关：
			// now - 1 恒大于 30 天。
			name:       "sync-push-resync-required",
			method:     http.MethodPost,
			path:       "/v1/sync/push",
			body:       `{"items":[{"kind":"project","sync_id":"` + projectSyncID + `","base_version":0}]}`,
			arrange:    staleSyncDevice,
			wantStatus: http.StatusBadRequest,
			wantCode:   code.SyncResyncRequired,
		},

		// ---------- 下行 ----------
		{
			// 增量一页：一条普通对象、一条带自然键的路径记录、一条墓碑。
			// scope_sync_id / agentred_fingerprint 带 omitempty，第一条里因此看不到它们
			// ——「这两个键可能整个消失」正是桌面端镜像必须知道的事。
			// has_more 为 true：这一页取满了 limit，还有下一页。
			name:   "sync-pull-page",
			method: http.MethodGet,
			path:   "/v1/sync/pull?cursor=10&limit=3",
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListSince(gomock.Any(), goldenUserID, int64(10), 3).Return(
					[]*sync_entity.SyncObject{
						{
							Kind: sync_entity.KindProject, SyncID: projectSyncID,
							Payload: `{"name":"Alpha"}`, Version: 11,
							SyncUpdatedAt: 1700000000000, OriginFingerprint: otherFingerprint,
						},
						{
							Kind: sync_entity.KindProjectLocation, SyncID: locationSyncID,
							ScopeSyncID: projectSyncID, AgentredFingerprint: agentFingerpr,
							Payload: `{"configured":true}`, Version: 12,
							SyncUpdatedAt: 1700000001000, OriginFingerprint: otherFingerprint,
						},
						// 墓碑：deleted=true，正文是空对象（落库时由 payloadOrEmptyObject 保证）。
						// R6 的删除就是靠这一行到达各端。
						{
							Kind: sync_entity.KindAgent, SyncID: losingSyncID,
							Payload: `{}`, Version: 13,
							SyncUpdatedAt: 1700000002000, OriginFingerprint: otherFingerprint,
							DeletedAt: 1700000002000,
						},
					}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// 消费干净的一页：items 是 `[]` 而不是 `null`（controller 用 make 建的切片），
			// next_cursor 原样退回请求里的游标。R6a 的 30 天窗口只在这一刻刷新。
			name:   "sync-pull-empty",
			method: http.MethodGet,
			path:   "/v1/sync/pull?cursor=40&limit=200",
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListSince(gomock.Any(), goldenUserID, int64(40), 200).
					Return([]*sync_entity.SyncObject{}, nil)
				m.state.EXPECT().CurrentVersion(gomock.Any(), goldenUserID).Return(int64(40), nil)
				m.state.EXPECT().TouchDeviceState(gomock.Any(), goldenUserID, goldenDeviceID, gomock.Any()).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// 游标超出账号版本序列的头：这段历史 server 不认识（库被重建，或换了一套自建
			// 服务端）。与 resync-required 的处置**相反**——那一条是「你的历史不全」，
			// 这一条是「server 的历史没了」，桌面端必须把本地行重新上行。
			name:   "sync-pull-cursor-unknown",
			method: http.MethodGet,
			path:   "/v1/sync/pull?cursor=999&limit=200",
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListSince(gomock.Any(), goldenUserID, int64(999), 200).
					Return([]*sync_entity.SyncObject{}, nil)
				m.state.EXPECT().CurrentVersion(gomock.Any(), goldenUserID).Return(int64(40), nil)
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   code.SyncCursorUnknown,
		},

		// ---------- 上报组：本机路径 ----------
		{
			// 整份快照上报。响应体没有任何字段，但 data 是 `{}` 而不是 `null`——
			// 空响应结构体也要序列化成一个对象，这就是空 data 的形状。
			name:   "sync-local-paths-accepted",
			method: http.MethodPost,
			path:   "/v1/sync/local-paths",
			body: `{"items":[{"project_sync_id":"` + projectSyncID + `",` +
				`"path":"/Users/someone/code/alpha"}]}`,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
					ID: goldenDeviceID, UserID: goldenUserID, Fingerprint: goldenFingerprint,
				}, nil)
				m.state.EXPECT().LockAccountSeq(gomock.Any(), goldenUserID).Return(nil)
				m.localPath.EXPECT().ReplaceSnapshot(
					gomock.Any(), goldenUserID, goldenDeviceID, gomock.Any()).Return(nil)
				m.object.EXPECT().ListByKinds(
					gomock.Any(), goldenUserID, []string{sync_entity.KindProject}).Return(nil, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// ---------- 头像 ----------
		{
			name:   "sync-avatar-put-accepted",
			method: http.MethodPost,
			path:   "/v1/sync/avatars",
			body: `{"content_hash":"` + avatarHash + `","content_type":"image/png",` +
				`"content":"` + avatarContent + `"}`,
			arrange: func(m *syncMocks) {
				m.avatar.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// 正文与声明的哈希不符：内容寻址的前提被破坏，直接拒。
			name:   "sync-avatar-put-hash-mismatch",
			method: http.MethodPost,
			path:   "/v1/sync/avatars",
			body: `{"content_hash":"0000000000000000000000000000000000000000000000000000000000000000",` +
				`"content_type":"image/png","content":"` + avatarContent + `"}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   code.SyncAvatarHashMismatch,
		},
		{
			name:   "sync-avatar-get-found",
			method: http.MethodGet,
			path:   "/v1/sync/avatars?content_hash=" + avatarHash,
			arrange: func(m *syncMocks) {
				m.avatar.EXPECT().Find(gomock.Any(), goldenUserID, avatarHash).Return(&sync_entity.SyncAvatar{
					UserID: goldenUserID, ContentHash: avatarHash,
					ContentType: "image/png", Content: avatarContent,
					Createtime: 1700000000000,
				}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// 账号下没有这个哈希：桌面端据此降级成占位字母头像，而不是无限重试。
			// 这是 /v1/sync/* 里唯一一个 404——错误信封的形状与 400 那几条一样，
			// 区别只在 HTTP 状态码，所以状态码必须是样本的一部分。
			name:   "sync-avatar-get-not-found",
			method: http.MethodGet,
			path:   "/v1/sync/avatars?content_hash=" + avatarHash,
			arrange: func(m *syncMocks) {
				m.avatar.EXPECT().Find(gomock.Any(), goldenUserID, avatarHash).Return(nil, nil)
			},
			wantStatus: http.StatusNotFound,
			wantCode:   code.SyncAvatarNotFound,
		},

		// ---------- 请求绑定：第三种错误信封 ----------
		{
			// 请求过不了 binding 校验。这是**镜像结构体漂了的客户端真正会看到的东西**：
			// 少发一个 binding:"required" 的字段，拿回的既不是业务码也不是鉴权码，而是
			// 这个 -1。
			//
			// 信封是第三种形状：cago 直接 gin.H 出 {"code":-1,"msg":…}，没有 data 键，
			// 而 msg 里用的是 **Go 字段名**（Items），不是 json 名（items）——想按字段名
			// 定位问题的消费方会扑空。这两点都不是本次改动引入的，样本只是把它们记下来。
			name:       "sync-push-invalid-request",
			method:     http.MethodPost,
			path:       "/v1/sync/push",
			body:       `{"items":[]}`,
			wantStatus: http.StatusBadRequest,
			wantCode:   -1,
		},

		// ---------- 鉴权：另一种错误信封 ----------
		{
			// access token 过期——桌面端每天都会碰到，碰到就去刷新。
			//
			// 这条录的形状与上面那几个业务错误**不一样**：DeviceJWT 中间件用 gin.H
			// 直接 abort，因此有一个 `"data": null` 键，而 service 抛的
			// httputils.Error 根本没有 data 键。同一批端点上并存两种错误信封，
			// 消费方不能假定 data 一定在（或一定不在）。
			name:       "sync-push-unauthorized-expired-token",
			method:     http.MethodPost,
			path:       "/v1/sync/push",
			body:       `{"items":[{"kind":"project","sync_id":"` + projectSyncID + `","base_version":0}]}`,
			auth:       authExpired,
			wantStatus: http.StatusUnauthorized,
			wantCode:   code.Unauthorized,
		},

		// 浏览器仅得到掩码后的供应商视图；API Key 即使存储在同步载荷中，也不能出现在
		// 这个 SessionAuth 响应。用实际引擎 service，而不是手写 controller 桩。
		{
			name:   "engine-providers-browser-list",
			method: http.MethodGet,
			path:   "/v1/engine/providers",
			auth:   authBrowser,
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, []string{sync_entity.KindLLMProvider}).
					Return([]*sync_entity.SyncObject{{
						Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
						Payload: sealedGoldenProvider("anthropic-main", `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-engine-secret","models":[],"reach":{"mode":"devices","devices":["`+agentFingerpr+`"]}}`),
					}}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// 引擎快照是共享契约 syncwire.EngineSnapshot（agentred 的 enginesnapshot 按它解）：
		// 供应商只有元数据与「谁能连到」——存着的 api_key 绝不出现在响应里——引擎配置整份
		// 带 config（含 ACP 启动身份），CLI 路径只有这台设备的（另一台的不随本次响应泄漏），
		// 成员一节带每人**生效**的引擎配置与存着的覆盖（规格 2026-12-10）。
		{
			name:   "engine-snapshot-device",
			method: http.MethodGet,
			path:   "/v1/engine/snapshot",
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
					ID: goldenDeviceID, UserID: goldenUserID, Fingerprint: agentFingerpr,
					Status: consts.ACTIVE,
				}, nil)
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, []string{
					sync_entity.KindLLMProvider, syncwire.KindEngineProfile, syncwire.KindDeviceCLIPath,
					sync_entity.KindAgent, sync_entity.KindDepartment, sync_entity.KindPlugin,
				}).Return([]*sync_entity.SyncObject{
					{Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: sealedGoldenProvider("anthropic-main", `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-engine-secret","default_model_key":"m1","models":[{"model_key":"m1","model_id":"claude-sonnet","name":"Sonnet","enabled":true},{"model_key":"m2","model_id":"deepseek-r1","name":"R1","enabled":true,"text_only":true}],"reach":{"mode":"devices","devices":["`+agentFingerpr+`"]}}`)},
					{Kind: syncwire.KindEngineProfile, SyncID: "profile-1", Payload: `{"type":"acp","name":"ACP","provider_key":"","model_key":"","env_json":"","reasoning_effort":"","config":{"acpCommand":"/opt/acp/agent","acpArgs":["serve","--stdio"]},"account_default":true}`},
					{Kind: syncwire.KindEngineProfile, SyncID: "profile-2", Payload: `{"type":"claudecode","name":"Claude Code","provider_key":"anthropic-main","model_key":"m1","env_json":"","reasoning_effort":"high","config":{}}`},
					{Kind: syncwire.KindDeviceCLIPath, SyncID: "cli-1", ScopeSyncID: "claudecode", AgentredFingerprint: agentFingerpr, Payload: `{"cli_path":"/usr/local/bin/claude"}`},
					{Kind: syncwire.KindDeviceCLIPath, SyncID: "cli-2", ScopeSyncID: "claudecode", AgentredFingerprint: "other-fingerprint", Payload: `{"cli_path":"/opt/claude"}`},
					{Kind: sync_entity.KindDepartment, SyncID: "dept-1", Payload: `{"name":"工程","default_engine_profile_sync_id":"profile-2"}`},
					{Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: `{"name":"前端","department_sync_id":"dept-1","engine":{"exec_constraint":{"mode":"any"},"model_override":{"source":"provider","provider_key":"anthropic-main","model_key":"m1"},"reasoning_effort_override":"high"}}`},
					{Kind: sync_entity.KindPlugin, SyncID: "plug-1", Payload: `{"key":"github","name":"GitHub","version":"1.0.0","enabled":true,"source":{"type":"remote","url":"https://mcp.example/github"},"manifest":{"servers":[{"name":"main","type":"http","url":"https://mcp.example/github","header_keys":["Authorization"]}],"config":[{"key":"API_BASE","secret":false},{"key":"TOKEN","secret":true}]},"config":{"API_BASE":"https://api.github.com"},"placement":{"mode":"session"},"tool_modes":{"list_issues":"allow"},"agent_sync_ids":["agent-1"]}`},
				}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// 供应商租约（syncwire.PathProviderLease，agentred 的 leases 客户端按它发、按
		// syncwire.LeaseResponse 解）：哪台设备由凭据决定，库里那一行是本账号仍在用的 agentred、
		// 在供应商「谁能连到」之内，于是拿到 key、端点与到期时刻（录制时钟钉死在
		// goldenLeaseNow，到期 = 它 + 30 分钟）。key 是一眼假的字面量。
		{
			name:   "engine-lease-issued",
			method: http.MethodPost,
			path:   syncwire.PathProviderLease,
			body:   `{"provider_key":"anthropic-main","purpose":"turn"}`,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
					ID: goldenDeviceID, UserID: goldenUserID, Fingerprint: agentFingerpr,
					Kind: device_entity.KindAgentred, Status: consts.ACTIVE,
				}, nil)
				m.object.EXPECT().Find(gomock.Any(), goldenUserID, "anthropic-main").Return(&sync_entity.SyncObject{
					UserID: goldenUserID, Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main",
					Payload: sealedGoldenProvider("anthropic-main", `{"name":"Anthropic","type":"anthropic","base_url":"https://api.anthropic.com","api_key":"sk-golden-fake-lease-key","enabled":true,"models":[],"reach":{"mode":"devices","devices":["`+agentFingerpr+`"]}}`),
				}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 拒绝的形状：凭据有效、但库里这台不是 agentred（桌面端经账号同步拿 key）——403 的错误
		// 信封，没有 data、更没有 key。agentred 对任何非 2xx 一律按「拿不到租约」处理。
		{
			name:   "engine-lease-device-not-allowed",
			method: http.MethodPost,
			path:   syncwire.PathProviderLease,
			body:   `{"provider_key":"anthropic-main","purpose":"turn"}`,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
					ID: goldenDeviceID, UserID: goldenUserID, Fingerprint: goldenFingerprint,
					Kind: device_entity.KindDesktop, Status: consts.ACTIVE,
				}, nil)
			},
			wantStatus: http.StatusForbidden,
			wantCode:   code.EngineLeaseDeviceNotAllowed,
		},

		// 设备情况上报（syncwire.PathDeviceFacts）：请求体就是一份 DeviceFactsReport，
		// 哪台设备由凭据决定；应答是一个空 data 的成功信封。桌面端与 agentred 的上传器
		// 只读 code。
		{
			name:   "device-facts-report-accepted",
			method: http.MethodPost,
			path:   syncwire.PathDeviceFacts,
			body:   goldenFactsReport,
			arrange: func(m *syncMocks) {
				m.facts.EXPECT().FindByDevice(gomock.Any(), goldenDeviceID).Return(nil, nil)
				m.facts.EXPECT().Upsert(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// 读账号下全部设备的最后一次上报（syncwire.PathDeviceFactsList）：上报过的设备带
		// reported_at（server 收到的时刻）与整份 report；没上报过的那台 reported=false、
		// 没有 reported_at 键、report 是 null；cli 设备不在列。
		{
			name:   "device-facts-list-device",
			method: http.MethodGet,
			path:   syncwire.PathDeviceFactsList,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().ListByUser(gomock.Any(), goldenUserID).Return([]*device_entity.Device{
					{ID: goldenDeviceID, UserID: goldenUserID, Kind: device_entity.KindDesktop, Fingerprint: goldenFingerprint, Name: "mac", Status: consts.ACTIVE},
					{ID: 3, UserID: goldenUserID, Kind: device_entity.KindAgentred, Fingerprint: agentFingerpr, Name: "nuc", Status: consts.ACTIVE},
					{ID: 4, UserID: goldenUserID, Kind: device_entity.KindCLI, Fingerprint: "fp-cli-01", Status: consts.ACTIVE},
				}, nil)
				m.facts.EXPECT().ListByUser(gomock.Any(), goldenUserID).Return([]*device_facts_entity.DeviceFacts{
					{UserID: goldenUserID, DeviceID: goldenDeviceID, Report: goldenFactsReport, ReportedAt: goldenFactsReportedAt},
				}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// 读一台设备的最后一次上报（syncwire.PathDeviceFactsOf）：还没上报过。
		{
			name:   "device-facts-of-not-reported",
			method: http.MethodGet,
			path:   syncwire.PathDeviceFactsOf(3),
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), int64(3)).Return(&device_entity.Device{
					ID: 3, UserID: goldenUserID, Kind: device_entity.KindAgentred, Fingerprint: agentFingerpr, Status: consts.ACTIVE,
				}, nil)
				m.facts.EXPECT().FindByDevice(gomock.Any(), int64(3)).Return(nil, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// 设置 › 设备（控制台）：账号设备顺序——有 device_pref 的按 sort_order、其余按创建顺序
		// 接在后面——与各自的标签；cli 设备不在列，没有偏好的设备 labels 是 []。
		{
			name:   "engine-device-prefs-browser-list",
			method: http.MethodGet,
			path:   "/v1/engine/device-prefs",
			auth:   authBrowser,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().ListByUser(gomock.Any(), goldenUserID).Return([]*device_entity.Device{
					{ID: goldenDeviceID, UserID: goldenUserID, Kind: device_entity.KindDesktop, Fingerprint: goldenFingerprint, Name: "mac", Status: consts.ACTIVE},
					{ID: 3, UserID: goldenUserID, Kind: device_entity.KindAgentred, Fingerprint: agentFingerpr, Name: "nuc", Status: consts.ACTIVE},
					{ID: 4, UserID: goldenUserID, Kind: device_entity.KindCLI, Fingerprint: "fp-cli-01", Status: consts.ACTIVE},
				}, nil)
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, []string{syncwire.KindDevicePref}).Return([]*sync_entity.SyncObject{
					{ID: 2, Kind: syncwire.KindDevicePref, SyncID: "pref-2", AgentredFingerprint: agentFingerpr, Payload: `{"labels":["gpu"],"sort_order":0}`},
				}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// 派发计划（agrctl 账号模式 agentre internal/pkg/ctlaccount 按它解，控制台也读它）：
		// 共享派发函数对每台参与设备的判定。这一条手动指定了 agentred、换用了一份引擎配置、
		// 带项目：agentred 通过（reason.code 为空串、labels 是 []），选中它并带上项目在它上面的
		// cwd 与引擎配置同步标识；桌面端那台 Agentre 没开（app_not_running）；cli 设备不在列。
		{
			name:   "workspace-dispatch-target",
			method: http.MethodGet,
			path: "/v1/workspace/dispatch-target?agent_sync_id=agent-1&project_sync_id=" + projectSyncID +
				"&device=" + agentFingerpr + "&engine_sync_id=profile-2",
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
					{Kind: sync_entity.KindAgent, SyncID: "agent-1", Payload: `{"name":"Eva","engine":{"engine_profile_sync_id":"profile-1","exec_constraint":{"mode":"any"}}}`},
					{Kind: syncwire.KindEngineProfile, SyncID: "profile-1", Payload: `{"type":"codex","name":"Codex","account_default":true}`},
					{Kind: syncwire.KindEngineProfile, SyncID: "profile-2", Payload: `{"type":"claudecode","name":"Claude Code","provider_key":"anthropic-main"}`},
					{Kind: sync_entity.KindLLMProvider, SyncID: "anthropic-main", Payload: sealedGoldenProvider("anthropic-main", `{"name":"Anthropic","api_key":"sk-engine-secret","enabled":true,"reach":{"mode":"any"}}`)},
					{ID: 1, Kind: syncwire.KindDevicePref, SyncID: "pref-1", AgentredFingerprint: goldenFingerprint, Payload: `{"labels":["home"],"sort_order":0}`},
					{ID: 2, Kind: syncwire.KindDevicePref, SyncID: "pref-2", AgentredFingerprint: agentFingerpr, Payload: `{"labels":[],"sort_order":1}`},
					{Kind: sync_entity.KindProject, SyncID: projectSyncID, Payload: `{"name":"agentre"}`},
					{Kind: sync_entity.KindProjectLocation, SyncID: locationSyncID, ScopeSyncID: projectSyncID, AgentredFingerprint: agentFingerpr, Payload: `{"path":"/srv/agentre"}`},
				}, nil)
				m.device.EXPECT().ListByUser(gomock.Any(), goldenUserID).Return([]*device_entity.Device{
					{ID: goldenDeviceID, UserID: goldenUserID, Kind: device_entity.KindDesktop, Fingerprint: goldenFingerprint, Name: "mac", LastSeenAt: 1700000000000, Status: consts.ACTIVE},
					{ID: 3, UserID: goldenUserID, Kind: device_entity.KindAgentred, Fingerprint: agentFingerpr, Name: "nuc", Status: consts.ACTIVE},
					{ID: 4, UserID: goldenUserID, Kind: device_entity.KindCLI, Fingerprint: "fp-cli-01", Status: consts.ACTIVE},
				}, nil)
				m.facts.EXPECT().ListByUser(gomock.Any(), goldenUserID).Return([]*device_facts_entity.DeviceFacts{
					{UserID: goldenUserID, DeviceID: 3, Report: goldenFactsReport, ReportedAt: goldenFactsReportedAt},
				}, nil)
				m.localPath.EXPECT().ListByDevice(gomock.Any(), goldenUserID, goldenDeviceID).Return(nil, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// ---------- 自动化运行记录 ----------
		//
		// 执行设备上报一批记录：请求体就是契约里的 AutomationRunsRequest，哪台设备由凭据
		// 决定；应答只带落库的 run_uid 与「server 上已经没那条自动化」的 run_uid。
		{
			name:   "automation-runs-report-accepted",
			method: http.MethodPost,
			path:   syncwire.PathAutomationRuns,
			body:   goldenRunsReportBody,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
					ID: goldenDeviceID, UserID: goldenUserID, Kind: device_entity.KindDesktop,
					Fingerprint: goldenFingerprint, Status: consts.ACTIVE,
				}, nil)
				m.object.EXPECT().FindMany(gomock.Any(), goldenUserID, []string{goldenAutomationSyncID}).
					Return(map[string]*sync_entity.SyncObject{goldenAutomationSyncID: {
						Kind: sync_entity.KindAutomation, SyncID: goldenAutomationSyncID, Payload: goldenAutomationBody,
					}}, nil)
				m.runs.EXPECT().Reporter(gomock.Any(), goldenUserID, goldenRunUID).Return("", false, nil)
				m.runs.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
				m.runs.EXPECT().Trim(gomock.Any(), goldenUserID, goldenAutomationSyncID,
					syncwire.AutomationRunsKeptPerAutomation).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 自动化已经在 server 上不存在（还没同步上来或已删除）：不落库，把它交回 gone，
		// 客户端据此停止再上报这些记录。
		{
			name:   "automation-runs-report-gone",
			method: http.MethodPost,
			path:   syncwire.PathAutomationRuns,
			body:   goldenRunsReportBody,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
					ID: goldenDeviceID, UserID: goldenUserID, Kind: device_entity.KindDesktop,
					Fingerprint: goldenFingerprint, Status: consts.ACTIVE,
				}, nil)
				m.object.EXPECT().FindMany(gomock.Any(), goldenUserID, []string{goldenAutomationSyncID}).
					Return(map[string]*sync_entity.SyncObject{}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 这条 run_uid 已经落库在那台设备名下，现在另一台桌面端报同一 uid：不覆盖，把它交回
		// gone。不能答 403——桌面端把 403 当成登录问题，会停住整轮并永远重试这一条；而执行
		// 设备本来就能被账号里任一台桌面端改掉，拒绝别的桌面端保护不了任何东西。
		{
			name:   "automation-runs-report-owned-by-another-device",
			method: http.MethodPost,
			path:   syncwire.PathAutomationRuns,
			body:   goldenRunsReportBody,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
					ID: goldenDeviceID, UserID: goldenUserID, Kind: device_entity.KindDesktop,
					Fingerprint: otherFingerprint, Status: consts.ACTIVE,
				}, nil)
				m.object.EXPECT().FindMany(gomock.Any(), goldenUserID, []string{goldenAutomationSyncID}).
					Return(map[string]*sync_entity.SyncObject{goldenAutomationSyncID: {
						Kind: sync_entity.KindAutomation, SyncID: goldenAutomationSyncID, Payload: goldenAutomationBody,
					}}, nil)
				m.runs.EXPECT().Reporter(gomock.Any(), goldenUserID, goldenRunUID).Return(goldenFingerprint, true, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 读一条自动化的记录：新的在前。两条记录覆盖「有会话的完成」与「没有会话的跳过」
		// 两种形状（会话那几格是空串，不是被省略的键）。
		{
			name:   "automation-runs-list",
			method: http.MethodGet,
			path:   syncwire.PathAutomationRuns + "?automation_sync_id=" + goldenAutomationSyncID + "&limit=20",
			arrange: func(m *syncMocks) {
				m.object.EXPECT().Find(gomock.Any(), goldenUserID, goldenAutomationSyncID).Return(&sync_entity.SyncObject{
					Kind: sync_entity.KindAutomation, SyncID: goldenAutomationSyncID, Payload: goldenAutomationBody,
				}, nil)
				m.runs.EXPECT().List(gomock.Any(), goldenUserID, goldenAutomationSyncID, 20).Return(
					[]*automation_entity.Run{
						{
							UserID: goldenUserID, RunUID: goldenRunUID, AutomationSyncID: goldenAutomationSyncID,
							Revision: 3, RunStatus: automation_entity.RunStatusCompleted,
							TriggerSource: automation_entity.TriggerSchedule,
							FiredAt:       1700000000000, StartedAt: 1700000001000, FinishedAt: 1700000008000,
							DurationMs: 7000, ItemCount: 1,
							ItemsJSON:      `[{"title":"PR #41","dedupe_key":"gh-41"}]`,
							Prompt:         "review these\n- PR #41",
							ConversationID: goldenRunConversation, SessionTitle: "review · 12-14",
							SessionDeviceFingerprint: otherFingerprint, SessionDeviceName: "nuc",
						},
						{
							UserID: goldenUserID, RunUID: "01JZ7W2A8KZ4R5T6Y7U8I9O0R0", AutomationSyncID: goldenAutomationSyncID,
							Revision: 1, RunStatus: automation_entity.RunStatusSkipped,
							TriggerSource: automation_entity.TriggerSchedule,
							FiredAt:       1699999990000, DurationMs: 0,
							ItemsJSON: "[]", Reason: "上一个会话还在跑",
						},
					}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 每条自动化最近一次运行：列表页按它着色，一条已删除的自动化不在应答里。
		{
			name:   "automation-last-runs",
			method: http.MethodGet,
			path:   syncwire.PathAutomationLastRuns,
			arrange: func(m *syncMocks) {
				m.runs.EXPECT().LastPerAutomation(gomock.Any(), goldenUserID).Return([]*automation_entity.Run{
					{AutomationSyncID: goldenAutomationSyncID, RunStatus: automation_entity.RunStatusRunning, FiredAt: 1700000000000},
					{AutomationSyncID: "01JZ7W2A8KZ4R5T6Y7U8I9O0P5", RunStatus: automation_entity.RunStatusFailed, FiredAt: 1699999990000},
				}, nil)
				m.object.EXPECT().FindMany(gomock.Any(), goldenUserID, gomock.Any()).Return(
					map[string]*sync_entity.SyncObject{
						goldenAutomationSyncID: {Kind: sync_entity.KindAutomation, SyncID: goldenAutomationSyncID, Payload: goldenAutomationBody},
						"01JZ7W2A8KZ4R5T6Y7U8I9O0P5": {
							Kind: sync_entity.KindAutomation, SyncID: "01JZ7W2A8KZ4R5T6Y7U8I9O0P5",
							Payload: goldenAutomationBody, DeletedAt: 1700000005000,
						},
					}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// ---------- 自动化触发收件箱 ----------
		//
		// 认领：一台桌面端取走自己是执行设备的那些自动化里最老的事件。请求体只有条数；
		// 哪台设备由凭据决定。应答里的事件正文与请求头就是当初存下来的那一份（JSON 保留
		// 结构，空正文是 null）。
		{
			name:   "automation-inbox-claim",
			method: http.MethodPost,
			path:   syncwire.PathAutomationInboxClaim,
			body:   `{"limit":10}`,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
					ID: goldenDeviceID, UserID: goldenUserID, Kind: device_entity.KindDesktop,
					Fingerprint: goldenFingerprint, Status: consts.ACTIVE,
				}, nil)
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, []string{sync_entity.KindAutomation}).
					Return([]*sync_entity.SyncObject{{
						Kind: sync_entity.KindAutomation, SyncID: goldenAutomationSyncID, Payload: goldenAutomationBody,
					}}, nil)
				m.inbox.EXPECT().Claim(gomock.Any(), goldenUserID, []string{goldenAutomationSyncID},
					goldenFingerprint, gomock.Any(), 10).Return([]*automation_entity.InboxEvent{
					{
						UserID: goldenUserID, EventID: goldenEventID, AutomationSyncID: goldenAutomationSyncID,
						Source: syncwire.AutomationEventSourceWebhook, ReceivedAt: 1700000000000,
						HeadersJSON: `{"X-GitHub-Event":"pull_request"}`,
						BodyJSON:    `{"action":"opened"}`,
					},
				}, true, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 确认：确认即删除，应答是空 data。未知 / 别人的 / 已处理过的 id 同样回成功。
		{
			name:   "automation-inbox-ack",
			method: http.MethodPost,
			path:   syncwire.PathAutomationInboxAck,
			body:   `{"event_ids":["` + goldenEventID + `"]}`,
			arrange: func(m *syncMocks) {
				m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
					ID: goldenDeviceID, UserID: goldenUserID, Kind: device_entity.KindDesktop,
					Fingerprint: goldenFingerprint, Status: consts.ACTIVE,
				}, nil)
				m.inbox.EXPECT().Ack(gomock.Any(), goldenUserID, goldenFingerprint,
					[]string{goldenEventID}).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// ---------- 网页控制台的自动化定义 ----------
		//
		// 列表与详情：密钥环境变量只回键与「是否密钥」，值一个字节都不出现；引用全是同步标识
		// 与设备指纹。这两条是下一步网页控制台直接消费的形状。
		{
			name:   "workspace-automations-list",
			method: http.MethodGet,
			path:   "/v1/workspace/automations",
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, []string{sync_entity.KindAutomation}).
					Return([]*sync_entity.SyncObject{goldenWorkspaceAutomation()}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			name:   "workspace-automations-detail",
			method: http.MethodGet,
			path:   "/v1/workspace/automations/detail?sync_id=" + goldenAutomationSyncID,
			arrange: func(m *syncMocks) {
				m.object.EXPECT().Find(gomock.Any(), goldenUserID, goldenAutomationSyncID).
					Return(goldenWorkspaceAutomation(), nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// ---------- 自动化 Webhook 管理 ----------
		//
		// 查看 / 首次开启：第一次调用就生成地址（时钟与 token 生成器在录制时都钉死了）。
		// 应答里只有地址与「设没设签名密钥」——密钥本身从不下发。
		{
			name:   "automation-webhook-open",
			method: http.MethodPost,
			path:   syncwire.PathAutomationWebhook,
			body:   `{"automation_sync_id":"` + goldenAutomationSyncID + `"}`,
			arrange: func(m *syncMocks) {
				m.object.EXPECT().Find(gomock.Any(), goldenUserID, goldenAutomationSyncID).
					Return(goldenWebhookObject(), nil)
				m.webhook.EXPECT().Find(gomock.Any(), goldenUserID, goldenAutomationSyncID).Return(nil, nil)
				m.webhook.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 设置签名密钥：只存密文，应答里 has_secret 翻成 true，密钥一个字节都不回显。
		{
			name:   "automation-webhook-secret",
			method: http.MethodPost,
			path:   syncwire.PathAutomationWebhookSecret,
			body: `{"automation_sync_id":"` + goldenAutomationSyncID + `","secret":"` +
				goldenWebhookSecret + `"}`,
			arrange: func(m *syncMocks) {
				m.object.EXPECT().Find(gomock.Any(), goldenUserID, goldenAutomationSyncID).
					Return(goldenWebhookObject(), nil)
				m.webhook.EXPECT().Find(gomock.Any(), goldenUserID, goldenAutomationSyncID).
					Return(goldenWebhookRow(), nil)
				m.webhook.EXPECT().SetSecret(gomock.Any(), goldenUserID, goldenAutomationSyncID,
					gomock.Any(), goldenWebhookNowMs).Return(true, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// POST /v1/automations/run 没有样本：它的应答里有一个每次新生成的 ULID 事件标识，
		// 逐字节的样本永远不可复现。形状由 automation_ctr 的控制器测试与桌面端的假 server
		// 覆盖，这里只守确定性端点。

		// 同步契约版本不同：426 + 专用业务码，data 写明两端版本。这条请求根本到不了
		// service，所以 arrange 为空。
		{
			name:       "sync-pull-version-mismatch",
			method:     http.MethodGet,
			path:       "/v1/sync/pull?cursor=10&limit=3",
			version:    otherContractVersion,
			wantStatus: http.StatusUpgradeRequired,
			wantCode:   syncwire.CodeVersionMismatch,
		},

		// healthz：同步契约版本不依赖库或 Redis，二者都在时也必须原样报出。
		{
			name:       "healthz",
			method:     http.MethodGet,
			path:       "/v1/healthz",
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// 自定义市场来源目录：server 按账号同步标识查找记录并经安全拉取器返回目录。
		{
			name:   "market-source-catalog",
			method: http.MethodGet,
			path:   "/v1/market/sources/" + goldenMarketSourceSyncID,
			auth:   authBrowser,
			arrange: func(m *syncMocks) {
				m.object.EXPECT().Find(gomock.Any(), goldenUserID, goldenMarketSourceSyncID).
					Return(goldenMarketSourceObject(), nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},

		// 带界面插件的预览：真实的取回与清单核对，来源是本机的 TLS 服务。
		{
			// 预览只下载与核对，数据层只读一次别的插件的接管内容，不写。
			name:    "plugin-preview",
			method:  http.MethodPost,
			path:    syncwire.PathPluginPreview,
			body:    goldenPluginRequest(goldenPluginArchive(true)),
			version: syncwire.ContractVersion,
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, []string{sync_entity.KindPlugin}).
					Return([]*sync_entity.SyncObject{goldenClaimingPlugin("01JZ7W2A8KZ4R5T6Y7U8PLUG02", "other-chart", 14, true, goldenPluginNowMs-1000)}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// 清单不合法时 data 指出是哪一项。
			name:       "plugin-preview-manifest-invalid",
			method:     http.MethodPost,
			path:       syncwire.PathPluginPreview,
			body:       goldenPluginRequest(goldenPluginArchive(false)),
			version:    syncwire.ContractVersion,
			wantStatus: http.StatusBadRequest,
			wantCode:   code.PluginManifestInvalid,
		},
		{
			// 确认安装：核对预览钉下的来源与文件哈希、落盘界面文件并写入同步对象。
			name:    "plugin-install",
			method:  http.MethodPost,
			path:    syncwire.PathPluginInstall,
			body:    goldenPluginInstallRequest(goldenPluginArchive(true), false),
			version: syncwire.ContractVersion,
			arrange: func(m *syncMocks) {
				m.pluginUIFile.EXPECT().FindBatch(gomock.Any(), goldenUserID, gomock.Any()).
					Return(map[string]*plugin_ui_entity.PluginUIFile{}, nil)
				m.pluginUIFile.EXPECT().SumSizeByUser(gomock.Any(), goldenUserID).Return(int64(0), nil)
				m.pluginUIFile.EXPECT().Create(gomock.Any(), gomock.Any()).Times(2).Return(nil)
				m.state.EXPECT().LockAccountSeq(gomock.Any(), goldenUserID).Return(nil)
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, []string{sync_entity.KindPlugin}).Return(nil, nil).Times(2)
				m.state.EXPECT().NextVersion(gomock.Any(), goldenUserID, int64(1)).Return(int64(15), nil)
				m.object.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// 确认安装时文件哈希与重新取回的结果不一致：答 PluginPreviewStale，什么都不写。
			name:       "plugin-install-stale",
			method:     http.MethodPost,
			path:       syncwire.PathPluginInstall,
			body:       goldenPluginInstallRequest(goldenPluginArchive(true), true),
			version:    syncwire.ContractVersion,
			wantStatus: http.StatusBadRequest,
			wantCode:   code.PluginPreviewStale,
		},
		{
			// 启用：只写这一条插件，应答是它新的版本号；内容原来由另一个插件显示也一样。
			name:    "plugin-enable",
			method:  http.MethodPost,
			path:    syncwire.PathPluginEnable,
			body:    `{"sync_id":"` + goldenPluginSyncID + `"}`,
			version: syncwire.ContractVersion,
			arrange: func(m *syncMocks) {
				self := goldenClaimingPlugin(goldenPluginSyncID, "demo-chart", 13, false, 0)
				m.state.EXPECT().LockAccountSeq(gomock.Any(), goldenUserID).Return(nil)
				m.object.EXPECT().FindForUpdate(gomock.Any(), goldenUserID, goldenPluginSyncID).Return(self, nil)
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, []string{sync_entity.KindPlugin}).
					Return([]*sync_entity.SyncObject{self, goldenClaimingPlugin("01JZ7W2A8KZ4R5T6Y7U8PLUG02", "other-chart", 14, true, goldenPluginNowMs-1000)}, nil)
				m.state.EXPECT().NextVersion(gomock.Any(), goldenUserID, int64(1)).Return(int64(15), nil)
				m.object.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			// 启用中的界面插件清单：每个只带此刻由它显示的内容；停用的不列。
			name:    "plugin-ui-list",
			method:  http.MethodGet,
			path:    syncwire.PathPluginUIs,
			version: syncwire.ContractVersion,
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, []string{sync_entity.KindPlugin}).Return([]*sync_entity.SyncObject{
					{
						UserID: goldenUserID, Kind: sync_entity.KindPlugin, SyncID: goldenPluginSyncID, Version: 15,
						Payload: `{"key":"demo-chart","name":"Demo Chart","version":"1.2.0","enabled":true,` +
							`"source":{"type":"index","url":"https://example.com/index.json"},` +
							`"manifest":{"ui":{"api":1,"entry":{"path":"ui/index.html","sha256":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08","size":15},` +
							`"claims":[{"placement":"fence","name":"demo"},{"placement":"tag","name":"demo-chart"}],"actions":["expand"]}},` +
							`"placement":{"mode":"session"}}`,
					},
					{
						UserID: goldenUserID, Kind: sync_entity.KindPlugin, SyncID: "01JZ7W2A8KZ4R5T6Y7U8PLUG02", Version: 16,
						Payload: `{"key":"disabled-chart","name":"Disabled","version":"1.0.0","enabled":false,` +
							`"source":{"type":"index","url":"https://example.com/index.json"},` +
							`"manifest":{"ui":{"api":1,"entry":{"path":"ui/index.html","sha256":"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08","size":15},` +
							`"claims":[{"placement":"tag","name":"disabled-chart"}]}},"placement":{"mode":"session"}}`,
					},
					goldenClaimingPlugin("01JZ7W2A8KZ4R5T6Y7U8PLUG03", "other-chart", 17, true, goldenPluginNowMs),
				}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 控制台关联窗：一条会话关联的任务。任务只有标识、标题与阶段，会话的目录与本机编号
		// 不出现。
		{
			name:   "workspace-session-issues-list",
			method: http.MethodGet,
			path:   "/v1/workspace/session-issues?conversation_id=" + goldenRunConversation,
			auth:   authBrowser,
			arrange: func(m *syncMocks) {
				m.saves.EXPECT().FindByIdentity(gomock.Any(), goldenUserID, goldenRunConversation).
					Return(&agent_session_entity.SessionSave{UserID: goldenUserID, ConversationID: goldenRunConversation}, nil)
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
					{Kind: sync_entity.KindIssue, SyncID: "01JZ7W2A8KZ4R5T6Y7U8ISSU01", Payload: `{"title":"Fix login flow","stage":"doing"}`},
					{Kind: syncwire.KindSessionIssueLink, SyncID: "01JZ7W2A8KZ4R5T6Y7U8LINK01",
						Payload: `{"conversation_id":"` + goldenRunConversation + `","issue_sync_id":"01JZ7W2A8KZ4R5T6Y7U8ISSU01"}`},
				}, nil)
				m.savedList.EXPECT().ListSavedByConversationIDs(gomock.Any(), goldenUserID, gomock.Any()).Return(nil, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 控制台关联窗的另外三组。对方没有保存在账号里时不带 conversation_id 与 title；库里那几行
		// 带着会话目录，响应里没有。
		{
			name:   "workspace-session-relations",
			method: http.MethodGet,
			path:   "/v1/workspace/session-relations?conversation_id=" + goldenRunConversation,
			auth:   authBrowser,
			arrange: func(m *syncMocks) {
				const boss, peer = "0190d3a1-0000-7000-8000-00000000b055", "0190d3a1-0000-7000-8000-00000000beef"
				payload := func(dispatcher, dispatched, status string, finished int64) string {
					return fmt.Sprintf(`{"dispatcher_conversation_id":%q,"dispatched_conversation_id":%q,"method":"agrctl_send",`+
						`"isolated":false,"status":%q,"started_at":1700000000000,"finished_at":%d}`, dispatcher, dispatched, status, finished)
				}
				m.object.EXPECT().ListSessionDispatches(gomock.Any(), goldenUserID, goldenRunConversation).Return([]*sync_entity.SyncObject{
					{SyncID: "01JZ7W2A8KZ4R5T6Y7U8DISP01", Payload: payload(boss, goldenRunConversation, "completed", 1700000090000)},
					{SyncID: "01JZ7W2A8KZ4R5T6Y7U8DISP02", Payload: payload(goldenRunConversation, "", "failed", 1700000005000)},
				}, nil)
				m.savedList.EXPECT().ListSavedByConversationIDs(gomock.Any(), goldenUserID, gomock.Any()).
					Return([]*agent_session_entity.SessionSummary{
						{ConversationID: goldenRunConversation, MachineFingerprint: "fp-1", Cwd: "/srv/secret-dir"},
						{ConversationID: boss, Title: "Plan the release", AgentSyncID: "01JZ7W2A8KZ4R5T6Y7U8AGNT01"},
					}, nil)
				m.summaries.EXPECT().ListSummariesPage(gomock.Any(), gomock.Any()).Return([]*agent_session_entity.SessionSummary{
					{ConversationID: peer, Title: "Fix login flow", Cwd: "/srv/secret-dir", WaitingForInput: true},
				}, nil)
				m.object.EXPECT().FindMany(gomock.Any(), goldenUserID, gomock.Any()).Return(map[string]*sync_entity.SyncObject{
					"01JZ7W2A8KZ4R5T6Y7U8AGNT01": {Kind: sync_entity.KindAgent, Payload: `{"name":"Planner"}`},
				}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		// 控制台审阅：列表（浏览器会话）、详情、提交「需修改」并返回 delivery。
		{
			name:   "reviews-list-browser",
			method: http.MethodGet,
			path:   "/v1/reviews",
			auth:   authBrowser,
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
					{
						ID: 1, UserID: goldenUserID, Kind: sync_entity.KindReview,
						SyncID: "01JZ7W2A8KZ4R5T6Y7U8REVW01", Version: 11,
						Payload: `{"project_sync_id":"` + projectSyncID + `","title":"Fix login flow","source_branch":"feat/login","base_branch":"main","origin_kind":"session","origin_agent_sync_id":"agent-1","origin_conversation":"conv-origin-1","origin_device_fingerprint":"` + goldenFingerprint + `","reviewers":[{"kind":"user"}],"host_kind":"server","status":"pending","round":1,"head_sha":"1111111111111111111111111111111111111111","human_verdict_round":0,"createtime":1700000000000,"updatetime":1700000001000}`,
					},
					{
						ID: 2, UserID: goldenUserID, Kind: sync_entity.KindReviewThread,
						SyncID: "01JZ7W2A8KZ4R5T6Y7U8THRD01", Version: 12,
						Payload: `{"review_sync_id":"01JZ7W2A8KZ4R5T6Y7U8REVW01","round":1,"anchor":"code","path":"auth.go","side":"source","start_line":10,"end_line":12,"snippet":"x := 1","resolved":false,"draft":false,"createtime":1700000002000,"updatetime":1700000002000}`,
					},
				}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			name:   "reviews-get-browser",
			method: http.MethodGet,
			path:   "/v1/reviews/01JZ7W2A8KZ4R5T6Y7U8REVW01",
			auth:   authBrowser,
			arrange: func(m *syncMocks) {
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
					{
						ID: 1, UserID: goldenUserID, Kind: sync_entity.KindReview,
						SyncID: "01JZ7W2A8KZ4R5T6Y7U8REVW01", Version: 11,
						Payload: `{"project_sync_id":"` + projectSyncID + `","title":"Fix login flow","source_branch":"feat/login","base_branch":"main","origin_kind":"session","origin_agent_sync_id":"agent-1","origin_conversation":"conv-origin-1","origin_device_fingerprint":"` + goldenFingerprint + `","reviewers":[{"kind":"user"}],"host_kind":"server","status":"pending","round":1,"head_sha":"1111111111111111111111111111111111111111","human_verdict_round":0,"createtime":1700000000000,"updatetime":1700000001000}`,
					},
					{
						ID: 2, UserID: goldenUserID, Kind: sync_entity.KindReviewActivity,
						SyncID: "01JZ7W2A8KZ4R5T6Y7U8ACTV01", Version: 12,
						Payload: `{"review_sync_id":"01JZ7W2A8KZ4R5T6Y7U8REVW01","kind":"created","actor_kind":"user","at":1700000000000,"round":1,"head_sha":"1111111111111111111111111111111111111111","base_sha":"0000000000000000000000000000000000000000","commits":[{"sha":"1111111111111111111111111111111111111111","subject":"init"}],"ok":false}`,
					},
					{
						ID: 3, UserID: goldenUserID, Kind: sync_entity.KindReviewThread,
						SyncID: "01JZ7W2A8KZ4R5T6Y7U8THRD01", Version: 13,
						Payload: `{"review_sync_id":"01JZ7W2A8KZ4R5T6Y7U8REVW01","round":1,"anchor":"code","path":"auth.go","side":"source","start_line":10,"end_line":12,"snippet":"x := 1","resolved":false,"draft":false,"createtime":1700000002000,"updatetime":1700000002000}`,
					},
					{
						ID: 4, UserID: goldenUserID, Kind: sync_entity.KindReviewComment,
						SyncID: "01JZ7W2A8KZ4R5T6Y7U8COMM01", Version: 14,
						Payload: `{"review_sync_id":"01JZ7W2A8KZ4R5T6Y7U8REVW01","thread_sync_id":"01JZ7W2A8KZ4R5T6Y7U8THRD01","actor_kind":"user","body":"rename variable","createtime":1700000003000}`,
					},
				}, nil)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
		{
			name:   "reviews-submit-changes",
			method: http.MethodPost,
			path:   "/v1/reviews/01JZ7W2A8KZ4R5T6Y7U8REVW01/submit",
			body:   `{"verdict":"changes","summary":"please address comments"}`,
			arrange: func(m *syncMocks) {
				m.state.EXPECT().LockAccountSeq(gomock.Any(), goldenUserID).Return(nil)
				m.object.EXPECT().FindForUpdate(gomock.Any(), goldenUserID, "01JZ7W2A8KZ4R5T6Y7U8REVW01").Return(&sync_entity.SyncObject{
					ID: 1, UserID: goldenUserID, Kind: sync_entity.KindReview,
					SyncID: "01JZ7W2A8KZ4R5T6Y7U8REVW01", Version: 11,
					Payload: `{"project_sync_id":"` + projectSyncID + `","title":"Fix login flow","source_branch":"feat/login","base_branch":"main","origin_kind":"session","origin_agent_sync_id":"agent-1","origin_conversation":"conv-origin-1","origin_device_fingerprint":"` + goldenFingerprint + `","reviewers":[{"kind":"user"}],"host_kind":"server","status":"pending","round":1,"head_sha":"1111111111111111111111111111111111111111","human_verdict_round":0,"createtime":1700000000000,"updatetime":1700000001000}`,
				}, nil)
				m.object.EXPECT().ListByKinds(gomock.Any(), goldenUserID, gomock.Any()).Return([]*sync_entity.SyncObject{
					{
						ID: 3, UserID: goldenUserID, Kind: sync_entity.KindReviewThread,
						SyncID: "01JZ7W2A8KZ4R5T6Y7U8THRD01", Version: 13,
						Payload: `{"review_sync_id":"01JZ7W2A8KZ4R5T6Y7U8REVW01","round":1,"anchor":"code","path":"auth.go","side":"source","start_line":10,"end_line":12,"snippet":"x := 1","resolved":false,"draft":true,"createtime":1700000002000,"updatetime":1700000002000}`,
					},
					{
						ID: 4, UserID: goldenUserID, Kind: sync_entity.KindReviewComment,
						SyncID: "01JZ7W2A8KZ4R5T6Y7U8COMM01", Version: 14,
						Payload: `{"review_sync_id":"01JZ7W2A8KZ4R5T6Y7U8REVW01","thread_sync_id":"01JZ7W2A8KZ4R5T6Y7U8THRD01","actor_kind":"user","body":"rename variable","createtime":1700000003000}`,
					},
				}, nil)
				var ver int64 = 20
				m.state.EXPECT().NextVersion(gomock.Any(), goldenUserID, int64(1)).DoAndReturn(
					func(context.Context, int64, int64) (int64, error) {
						ver++
						return ver, nil
					}).Times(3)
				m.object.EXPECT().Save(gomock.Any(), gomock.Any()).Return(nil).Times(3)
			},
			wantStatus: http.StatusOK,
			wantCode:   0,
		},
	}
}

// Webhook 那两条样本用到的事实：一个固定的公网地址、一串固定的 token（32 字节的
// base64url，形状与真实生成器一致）、一个固定的录制时刻。
const (
	goldenPublicURL     = "https://app.agentrehub.com"
	goldenWebhookToken  = "Z29sZGVuLXdlYmhvb2stdG9rZW4tMzItYnl0ZXMhISE"
	goldenWebhookNowMs  = int64(1700000000000)
	goldenWebhookSecret = "s3cr3t-for-the-golden-sample"
)

// goldenWebhookObject 是与 goldenAutomationBody 同一条自动化的载荷，只是把「Webhook」
// 触发打开：管理端只在它开着时才给地址。执行设备留空——Webhook 管理不需要它。
func goldenWebhookObject() *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		Kind:   sync_entity.KindAutomation,
		SyncID: goldenAutomationSyncID,
		Payload: `{"name":"review","enabled":true,"execution_device_fingerprint":"` + goldenFingerprint + `",` +
			`"schedule_enabled":true,"schedule_cron":"0 9 * * 1-5","schedule_timezone":"Asia/Shanghai",` +
			`"webhook_enabled":true,"source_enabled":false,"session_device_fingerprint":"",` +
			`"prompt":"review these\n{{items}}"}`,
	}
}

// goldenWebhookRow 是「地址已经开过」的那一行：token 用录制密钥封在那条自动化名下，
// 因此打开后拼出来的地址与生成器的取值一致。
func goldenWebhookRow() *automation_entity.Webhook {
	cipher := providerkey.CipherFor(providerkey.PurposeAutomationWebhook)
	sealed, err := cipher.Seal(providerkey.Ref{
		UserID: goldenUserID, SyncID: goldenAutomationSyncID,
		Object: providerkey.RefObjectAutomationWebhook,
	}, goldenWebhookToken)
	if err != nil {
		panic("seal golden webhook token: " + err.Error())
	}
	row, err := automation_entity.NewWebhook(goldenUserID, goldenAutomationSyncID, goldenWebhookToken,
		sealed, goldenWebhookNowMs)
	if err != nil {
		panic("build golden webhook row: " + err.Error())
	}
	return row
}

// goldenWorkspaceAutomation 是网页控制台列表 / 详情要的那一条定义。密钥环境变量带着一个
// 值：server 上本来就不该有，读路径必须把它抹成空。
func goldenWorkspaceAutomation() *sync_entity.SyncObject {
	return &sync_entity.SyncObject{
		ID: 70, Kind: sync_entity.KindAutomation, SyncID: goldenAutomationSyncID,
		Payload: `{"name":"review","enabled":true,"execution_device_fingerprint":"` + goldenFingerprint + `",` +
			`"schedule_enabled":true,"schedule_cron":"0 9 * * 1-5","schedule_timezone":"Asia/Shanghai",` +
			`"webhook_enabled":true,"source_enabled":true,"source_interpreter":"bash",` +
			`"source_script":"echo hi","source_env":[{"key":"BRANCH","value":"main"},` +
			`{"key":"TOKEN","value":"must-not-leak","secret":true}],` +
			`"project_sync_id":"` + projectSyncID + `","agent_sync_id":"agent-1",` +
			`"session_device_fingerprint":"` + goldenFingerprint + `",` +
			`"permission_mode":"","prompt":"review {{items}}"}`,
	}
}

// goldenOnline 是录制用的在线态：只有那台 agentred 在线（桌面端那台的 Agentre 没开）。
type goldenOnline struct{}

func (goldenOnline) IsDaemonOnline(_ context.Context, _ int64, fingerprint string) (bool, error) {
	return fingerprint == agentFingerpr, nil
}

// goldenFactsReport 是录制用的一份设备情况：每一类事实各一项，原生登录态与上次连接
// 各取一个闭合词表里的值。goldenFactsReportedAt 是 server 收到它的时刻（字面量，
// 不来自时钟）。
const (
	goldenFactsReport     = `{"collected_at":1700000000000,"runtimes":[{"runtime":"claudecode","found":true,"version":"2.1.3","path":"/usr/local/bin/claude","below_minimum":false,"native_login":"loggedIn","native_login_method":"claudeAccount"},{"runtime":"piagent","found":false,"below_minimum":false}],"acp_engines":[{"engine_sync_id":"profile-1","resolvable":true}],"service_engines":[{"engine_sync_id":"profile-3","runtime":"hermes","credential_present":true,"last_connection":"succeeded","last_connection_at":1699999999000}],"skill_packs":[{"runtime":"claudecode","pack_ids":["superpowers@claude-plugins-official"]}],"local_paths":[{"project_sync_id":"` + projectSyncID + `","path":"/work/p1"}],"plugins":[{"sync_id":"plug-1","key":"github","version":"1.0.0","state":"ready","secrets_set":["TOKEN"],"tools":[{"name":"list_issues","title":"List Issues","read_only":true}]}],"apps":[{"id":"app-1","name":"Status Board","kind":"program","state":"running","autostart":true,"uses_agents":true,"visitor_aware":true,"agent_access":{"enabled":true,"agent_sync_ids":["agent-1"]},"entry":"/"}]}`
	goldenFactsReportedAt = int64(1700000005000)
)

// 自动化运行记录那一组用到的那条自动化。载荷里的执行设备是 goldenFingerprint，因此它就是
// 「谁在执行」的权威；上报本身不再按它拒——账号里任何一台可用桌面端都能报，只有已经落在
// 另一台设备名下的 run_uid 会被交回 gone。
const (
	goldenAutomationSyncID = "01JZ7W2A8KZ4R5T6Y7U8I9O0P4"
	goldenRunUID           = "01JZ7W2A8KZ4R5T6Y7U8I9O0R1"
	goldenRunConversation  = "3f2d1b7a-5c44-7a10-9e3b-6a1f0c2d4e88"
	goldenAutomationBody   = `{"name":"review","enabled":true,` +
		`"execution_device_fingerprint":"` + goldenFingerprint + `",` +
		`"schedule_enabled":true,"schedule_cron":"0 9 * * 1-5","schedule_timezone":"Asia/Shanghai",` +
		`"webhook_enabled":false,"source_enabled":false,"session_device_fingerprint":"",` +
		`"prompt":"review these\n{{items}}"}`
	// goldenEventID 是收件箱事件在样本里的那个标识（server 用 ULID，这里取一个定值）。
	goldenEventID        = "01JZ7W2A8KZ4R5T6Y7U8I9O0E1"
	goldenRunsReportBody = `{"runs":[{"run_uid":"` + goldenRunUID + `","revision":3,` +
		`"automation_sync_id":"` + goldenAutomationSyncID + `","status":"completed","trigger":"schedule",` +
		`"fired_at":1700000000000,"started_at":1700000001000,"finished_at":1700000008000,` +
		`"duration_ms":7000,"item_count":1,"items":[{"title":"PR #41","dedupe_key":"gh-41"}],` +
		`"prompt":"review these\n- PR #41","reason":"","conversation_id":"` + goldenRunConversation + `",` +
		`"session_title":"review · 12-14","session_device_fingerprint":"` + otherFingerprint + `",` +
		`"session_device_name":"nuc"}]}`
)

// goldenLeaseNow 是录租约那一刻的时钟（字面量）：租约的到期时刻是它 + 30 分钟。
var goldenLeaseNow = time.UnixMilli(1700000000000)

// firstSyncDevice 让 R6a 的窗口判定走「这台设备还没有同步状态」那条分支：首次登录的
// 设备不算超窗口。与当前时刻无关，因此录制逐次可复现。
func firstSyncDevice(m *syncMocks) {
	m.state.EXPECT().FindDeviceState(gomock.Any(), goldenUserID, goldenDeviceID).Return(nil, nil)
	pushingDevice(m)
}

// pushingDevice 交出上行这一端自己的设备行：Push 要把它的**指纹**记进
// origin_fingerprint（决策 14），凭据里只有设备号。
func pushingDevice(m *syncMocks) {
	m.device.EXPECT().Find(gomock.Any(), goldenDeviceID).Return(&device_entity.Device{
		ID: goldenDeviceID, UserID: goldenUserID, Fingerprint: goldenFingerprint,
		Status: consts.ACTIVE,
	}, nil)
}

// staleSyncDevice 让 R6a 判定走「超窗口」那条分支。LastSyncAt = 1 是 1970 年，
// now - 1 恒大于 30 天，同样与当前时刻无关。
func staleSyncDevice(m *syncMocks) {
	m.state.EXPECT().FindDeviceState(gomock.Any(), goldenUserID, goldenDeviceID).Return(
		&sync_entity.DeviceSyncState{UserID: goldenUserID, DeviceID: goldenDeviceID, LastSyncAt: 1}, nil)
}

// goldenDefaultClearer 与 bootstrap 的 projectDefaultClearer 一样，转给 workspace_svc。
type goldenDefaultClearer struct{}

func (goldenDefaultClearer) ClearProjectDefaultDevice(
	ctx context.Context, userID int64, fingerprint string, projects []*sync_entity.SyncObject,
) (int64, error) {
	return workspace_svc.ClearProjectDefaultDevice(ctx, userID, fingerprint, projects)
}

// record 跑一次真实服务端，把这一次往返录成落盘字节。
//
// 落盘与守卫共用它：守卫比的就是生成器此刻会写出的东西。
func record(t *testing.T, ex exchange) []byte {
	t.Helper()
	gin.SetMode(gin.TestMode)
	// 会话存储与中继票据的黑名单读 redis.Default()。
	hubtest.Redis(t)

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	m := &syncMocks{
		object:       mock_sync_repo.NewMockSyncObjectRepo(ctrl),
		state:        mock_sync_repo.NewMockSyncStateRepo(ctrl),
		avatar:       mock_sync_repo.NewMockSyncAvatarRepo(ctrl),
		localPath:    mock_sync_repo.NewMockSyncLocalPathRepo(ctrl),
		device:       mock_device_repo.NewMockDeviceRepo(ctrl),
		facts:        mock_device_facts_repo.NewMockDeviceFactsRepo(ctrl),
		runs:         mock_automation_repo.NewMockRunRepo(ctrl),
		inbox:        mock_automation_repo.NewMockInboxRepo(ctrl),
		webhook:      mock_automation_repo.NewMockWebhookRepo(ctrl),
		pluginUIFile: mock_plugin_ui_repo.NewMockFileRepo(ctrl),
		saves:        mock_agent_session_repo.NewMockSaveRepo(ctrl),
		savedList:    mock_agent_session_repo.NewMockCleanupRepo(ctrl),
		summaries:    mock_agent_session_repo.NewMockSummaryRepo(ctrl),
	}
	sync_repo.RegisterSyncObject(m.object)
	sync_repo.RegisterSyncState(m.state)
	sync_repo.RegisterSyncAvatar(m.avatar)
	sync_repo.RegisterSyncLocalPath(m.localPath)
	device_repo.RegisterDevice(m.device)
	device_facts_repo.RegisterDeviceFacts(m.facts)
	automation_repo.RegisterRun(m.runs)
	automation_repo.RegisterInbox(m.inbox)
	automation_repo.RegisterWebhook(m.webhook)
	prevSaves, prevSavedList, prevSummaries := agent_session_repo.Save(), agent_session_repo.Cleanup(), agent_session_repo.Summary()
	agent_session_repo.RegisterSave(m.saves)
	agent_session_repo.RegisterCleanup(m.savedList)
	agent_session_repo.RegisterSummary(m.summaries)
	t.Cleanup(func() {
		agent_session_repo.RegisterSave(prevSaves)
		agent_session_repo.RegisterCleanup(prevSavedList)
		agent_session_repo.RegisterSummary(prevSummaries)
	})
	prevPluginUIFile := plugin_ui_repo.File()
	plugin_ui_repo.RegisterFile(m.pluginUIFile)
	t.Cleanup(func() { plugin_ui_repo.RegisterFile(prevPluginUIFile) })
	previousKeys := providerkey.Default()
	t.Cleanup(func() { providerkey.SetDefault(previousKeys) })
	keys, err := providerkey.ParseKey(goldenEncryptionKey)
	require.NoError(t, err)
	providerkey.SetDefault(keys)
	// Webhook 的地址里有随机 token：录制时把时钟与生成器都钉死，样本才逐次可复现。
	previousHooks := automation_svc.Webhooks()
	automation_svc.SetWebhooks(automation_svc.NewWebhookSvc(
		func() int64 { return goldenWebhookNowMs },
		func() (string, error) { return goldenWebhookToken, nil }))
	previousHookCfg := automation_svc.WebhookConfig{}
	automation_svc.SetWebhookConfig(automation_svc.WebhookConfig{
		PublicURL: goldenPublicURL,
		Cipher:    providerkey.CipherFor(providerkey.PurposeAutomationWebhook),
	})
	t.Cleanup(func() {
		automation_svc.SetWebhooks(previousHooks)
		automation_svc.SetWebhookConfig(previousHookCfg)
	})
	installGoldenPluginSource(t)
	engine_svc.SetDefault(engine_svc.New())
	// 租约的到期时刻进了响应体：时钟钉死，样本才逐次可复现。
	engine_svc.SetLeases(engine_svc.NewLeaseSvc(func() time.Time { return goldenLeaseNow }))
	t.Cleanup(func() { engine_svc.SetLeases(engine_svc.NewLeaseSvc(time.Now)) })
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))
	// 快照端点要先确认「这台设备归调用方且还能用」，判定归 device_svc.OwnedDevice；
	// 它只走上面装好的 device_repo mock，配置与签名器都用不上。
	device_svc.SetDefault(device_svc.New(device_svc.Config{}))
	// 派发计划问设备在线态；录制用固定的那一份，样本才逐次可复现。
	workspace_svc.SetOnlineChecker(goldenOnline{})
	t.Cleanup(func() { workspace_svc.SetOnlineChecker(nil) })
	// 本机路径上报会问「有没有默认设备要清」，与 bootstrap 接的是同一份实现。
	sync_svc.SetProjectDefaultDeviceClearer(goldenDefaultClearer{})
	t.Cleanup(func() { sync_svc.SetProjectDefaultDeviceClearer(nil) })

	// Push 外层有一个事务。gin 造出来的请求 ctx 里没有数据库实例，db.Ctx 会回落到默认
	// 库，所以这里把 sqlmock 装成默认库——真正的 SQL 全被 repo mock 挡掉了，落到
	// sqlmock 的只有 Begin/Commit。
	//
	// Begin/Commit 不分端点一律备着（不用事务的端点就是没人来取），也刻意不调
	// ExpectationsWereMet：这里要断言的是「录下来的响应对不对」，那件事由下面的
	// wantStatus/wantCode 判，SQL 语句序列是 sync_svc 自己的单元测试的事。
	_, gormDB, sqlMock := hubtest.Database(t)
	db.SetDefault(gormDB)
	sqlMock.ExpectBegin()
	sqlMock.ExpectCommit()

	if ex.arrange != nil {
		ex.arrange(m)
	}

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&api.RouterDeps{
		Bearer: bearertest.Resolver{},
		Cfg:    &bootstrap.ServerConfig{},
	}).Router(context.Background(), testMux.Router))

	token := bearertest.Issue(device_svc.Principal{
		AccountID: goldenUserID, DeviceID: goldenDeviceID, Kind: device_entity.KindDesktop,
	})
	if ex.auth == authExpired {
		// 过期的令牌对解析方就是一枚认不出的令牌：与未知、设备已撤销答同一种无效。
		token = "expired-" + token
	}

	var reqBody io.Reader
	if ex.body != "" {
		reqBody = strings.NewReader(ex.body)
	}
	req := httptest.NewRequest(ex.method, ex.path, reqBody)
	if ex.auth == authBrowser {
		sid, sess, err := auth_svc.Default().StartSession(context.Background(), goldenUserID)
		require.NoError(t, err)
		req.AddCookie(&http.Cookie{Name: "server_session", Value: sid})
		req.Header.Set("X-CSRF-Token", sess.CSRFToken)
	} else {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ex.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	hubtest.SetSyncVersion(req)
	if ex.version != "" {
		req.Header.Set(syncwire.HeaderContractVersion, ex.version)
	}
	rec := httptest.NewRecorder()
	testMux.IRouter.(*gin.Engine).ServeHTTP(rec, req)

	// 录制自检：这一次往返必须确实落在声明的那条分支上。少布置一个 mock 期望会让请求
	// 500，没有这两行的话那份 500 会被安静地录成样本。
	require.Equal(t, ex.wantStatus, rec.Code,
		"%s：HTTP 状态与声明不符，响应体 %s", ex.name, rec.Body.String())
	var envelope struct {
		Code int `json:"code"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope),
		"%s：响应体不是合法 JSON：%s", ex.name, rec.Body.String())
	require.Equal(t, ex.wantCode, envelope.Code,
		"%s：业务码与声明不符，响应体 %s", ex.name, rec.Body.String())

	out := recorded{
		Request:  recordedRequest{Method: ex.method, Path: ex.path},
		Response: recordedResponse{Status: rec.Code, Body: json.RawMessage(rec.Body.Bytes())},
	}
	if ex.body != "" {
		out.Request.Body = json.RawMessage(ex.body)
	}
	// 关掉 HTML 转义有两个理由，第二个是硬要求：query 里的 `&` 不会变成 `&`
	// （可读）；以及**服务端写回的字节原样穿过外壳**——json.Marshal 默认会把
	// RawMessage 里的 `<` `>` `&` 重新转义一遍，那样录下来的就不再是服务端发出的
	// 那串字节了。Encoder.Encode 自带结尾换行。
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	require.NoError(t, enc.Encode(out), "%s：样本序列化失败", ex.name)
	return buf.Bytes()
}

// repoRoot 从当前工作目录向上找到带 go.mod 的仓库根。样本目录因此由本仓自己定位，
// 不依赖工作区里任何兄弟 checkout 存在。
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, dir, parent, "从工作目录向上找不到 go.mod")
		dir = parent
	}
}

// writeGoldenSamples 把全部样本录进 dir（落盘与守卫的临时目录共用这一条路径）。
func writeGoldenSamples(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755), "创建样本目录")
	for _, ex := range goldenExchanges() {
		out := filepath.Join(dir, ex.name+".json")
		require.NoError(t, os.WriteFile(out, record(t, ex), 0o644), "写样本 %s", ex.name)
	}
}

// listGoldenNames 列出目录里全部 .json 样本文件名（已排序）。
func listGoldenNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err, "读样本目录 %s", dir)
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".json" {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

// TestHTTPGoldenSamples 录一遍全部往返并当场自检状态码与业务码。不写盘。
func TestHTTPGoldenSamples(t *testing.T) {
	for _, ex := range goldenExchanges() {
		t.Run(ex.name, func(t *testing.T) {
			require.NotEmpty(t, record(t, ex))
		})
	}
}

// TestHTTPGoldenSamplesFresh 新鲜度守卫：已提交的样本必须就是生成器此刻会录出来的东西。
//
// 只有录制自检是不够的——给 internal/api/sync 的响应结构体改个 json tag，自检照样绿
// （它只看 code 和状态码），而仓里已提交的样本还是旧形状，任何对着旧样本写的消费方也
// 照样绿，改动就在跨仓的缝里静默消失了。这里把样本重录到临时目录，与仓里的副本比
// 文件集 + 逐字节内容，把那条缝焊死。
func TestHTTPGoldenSamplesFresh(t *testing.T) {
	committed := filepath.Join(repoRoot(t), goldenDirRel)
	fresh := t.TempDir()
	writeGoldenSamples(t, fresh)

	// 文件集一致：删了生成器里的往返却留着 .json（或反过来）同样是漂移。
	require.Equal(t, listGoldenNames(t, fresh), listGoldenNames(t, committed),
		"%s 的样本文件集与生成器不一致，重新生成：\n\t%s", goldenDirRel, regenCmd)

	for _, ex := range goldenExchanges() {
		t.Run(ex.name, func(t *testing.T) {
			got, err := os.ReadFile(filepath.Join(committed, ex.name+".json"))
			require.NoError(t, err, "读已提交的样本 %s", ex.name)
			require.Equal(t, string(record(t, ex)), string(got),
				"样本 %s 已过期（HTTP 契约改了但样本没重新生成），重新生成：\n\t%s", ex.name, regenCmd)
		})
	}
}

// TestWriteHTTPGoldenSamples 重新生成样本并写进仓里。写盘是显式动作：不带
// HTTP_GOLDEN_WRITE=1 直接跳过，`go test ./...` 因此不写盘。
func TestWriteHTTPGoldenSamples(t *testing.T) {
	if os.Getenv("HTTP_GOLDEN_WRITE") != "1" {
		t.Skip("设 HTTP_GOLDEN_WRITE=1 重新生成 HTTP 契约样本")
	}
	dir := filepath.Join(repoRoot(t), goldenDirRel)
	writeGoldenSamples(t, dir)
	t.Logf("HTTP 契约样本已写入 %s", dir)
}
