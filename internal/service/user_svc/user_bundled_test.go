package user_svc

import (
	"context"
	"errors"
	"testing"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_identity_entity"
	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

type fakeBundledPreinstaller struct {
	calls  []int64
	seenTx bool
	err    error
}

func (f *fakeBundledPreinstaller) EnsureBundled(ctx context.Context, userID int64) error {
	f.calls = append(f.calls, userID)
	f.seenTx = hubtest.InTransaction(ctx)
	return f.err
}

func TestFindOrCreateFromGithub_NewAccountPreinstallsBundledPluginsAfterCommit(t *testing.T) {
	prev := defaultBundledPluginEnsurer
	fake := &fakeBundledPreinstaller{}
	SetBundledPluginEnsurer(fake)
	t.Cleanup(func() { SetBundledPluginEnsurer(prev) })

	ctx, txLog, mU, mA, mI, mS := setupUserTxTest(t)
	mI.EXPECT().FindByProviderUID(gomock.Any(), "github", "12345").Return(nil, nil)
	mU.EXPECT().FindByEmail(gomock.Any(), "a@b.com").Return(nil, nil)
	mU.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, u *user_entity.User) error { u.ID = 100; return nil })
	mA.EXPECT().ClaimBootstrap(gomock.Any(), int64(100)).Return(false, nil)
	mS.EXPECT().EnsureSeq(gomock.Any(), int64(100)).Return(nil)
	mI.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)

	u, err := User().FindOrCreateFromGithub(ctx, GithubProfile{GithubID: "12345", Email: "a@b.com"})
	require.NoError(t, err)
	assert.Equal(t, int64(100), u.ID)
	assert.Equal(t, []int64{100}, fake.calls)
	assert.False(t, fake.seenTx, "预装发生在建号事务提交之后")
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
}

func TestFindOrCreateFromGithub_GivenBundledPreinstallFails_LoginStillSucceeds(t *testing.T) {
	prev := defaultBundledPluginEnsurer
	fake := &fakeBundledPreinstaller{err: errors.New("disk full")}
	SetBundledPluginEnsurer(fake)
	t.Cleanup(func() { SetBundledPluginEnsurer(prev) })

	ctx, txLog, mU, mA, mI, mS := setupUserTxTest(t)
	logs := hubtest.Logs(t)
	mI.EXPECT().FindByProviderUID(gomock.Any(), "github", "12345").Return(nil, nil)
	mU.EXPECT().FindByEmail(gomock.Any(), "a@b.com").Return(nil, nil)
	mU.EXPECT().Create(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, u *user_entity.User) error { u.ID = 101; return nil })
	mA.EXPECT().ClaimBootstrap(gomock.Any(), int64(101)).Return(false, nil)
	mS.EXPECT().EnsureSeq(gomock.Any(), int64(101)).Return(nil)
	mI.EXPECT().Create(gomock.Any(), gomock.Any()).Return(nil)

	u, err := User().FindOrCreateFromGithub(ctx, GithubProfile{GithubID: "12345", Email: "a@b.com"})
	require.NoError(t, err)
	assert.Equal(t, int64(101), u.ID)
	assert.Equal(t, []int64{101}, fake.calls)
	assert.Equal(t, []string{hubtest.TxBegin, hubtest.TxCommit}, txLog.Events())
	var logged bool
	for _, entry := range logs.All() {
		if entry.Message == "user_svc: preinstall bundled plugins failed" {
			logged = true
			assert.Equal(t, int64(101), entry.ContextMap()["userId"])
		}
	}
	assert.True(t, logged, "预装失败要记录日志")
}

func TestFindOrCreateFromGithub_ExistingAccountDoesNotPreinstallAgain(t *testing.T) {
	prev := defaultBundledPluginEnsurer
	fake := &fakeBundledPreinstaller{}
	SetBundledPluginEnsurer(fake)
	t.Cleanup(func() { SetBundledPluginEnsurer(prev) })

	ctx, mU, mA, mI, _ := setupUserTest(t)
	mA.EXPECT().ClaimBootstrap(gomock.Any(), gomock.Any()).Times(0)
	mI.EXPECT().FindByProviderUID(gomock.Any(), "github", "12345").
		Return(&user_identity_entity.UserIdentity{UserID: 7}, nil)
	mU.EXPECT().FindIgnoreStatus(gomock.Any(), int64(7)).
		Return(&user_entity.User{ID: 7, Status: consts.ACTIVE, Email: "a@b.com"}, nil)

	_, err := User().FindOrCreateFromGithub(ctx, GithubProfile{GithubID: "12345", Email: "a@b.com"})
	require.NoError(t, err)
	assert.Empty(t, fake.calls)
}
