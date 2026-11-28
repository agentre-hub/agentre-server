package engine

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

type forbiddenBrowserDTO struct {
	APIKey string `json:"api_key"`
}

// 浏览器 DTO 在类型层没有承接 API Key 或设备绝对路径的字段。控制器即使误把存储
// 载荷整体复制进来，也没有地方可以序列化出去。CLI 路径的刻意例外（CLIOverlay、
// DeviceCLIPath）各有正向断言；key 连设备快照里都没有（见下面的快照守卫）。
func TestBrowserResponses_CannotCarryCredentialsOrCLIPaths(t *testing.T) {
	browser := []reflect.Type{
		reflect.TypeOf(Provider{}),
		reflect.TypeOf(Backend{}),
		reflect.TypeOf(CLIByDevice{}),
		reflect.TypeOf(EngineProfile{}),
		reflect.TypeOf(profileFields{}),
		reflect.TypeOf(EngineProfileRef{}),
	}
	for _, typ := range browser {
		if browserDTOCarriesForbiddenField(typ) {
			t.Errorf("%s can carry a browser-forbidden secret or path", typ.Name())
		}
	}
	if !browserDTOCarriesForbiddenField(reflect.TypeOf(forbiddenBrowserDTO{})) {
		t.Error("the field detector did not reject a deliberately violating browser DTO")
	}
}

func browserDTOCarriesForbiddenField(typ reflect.Type) bool {
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		name := strings.ToLower(field.Name + " " + field.Tag.Get("json"))
		if strings.Contains(name, "apikey") || strings.Contains(name, "api_key") ||
			strings.Contains(name, "clipath") || strings.Contains(name, "cli_path") ||
			strings.Contains(name, "acp") || strings.Contains(name, "command") || strings.Contains(name, "args") {
			return true
		}
	}
	return false
}

// ACP 启动身份（acpCommand / acpArgs）是一段任意 argv，可能夹带凭据，因此与
// api_key / cli_path 同级：浏览器 DTO 的类型层不能有装得下它的字段。唯一的下发
// 通路是带鉴权的设备 JWT 快照（引擎配置的 config 经 SnapshotEngineProfile 下行，见 TestSnapshotResponse_IsTheSharedContractAndCanCarryNoCredentialForAnyDevice）。
func TestBrowserBackendDTO_CannotCarryACPLaunchIdentity(t *testing.T) {
	for _, typ := range []reflect.Type{reflect.TypeOf(Backend{}), reflect.TypeOf(backendFields{}),
		reflect.TypeOf(EngineProfile{}), reflect.TypeOf(profileFields{}), reflect.TypeOf(CreateEngineProfileRequest{})} {
		for i := 0; i < typ.NumField(); i++ {
			name := strings.ToLower(typ.Field(i).Name + " " + typ.Field(i).Tag.Get("json"))
			if strings.Contains(name, "acp") || strings.Contains(name, "command") || strings.Contains(name, "args") {
				t.Errorf("%s.%s 会把 ACP 启动身份漏给浏览器", typ.Name(), typ.Field(i).Name)
			}
		}
	}
}

// 引擎快照就是共享契约 syncwire.EngineSnapshot 本身（规格 2026-11-25「凭据 › agentred：
// 按需租用」）：不在这一层再抄一份形状，agentred 那一侧按同一个类型解。
//
// 它对**任何**设备都不带 key——桌面端、agentred 拉到的是同一个类型，类型层就没有装得下
// key 的字段：从 SnapshotResponse 出发能走到的每一个结构体字段都过一遍凭据探测器。key 只经
// 租约（LeaseResponse）按需发放，那不是这个端点。
func TestSnapshotResponse_IsTheSharedContractAndCanCarryNoCredentialForAnyDevice(t *testing.T) {
	if reflect.TypeOf(SnapshotResponse{}) != reflect.TypeOf(syncwire.EngineSnapshot{}) {
		t.Fatalf("device snapshot must be the shared syncwire.EngineSnapshot, got %s", reflect.TypeOf(SnapshotResponse{}))
	}
	for _, field := range reachableFields(reflect.TypeOf(SnapshotResponse{})) {
		if namesCredential(field) {
			t.Errorf("snapshot field %s can carry a credential", field)
		}
	}
	nested := reachableFields(reflect.TypeOf(struct{ Leak []*forbiddenBrowserDTO }{}))
	if !slices.ContainsFunc(nested, namesCredential) {
		t.Error("the credential detector did not reject a deliberately nested api_key")
	}
}

// reachableFields 交回从 typ 出发（穿过指针、切片、内嵌）能走到的每个字段，记成
// "Owner.Field json-tag"。
func reachableFields(typ reflect.Type) []string {
	var out []string
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			out = append(out, typ.Name()+"."+field.Name+" "+field.Tag.Get("json"))
			walk(field.Type)
		}
	}
	walk(typ)
	return out
}

func namesCredential(field string) bool {
	name := strings.ToLower(field)
	for _, word := range []string{"apikey", "api_key", "secret", "token", "password", "credential"} {
		if strings.Contains(name, word) {
			return true
		}
	}
	return false
}

// DeviceCLIPath 与 CLIOverlay 同理，**刻意**携带 cli_path：控制台要配「仅此设备的覆盖」，
// 就得读得回配过的值。
func TestDeviceCLIPathDTO_DeliberatelyCarriesThePath(t *testing.T) {
	field, ok := reflect.TypeOf(DeviceCLIPath{}).FieldByName("CLIPath")
	if !ok || field.Tag.Get("json") != "cli_path" {
		t.Fatal("the browser device CLI path must carry cli_path so the console can read back what it configured")
	}
}

// env_json 是**刻意**下发的，与 api_key / cli_path 不同级——上面那道守卫因此不认它。
//
// 挡在类型层外的代价是控制台根本看不到这张表：桌面端填过的透传环境变量，在网页上
// 既列不出来也改不了，两个入口对同一份配置给出两种能力。所以按「控制台与桌面端对齐」
// 整表放行——读得到才编辑得动，编辑得动才不会在保存时把自己没见过的键抹掉。
//
// api_key 与 cli_path 没有跟着松：前者是服务端替用户保管的凭据（只经账号同步给
// 桌面端、经租约给 agentred），后者是那台机器上的绝对路径，浏览器两样都不需要知道。
func TestBrowserBackendDTO_DeliberatelyCarriesTheEnvTable(t *testing.T) {
	view, ok := reflect.TypeOf(Backend{}).FieldByName("EnvJSON")
	if !ok || view.Tag.Get("json") != "env_json" {
		t.Fatal("the browser Backend DTO must carry env_json so the console can render the env table")
	}
	write, ok := reflect.TypeOf(backendFields{}).FieldByName("EnvJSON")
	if !ok || !strings.HasPrefix(write.Tag.Get("json"), "env_json") {
		t.Fatal("the browser write DTO must accept env_json so the console can save the env table")
	}
}

// CLIOverlay 是**唯一**刻意携带 cli_path 的浏览器 DTO，所以它从上面那份清单里退出来，
// 换成这条正向断言。
//
// 挡着它的代价是控制台配不出可执行文件路径：网页上建的后端只能靠 $PATH 撞运气，
// 撞不上就没有第二条路。放开的是**读回自己配过的值**——不读回就编辑不了（打开是
// 空框，一保存把填过的路径抹掉）。
//
// 松的只有这一个字段。api_key 仍在探测器里：那是服务端替用户保管的凭据，只经账号同步
// 给桌面端、经租约给 agentred；而 cli_path 是用户自己要填的配置。CLIByDevice 也仍在清单里——它是
// 后端列表上的按机器状态，那里只需要「装没装」，不需要路径正文。
func TestCLIOverlayDTO_DeliberatelyCarriesThePath(t *testing.T) {
	field, ok := reflect.TypeOf(CLIOverlay{}).FieldByName("CLIPath")
	if !ok || field.Tag.Get("json") != "cli_path" {
		t.Fatal("the browser CLI overlay must carry cli_path so the console can read back what it configured")
	}
	if browserDTOCarriesForbiddenField(reflect.TypeOf(CLIByDevice{})) {
		t.Error("the per-device status row must stay path-free; it only answers installed-or-not")
	}
}
