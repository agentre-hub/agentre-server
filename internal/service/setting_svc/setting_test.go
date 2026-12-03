package setting_svc

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/setting_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/setting_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/setting_repo/mock_setting_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

type stubAudit struct {
	audit_svc.AuditSvc
	recordErr error
	entries   []audit_svc.Entry
	inTx      []bool
}

func (s *stubAudit) Record(ctx context.Context, e audit_svc.Entry) error {
	s.inTx = append(s.inTx, hubtest.InTransaction(ctx))
	s.entries = append(s.entries, e)
	return s.recordErr
}

// newSvc 装一个服务：仓储走 mockgen 的 mock，审计走桩；每个用例从缺省值开始，
// 结束时把进程内持有人还原，免得把设置漏给同包的下一个用例。
func newSvc(t *testing.T, publicURL string, audit *stubAudit) (*settingSvc, *mock_setting_repo.MockSettingRepo) {
	t.Helper()
	ctrl := gomock.NewController(t)
	repo := mock_setting_repo.NewMockSettingRepo(ctrl)
	setting_repo.RegisterSetting(repo)
	runtimesettings.Set(runtimesettings.Defaults())
	t.Cleanup(func() { runtimesettings.Set(runtimesettings.Defaults()) })
	return New(publicURL, audit).(*settingSvc), repo
}

// sectionPatch 把一个补丁合进 cur，并交出下一份值与它的规范 JSON。
func sectionPatch(t *testing.T, cur runtimesettings.Values, section, patch string) (runtimesettings.Values, json.RawMessage) {
	t.Helper()
	next, err := runtimesettings.ApplySection(cur, section, json.RawMessage(patch))
	require.NoError(t, err)
	raw, err := runtimesettings.SectionJSON(next, section)
	require.NoError(t, err)
	return next, raw
}

func stored(section string, raw json.RawMessage) *setting_entity.Setting {
	return &setting_entity.Setting{Section: section, Value: raw}
}

func TestLoad_GivenNoRows_ThenDefaults(t *testing.T) {
	svc, repo := newSvc(t, "", &stubAudit{})
	runtimesettings.Set(runtimesettings.Values{RegistrationOpen: false})

	repo.EXPECT().ListAll(gomock.Any()).Return(nil, nil)

	require.NoError(t, svc.Load(context.Background()))
	assert.Equal(t, runtimesettings.Defaults(), runtimesettings.Current())
}

func TestLoad_GivenRows_ThenEachSectionIsAppliedOverDefaults(t *testing.T) {
	svc, repo := newSvc(t, "", &stubAudit{})

	authNext, authRaw := sectionPatch(t, runtimesettings.Defaults(), runtimesettings.SectionAuth,
		`{"session_ttl":86400,"passkey_max":5}`)
	networkNext, networkRaw := sectionPatch(t, authNext, runtimesettings.SectionNetwork,
		`{"trusted_proxies":["10.0.0.0/8"],"port_forward_domain":"fw.example.com"}`)
	expected, releaseRaw := sectionPatch(t, networkNext, runtimesettings.SectionRelease,
		`{"release_enabled":true}`)

	repo.EXPECT().ListAll(gomock.Any()).Return([]*setting_entity.Setting{
		stored(runtimesettings.SectionAuth, authRaw),
		stored(runtimesettings.SectionNetwork, networkRaw),
		stored(runtimesettings.SectionRelease, releaseRaw),
	}, nil)

	require.NoError(t, svc.Load(context.Background()))
	assert.Equal(t, expected, runtimesettings.Current())
}

// 一行坏掉只丢那一行：其余分节照常装进持有人，启动不因为一条脏数据失败。
func TestLoad_GivenABrokenRow_ThenItIsSkippedAndTheRestApply(t *testing.T) {
	svc, repo := newSvc(t, "", &stubAudit{})

	authNext, authRaw := sectionPatch(t, runtimesettings.Defaults(), runtimesettings.SectionAuth,
		`{"session_ttl":86400}`)
	expected, releaseRaw := sectionPatch(t, authNext, runtimesettings.SectionRelease,
		`{"release_enabled":true}`)

	repo.EXPECT().ListAll(gomock.Any()).Return([]*setting_entity.Setting{
		stored(runtimesettings.SectionAuth, authRaw),
		stored(runtimesettings.SectionRegistration, json.RawMessage(`{"unknown_field":true}`)),
		stored("nonsense", json.RawMessage(`{}`)),
		stored(runtimesettings.SectionRelease, releaseRaw),
	}, nil)

	require.NoError(t, svc.Load(context.Background()))
	assert.Equal(t, expected, runtimesettings.Current())
}

func TestLoad_GivenTheReadFails_ThenTheHolderIsUnchanged(t *testing.T) {
	svc, repo := newSvc(t, "", &stubAudit{})
	before := runtimesettings.Current()
	repo.EXPECT().ListAll(gomock.Any()).Return(nil, assert.AnError)

	assert.ErrorIs(t, svc.Load(context.Background()), assert.AnError)
	assert.Equal(t, before, runtimesettings.Current())
}

func TestSave_GivenAnInvalidSection_ThenFieldErrorsAndNoWrites(t *testing.T) {
	svc, _ := newSvc(t, "https://app.example.com", &stubAudit{})

	errs, err := svc.Save(context.Background(), Actor{ID: 7}, runtimesettings.SectionAuth,
		json.RawMessage(`{"access_ttl":60}`))
	require.NoError(t, err)
	assert.Equal(t, []runtimesettings.FieldError{
		{Field: "access_ttl", Code: runtimesettings.CodeOutOfRange},
	}, errs)
	assert.Equal(t, runtimesettings.Defaults(), runtimesettings.Current())
}

func TestSave_GivenMalformedJSON_ThenAFieldErrorAndNoWrites(t *testing.T) {
	svc, _ := newSvc(t, "", &stubAudit{})

	errs, err := svc.Save(context.Background(), Actor{ID: 7}, runtimesettings.SectionAuth,
		json.RawMessage(`{"session_ttl":"soon"}`))
	require.NoError(t, err)
	assert.Equal(t, []runtimesettings.FieldError{
		{Field: runtimesettings.SectionAuth, Code: runtimesettings.CodeInvalid},
	}, errs)
}

func TestSave_GivenAnUnknownSection_ThenAFieldErrorAndNoWrites(t *testing.T) {
	svc, _ := newSvc(t, "", &stubAudit{})

	errs, err := svc.Save(context.Background(), Actor{ID: 7}, "bogus", json.RawMessage(`{}`))
	require.NoError(t, err)
	assert.Equal(t, []runtimesettings.FieldError{
		{Field: "bogus", Code: runtimesettings.CodeUnknownSection},
	}, errs)
}

func TestSave_GivenThePortForwardDomainEqualsPublicHost_ThenARefusalAndNoWrites(t *testing.T) {
	svc, _ := newSvc(t, "https://app.example.com", &stubAudit{})

	errs, err := svc.Save(context.Background(), Actor{ID: 7}, runtimesettings.SectionNetwork,
		json.RawMessage(`{"port_forward_domain":"app.example.com"}`))
	require.NoError(t, err)
	assert.Equal(t, []runtimesettings.FieldError{
		{Field: "port_forward_domain", Code: runtimesettings.CodeSameAsPublicHost},
	}, errs)
}

// 一次成功的保存：仓储与审计在同一个事务里，事务提交后才换本地持有人并 bump 版本。
func TestSave_GivenAValidChange_ThenItWritesAndAuditsInOneTransaction(t *testing.T) {
	ctx, txlog := hubtest.TxDatabase(t)
	mini := hubtest.Redis(t)
	audit := &stubAudit{}
	svc, repo := newSvc(t, "https://app.example.com", audit)

	next, savedRaw := sectionPatch(t, runtimesettings.Defaults(), runtimesettings.SectionNetwork,
		`{"trusted_proxies":["10.0.0.0/8"],"port_forward_domain":"fw.example.com"}`)

	repo.EXPECT().Upsert(gomock.Any(), runtimesettings.SectionNetwork, gomock.Any(), int64(7)).
		DoAndReturn(func(ctx context.Context, section string, value json.RawMessage, updatedBy int64) error {
			assert.True(t, hubtest.InTransaction(ctx), "分节写入必须在调用方的事务里")
			assert.JSONEq(t, string(savedRaw), string(value))
			return nil
		})

	errs, err := svc.Save(ctx, Actor{
		ID: 7, Name: "Ada", Email: "ada@example.com", IP: "203.0.113.9",
	}, runtimesettings.SectionNetwork,
		json.RawMessage(`{"trusted_proxies":["10.0.0.0/8"],"port_forward_domain":"fw.example.com"}`))
	require.NoError(t, err)
	assert.Empty(t, errs)

	assert.Equal(t, next, runtimesettings.Current())
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txlog.Events())
	require.Len(t, audit.entries, 1)
	assert.True(t, audit.inTx[0], "审计记录必须与被审计的写入同一个事务")
	assert.Equal(t, int64(7), audit.entries[0].ActorID)
	assert.Equal(t, "Ada", audit.entries[0].ActorName)
	assert.Equal(t, "ada@example.com", audit.entries[0].ActorEmail)
	assert.Equal(t, "203.0.113.9", audit.entries[0].IP)
	assert.Equal(t, audit_svc.ActionUpdateSettings, audit.entries[0].Action)
	assert.Equal(t, audit_svc.ObjectSettings, audit.entries[0].ObjectType)
	assert.Equal(t, runtimesettings.SectionNetwork, audit.entries[0].ObjectID)
	assert.Equal(t, runtimesettings.SectionNetwork, audit.entries[0].ObjectName)
	assert.JSONEq(t, `{"section":"network","changes":[
		{"field":"port_forward_domain","before":"","after":"fw.example.com"},
		{"field":"trusted_proxies","before":[],"after":["10.0.0.0/8"]}
	]}`, string(audit.entries[0].Detail))

	version, err := mini.Get(versionKey)
	require.NoError(t, err)
	assert.Equal(t, "1", version, "保存成功后要 bump 版本号，其它副本据此重载")
}

// 审计详情只列真正变了的字段：保存一个分节不代表整节都写进了详情。
func TestSave_GivenOneChangedField_ThenTheDetailListsOnlyThatField(t *testing.T) {
	ctx, _ := hubtest.TxDatabase(t)
	hubtest.Redis(t)
	audit := &stubAudit{}
	svc, repo := newSvc(t, "", audit)

	repo.EXPECT().Upsert(gomock.Any(), runtimesettings.SectionAuth, gomock.Any(), int64(7)).Return(nil)

	errs, err := svc.Save(ctx, Actor{ID: 7}, runtimesettings.SectionAuth,
		json.RawMessage(`{"session_ttl":86400}`))
	require.NoError(t, err)
	assert.Empty(t, errs)
	require.Len(t, audit.entries, 1)
	assert.JSONEq(t, `{"section":"auth","changes":[
		{"field":"session_ttl","before":1209600,"after":86400}
	]}`, string(audit.entries[0].Detail))
}

func TestSave_GivenNothingChanged_ThenNothingIsWritten(t *testing.T) {
	ctx, txlog := hubtest.TxDatabase(t)
	mini := hubtest.Redis(t)
	svc, _ := newSvc(t, "", &stubAudit{})

	raw, err := runtimesettings.SectionJSON(runtimesettings.Current(), runtimesettings.SectionRelease)
	require.NoError(t, err)

	errs, err := svc.Save(ctx, Actor{ID: 7}, runtimesettings.SectionRelease, raw)
	require.NoError(t, err)
	assert.Empty(t, errs)
	assert.Empty(t, txlog.Events(), "没有改动就不开事务")
	assert.False(t, mini.Exists(versionKey), "没有改动就不 bump 版本号")
	assert.Equal(t, runtimesettings.Defaults(), runtimesettings.Current())
}

func TestSave_GivenTheAuditFails_ThenTheTransactionRollsBackAndTheHolderIsUnchanged(t *testing.T) {
	ctx, txlog := hubtest.TxDatabase(t)
	mini := hubtest.Redis(t)
	audit := &stubAudit{recordErr: assert.AnError}
	svc, repo := newSvc(t, "", audit)
	before := runtimesettings.Current()

	repo.EXPECT().Upsert(gomock.Any(), runtimesettings.SectionRelease, gomock.Any(), int64(7)).Return(nil)

	errs, err := svc.Save(ctx, Actor{ID: 7}, runtimesettings.SectionRelease,
		json.RawMessage(`{"release_enabled":true}`))
	assert.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, errs)
	assert.Equal(t, before, runtimesettings.Current(), "审计写不进去，改动就不能生效")
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
	assert.False(t, mini.Exists(versionKey))
	require.Len(t, audit.entries, 1)
}

func TestSave_GivenTheSectionWriteFails_ThenNoAuditIsWritten(t *testing.T) {
	ctx, txlog := hubtest.TxDatabase(t)
	audit := &stubAudit{}
	svc, repo := newSvc(t, "", audit)
	before := runtimesettings.Current()

	repo.EXPECT().Upsert(gomock.Any(), runtimesettings.SectionRelease, gomock.Any(), int64(7)).
		Return(assert.AnError)

	errs, err := svc.Save(ctx, Actor{ID: 7}, runtimesettings.SectionRelease,
		json.RawMessage(`{"release_enabled":true}`))
	assert.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, errs)
	assert.Empty(t, audit.entries)
	assert.Equal(t, before, runtimesettings.Current())
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxRollback}, txlog.Events())
}

// 另一个副本改了设置：本副本在一个轮询周期里看到版本号变了，随即重载。
func TestRefresh_GivenAnotherReplicaBumpedTheVersion_ThenTheNextTickReloads(t *testing.T) {
	mini := hubtest.Redis(t)
	svc, repo := newSvc(t, "", &stubAudit{})
	expected, raw := sectionPatch(t, runtimesettings.Defaults(), runtimesettings.SectionRelease,
		`{"release_enabled":true}`)
	repo.EXPECT().ListAll(gomock.Any()).Return([]*setting_entity.Setting{
		stored(runtimesettings.SectionRelease, raw),
	}, nil).AnyTimes()

	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.loop(ctx, ticks, nil, 0)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	require.NoError(t, mini.Set(versionKey, "1"))
	ticks <- time.Now()

	require.Eventually(t, func() bool {
		return runtimesettings.Current().ReleaseEnabled
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, expected, runtimesettings.Current())
}

// 重载失败只记一条日志，保留当前值，下个周期再试。
func TestRefresh_GivenAReloadFails_ThenTheNextTickRetries(t *testing.T) {
	mini := hubtest.Redis(t)
	svc, repo := newSvc(t, "", &stubAudit{})
	_, raw := sectionPatch(t, runtimesettings.Defaults(), runtimesettings.SectionRelease,
		`{"release_enabled":true}`)
	var calls atomic.Int32
	repo.EXPECT().ListAll(gomock.Any()).DoAndReturn(func(context.Context) ([]*setting_entity.Setting, error) {
		if calls.Add(1) == 1 {
			return nil, assert.AnError
		}
		return []*setting_entity.Setting{stored(runtimesettings.SectionRelease, raw)}, nil
	}).Times(2)

	ticks := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.loop(ctx, ticks, nil, 0)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})

	require.NoError(t, mini.Set(versionKey, "1"))
	ticks <- time.Now()
	require.Eventually(t, func() bool { return calls.Load() == 1 }, 2*time.Second, 10*time.Millisecond)
	assert.False(t, runtimesettings.Current().ReleaseEnabled)

	ticks <- time.Now()
	require.Eventually(t, func() bool {
		return runtimesettings.Current().ReleaseEnabled
	}, 2*time.Second, 10*time.Millisecond)
}

func TestRefresh_GivenTheContextIsCancelled_ThenTheLoopStops(t *testing.T) {
	hubtest.Redis(t)
	svc, _ := newSvc(t, "", &stubAudit{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.loop(ctx, make(chan time.Time), nil, 0)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("context 取消后刷新循环没有退出")
	}
}
