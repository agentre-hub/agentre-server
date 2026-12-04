package admin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/service/setting_svc"
)

// stubSetting 顶替设置服务：记下这一层交给它的保存参数，并模拟「提交成功才换掉设置
// 持有人」这一步（真实实现就是在那之后换的）。
type stubSetting struct {
	setting_svc.SettingSvc
	calls     int
	actor     setting_svc.Actor
	section   string
	raw       json.RawMessage
	after     *runtimesettings.Values
	fieldErrs []runtimesettings.FieldError
	err       error
}

func (s *stubSetting) Save(
	_ context.Context, actor setting_svc.Actor, section string, raw json.RawMessage,
) ([]runtimesettings.FieldError, error) {
	s.calls++
	s.actor, s.section, s.raw = actor, section, raw
	if s.err == nil && len(s.fieldErrs) == 0 && s.after != nil {
		runtimesettings.Set(*s.after)
	}
	return s.fieldErrs, s.err
}

// useSettings 换掉进程内的设置持有人并在用例结束后放回去：这些用例读写的是同一份单例。
func useSettings(t *testing.T, v runtimesettings.Values) {
	t.Helper()
	prev := runtimesettings.Current()
	runtimesettings.Set(v)
	t.Cleanup(func() { runtimesettings.Set(prev) })
}

// Given 服务层能读到设置持有人；Then 每一节的当前值与缺省值都交出去。
func TestSettings_ListsEverySectionCurrentAndDefaults(t *testing.T) {
	cur := runtimesettings.Defaults()
	cur.PasskeyMax = 3
	cur.RegistrationOpen = false
	useSettings(t, cur)

	view := New(&stubAudit{}, &stubSetting{}).Settings(context.Background())

	assert.Equal(t, runtimesettings.AllSectionsJSON(cur), view.Values)
	assert.Equal(t, runtimesettings.AllSectionsJSON(runtimesettings.Defaults()), view.Defaults)
}

// Given 一次合法保存；Then 交回的是**保存后**该分节的 JSON，而且是规范化过的形状。
func TestSaveSettings_GivenASave_ThenReturnsTheSavedSection(t *testing.T) {
	useSettings(t, runtimesettings.Defaults())
	next := runtimesettings.Defaults()
	next.PasskeyMax = 4
	stub := &stubSetting{after: &next}

	out, err := New(&stubAudit{}, stub).SaveSettings(
		context.Background(), setting_svc.Actor{ID: 7}, runtimesettings.SectionAuth,
		json.RawMessage(`{"passkey_max":4}`))
	require.NoError(t, err)

	assert.Empty(t, out.Errors)
	want, err := runtimesettings.SectionJSON(next, runtimesettings.SectionAuth)
	require.NoError(t, err)
	assert.Equal(t, want, out.Values)
}

// 保存时交给设置服务的正是操作者、分节与请求里的那段原始 JSON。
func TestSaveSettings_GivenASave_ThenTheServiceSeesActorSectionAndRaw(t *testing.T) {
	useSettings(t, runtimesettings.Defaults())
	stub := &stubSetting{}

	actor := setting_svc.Actor{ID: 7, Name: "Ada", Email: "ada@example.com", IP: "203.0.113.9"}
	raw := json.RawMessage(`{"passkey_max":4}`)
	_, err := New(&stubAudit{}, stub).SaveSettings(context.Background(), actor, runtimesettings.SectionAuth, raw)
	require.NoError(t, err)

	assert.Equal(t, 1, stub.calls)
	assert.Equal(t, actor, stub.actor)
	assert.Equal(t, runtimesettings.SectionAuth, stub.section)
	assert.Equal(t, raw, stub.raw)
}

// Given 校验失败；Then 字段错误原样交出、没有 values，也不是 error（400 由控制器负责）。
func TestSaveSettings_GivenFieldErrors_ThenReturnsThemWithoutValues(t *testing.T) {
	useSettings(t, runtimesettings.Defaults())
	fieldErrs := []runtimesettings.FieldError{{Field: "session_ttl", Code: runtimesettings.CodeOutOfRange}}
	out, err := New(&stubAudit{}, &stubSetting{fieldErrs: fieldErrs}).
		SaveSettings(context.Background(), setting_svc.Actor{}, runtimesettings.SectionAuth, json.RawMessage(`{}`))
	require.NoError(t, err)

	assert.Equal(t, fieldErrs, out.Errors)
	assert.Empty(t, out.Values)
}

// Given 落库出错；Then 错误原样上交（控制器据此回 500），没有字段错误。
func TestSaveSettings_GivenAStoreError_ThenReturnsIt(t *testing.T) {
	useSettings(t, runtimesettings.Defaults())
	boom := errors.New("boom")
	out, err := New(&stubAudit{}, &stubSetting{err: boom}).
		SaveSettings(context.Background(), setting_svc.Actor{}, runtimesettings.SectionAuth, json.RawMessage(`{}`))
	require.ErrorIs(t, err, boom)

	assert.Empty(t, out.Values)
	assert.Empty(t, out.Errors)
}

// 没注入设置服务时取**调用时**的单例：组合根在包初始化之后才换上带 public_url 的那一份，
// 初始化时抓住的旧值会让「端口转发域名不能等于公开地址」这条校验看到空主机名。
func TestSaveSettings_GivenNoInjectedSetting_ThenUsesTheSingletonAtCallTime(t *testing.T) {
	useSettings(t, runtimesettings.Defaults())
	prev := setting_svc.Setting()
	t.Cleanup(func() { setting_svc.SetDefault(prev) })
	stub := &stubSetting{}
	setting_svc.SetDefault(stub)

	_, err := New(&stubAudit{}, nil).
		SaveSettings(context.Background(), setting_svc.Actor{}, runtimesettings.SectionAuth, json.RawMessage(`{}`))
	require.NoError(t, err)

	assert.Equal(t, 1, stub.calls)
}
