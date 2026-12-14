package automation_svc

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/providerkey"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo/mock_automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
)

const (
	testWebhookURL  = "https://app.example.com"
	testHookToken   = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // 32 个零字节的 base64url
	testWebhookSync = "01JAUTOMATION000000000002"
)

// webhookFixture 把三条仓储与两份替身装在一起：管理端写的是 webhook 行，入口还会读
// 自动化载荷并写收件箱。
type webhookFixture struct {
	hooks   *mock_automation_repo.MockWebhookRepo
	objects *mock_sync_repo.MockSyncObjectRepo
	inbox   *stubEnqueuer
	svc     *webhookSvc
	cfg     WebhookConfig
}

// stubEnqueuer 顶替收件箱服务：入口只关心「把哪些内容交给了 Enqueue」。
type stubEnqueuer struct {
	inputs  []EnqueueInboxInput
	err     error
	eventID string
}

func (s *stubEnqueuer) Enqueue(_ context.Context, in EnqueueInboxInput) (*syncwire.AutomationRunResult, error) {
	s.inputs = append(s.inputs, in)
	if s.err != nil {
		return nil, s.err
	}
	return &syncwire.AutomationRunResult{EventID: s.eventID}, nil
}

func (s *stubEnqueuer) Claim(context.Context, ClaimInboxInput) (*syncwire.AutomationInboxClaim, error) {
	return nil, errors.New("not used")
}

func (s *stubEnqueuer) Ack(context.Context, AckInboxInput) error { return nil }

func (s *stubEnqueuer) Expire(context.Context) (InboxExpiryResult, error) {
	return InboxExpiryResult{}, nil
}

func setupWebhookTest(t *testing.T) *webhookFixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &webhookFixture{
		hooks:   mock_automation_repo.NewMockWebhookRepo(ctrl),
		objects: mock_sync_repo.NewMockSyncObjectRepo(ctrl),
		inbox:   &stubEnqueuer{eventID: testEventID},
	}
	automation_repo.RegisterWebhook(f.hooks)
	sync_repo.RegisterSyncObject(f.objects)
	SetInbox(f.inbox)
	t.Cleanup(func() { SetInbox(nil) })
	// 测试用的主密钥：密钥集装进 providerkey 之后，webhook 用途在它上面派生自己的子密钥。
	keys, err := providerkey.ParseKeys(testEncryptionKey)
	require.NoError(t, err)
	f.cfg = WebhookConfig{PublicURL: testWebhookURL, Cipher: keys.Cipher(providerkey.PurposeAutomationWebhook)}
	SetWebhookConfig(f.cfg)
	t.Cleanup(func() { SetWebhookConfig(WebhookConfig{}) })
	f.svc = newWebhookSvc(func() int64 { return testNowMs }, func() (string, error) { return testHookToken, nil })
	return f
}

// testEncryptionKey 是 base64("0123456789abcdef0123456789abcdef")。
const testEncryptionKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

// webhookAutomation 是一条开着 Webhook 的存活自动化（载荷里的开关决定入口收不收）。
func webhookAutomation(enabled, webhookEnabled bool) *sync_entity.SyncObject {
	obj := liveAutomation()
	obj.Payload = `{"name":"review","enabled":` + boolLiteral(enabled) +
		`,"execution_device_fingerprint":"` + executionFingerprint + `",` +
		`"session_device_fingerprint":"","schedule_enabled":false,` +
		`"schedule_timezone":"Asia/Shanghai","webhook_enabled":` + boolLiteral(webhookEnabled) +
		`,"source_enabled":false}`
	return obj
}

func boolLiteral(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

// statusOf 读出一条 i18n 错误的状态码；不是那种错误时交回 0。
func statusOf(err error) int {
	var httpErr *httputils.Error
	if errors.As(err, &httpErr) {
		return httpErr.Status
	}
	return 0
}

func webhookRow(t *testing.T, sealedToken, sealedSecret string) *automation_entity.Webhook {
	t.Helper()
	row, err := automation_entity.NewWebhook(testUserID, automationSyncID, testHookToken, sealedToken, testNowMs)
	require.NoError(t, err)
	row.SecretSealed = sealedSecret
	return row
}

// sealFor 用测试配置里的 cipher 按那一行的绑定封一段明文。
func (f *webhookFixture) sealFor(t *testing.T, plaintext string) string {
	t.Helper()
	return f.sealForUser(t, testUserID, plaintext)
}

// sealForUser 按另一行（另一个账号）的绑定封一段明文：用来验证入口的账号取自那一行。
func (f *webhookFixture) sealForUser(t *testing.T, userID int64, plaintext string) string {
	t.Helper()
	sealed, err := f.cfg.Cipher.Seal(providerkey.Ref{
		UserID: userID, SyncID: automationSyncID, Object: providerkey.RefObjectAutomationWebhook,
	}, plaintext)
	require.NoError(t, err)
	return sealed
}

// Given 一条开着 Webhook 的自动化、还没开过地址 When Open Then 落一行：token 只存摘要与
// 密文，交回的地址由公网地址 + 契约路径 + token 拼成，has_secret 为假。
func TestWebhookOpen_GivenALiveAutomation_ThenRowCreatedAndAddressAnswered(t *testing.T) {
	f := setupWebhookTest(t)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil)
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(nil, nil)
	f.hooks.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, row *automation_entity.Webhook) error {
			assert.Equal(t, testUserID, row.UserID)
			assert.Equal(t, automationSyncID, row.AutomationSyncID)
			assert.Equal(t, automation_entity.WebhookTokenDigest(testHookToken), row.TokenDigest)
			assert.NotContains(t, row.TokenSealed, testHookToken, "库里只有密文，没有 token 明文")
			opened, err := f.cfg.Cipher.Open(providerkey.Ref{
				UserID: testUserID, SyncID: automationSyncID, Object: providerkey.RefObjectAutomationWebhook,
			}, row.TokenSealed)
			require.NoError(t, err)
			assert.Equal(t, testHookToken, opened)
			assert.Equal(t, testNowMs, row.Createtime)
			return nil
		})

	hook, err := f.svc.Open(context.Background(), OpenWebhookInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
	})

	require.NoError(t, err)
	assert.Equal(t, syncwire.AutomationWebhook{
		URL:       testWebhookURL + automation_entity.WebhookPathPrefix + testHookToken,
		HasSecret: false,
	}, *hook)
}

// Given 两个副本同时首次开启 When 后到的那个撞在身份唯一键上 Then 回读先写下的那一行：
// 两个调用方拿到同一个地址，库里也只有一行。
func TestWebhookOpen_GivenAConcurrentCreate_ThenTheWinnerIsAnswered(t *testing.T) {
	f := setupWebhookTest(t)
	winner := webhookRow(t, f.sealFor(t, testHookToken), "")
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil)
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(nil, nil)
	f.hooks.EXPECT().Create(gomock.Any(), gomock.Any()).Return(&mysql.MySQLError{
		Number:  1062,
		Message: "Duplicate entry '7-01JAUTOMATION000000000001' for key 'automation_webhooks.uk_automation_webhooks_identity'",
	})
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(winner, nil)

	hook, err := f.svc.Open(context.Background(), OpenWebhookInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
	})

	require.NoError(t, err)
	assert.Equal(t, testWebhookURL+automation_entity.WebhookPathPrefix+testHookToken, hook.URL)
}

// Given 已经开过地址 When Open Then 直接解出封存的 token 拼回地址，不新建第二行——地址
// 一直可见。
func TestWebhookOpen_GivenAnExistingRow_ThenAddressComesFromTheSealedToken(t *testing.T) {
	f := setupWebhookTest(t)
	row := webhookRow(t, f.sealFor(t, testHookToken), "")
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil)
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(row, nil)

	hook, err := f.svc.Open(context.Background(), OpenWebhookInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
	})

	require.NoError(t, err)
	assert.Equal(t, testWebhookURL+automation_entity.WebhookPathPrefix+testHookToken, hook.URL)
}

// Given 一行密文是从别的自动化那一行搬过来的 Then 打不开、也不给一个编出来的地址：
// 封存值绑在（账号, 自动化）上，搬家之后唯一的结果是内部错误。
func TestWebhookOpen_GivenASealedTokenMovedFromAnotherAutomation_ThenInternalError(t *testing.T) {
	f := setupWebhookTest(t)
	moved, err := f.cfg.Cipher.Seal(providerkey.Ref{
		UserID: testUserID, SyncID: "01JAUTOMATION000000000999",
		Object: providerkey.RefObjectAutomationWebhook,
	}, testHookToken)
	require.NoError(t, err)
	row := webhookRow(t, moved, "")
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil)
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(row, nil)

	hook, err := f.svc.Open(context.Background(), OpenWebhookInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
	})

	require.Error(t, err)
	assert.Nil(t, hook)
	assert.Equal(t, http.StatusInternalServerError, statusOf(err))
	assert.NotContains(t, err.Error(), testHookToken)
}

// Given 自动化关掉了 Webhook Then 既不开地址也不答地址：地址只在触发开着的时候存在，
// 关掉之后旧地址在入口上同样 404（见 Ingest）。
func TestWebhookOpen_GivenWebhookDisabled_ThenRejected(t *testing.T) {
	f := setupWebhookTest(t)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, false), nil)

	hook, err := f.svc.Open(context.Background(), OpenWebhookInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
	})

	require.Error(t, err)
	assert.Nil(t, hook)
	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusBadRequest, httpErr.Status)
	assert.Equal(t, code.AutomationWebhookDisabled, httpErr.Code)
}

// Given 自动化已删除 Then 404：与运行记录、收件箱同一个口径，区分开只会多给出一条不存在
// 的自动化的信息。
func TestWebhookOpen_GivenADeletedAutomation_ThenNotFound(t *testing.T) {
	f := setupWebhookTest(t)
	obj := webhookAutomation(true, true)
	obj.DeletedAt = 1700000005000
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(obj, nil)

	_, err := f.svc.Open(context.Background(), OpenWebhookInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
	})

	assert.Equal(t, http.StatusNotFound, statusOf(err))
}

// Given 这个部署没配公网地址 Then 一条读得懂的错误，而不是一个拼不出来的地址。
func TestWebhookOpen_GivenNoPublicURL_ThenUnavailable(t *testing.T) {
	f := setupWebhookTest(t)
	SetWebhookConfig(WebhookConfig{Cipher: f.cfg.Cipher})

	_, err := f.svc.Open(context.Background(), OpenWebhookInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
	})

	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusServiceUnavailable, httpErr.Status)
	assert.Equal(t, code.AutomationWebhookUnavailable, httpErr.Code)
}

// Given 已经开过地址 When Rotate Then 同一行换一个新 token：旧地址的摘要不再在库里，
// 入口按旧地址查不到任何东西。
func TestWebhookRotate_ThenTheOldAddressStopsMatching(t *testing.T) {
	f := setupWebhookTest(t)
	const rotated = "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA"
	svc := newWebhookSvc(func() int64 { return testNowMs }, func() (string, error) { return rotated, nil })
	row := webhookRow(t, f.sealFor(t, testHookToken), "")
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil)
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(row, nil)
	f.hooks.EXPECT().Rotate(gomock.Any(), testUserID, automationSyncID,
		automation_entity.WebhookTokenDigest(rotated), gomock.Any(), testNowMs).
		DoAndReturn(func(_ context.Context, _ int64, _, digest, sealed string, _ int64) (bool, error) {
			assert.NotEqual(t, automation_entity.WebhookTokenDigest(testHookToken), digest, "旧摘要被换掉")
			opened, err := f.cfg.Cipher.Open(providerkey.Ref{
				UserID: testUserID, SyncID: automationSyncID, Object: providerkey.RefObjectAutomationWebhook,
			}, sealed)
			require.NoError(t, err)
			assert.Equal(t, rotated, opened)
			return true, nil
		})

	hook, err := svc.Rotate(context.Background(), OpenWebhookInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
	})

	require.NoError(t, err)
	assert.Equal(t, testWebhookURL+automation_entity.WebhookPathPrefix+rotated, hook.URL)
}

// Given 这一行在两次读之间消失了 When Rotate Then 404：没有这一行时不能假装改到了。
func TestWebhookRotate_GivenTheRowVanished_ThenNotFound(t *testing.T) {
	f := setupWebhookTest(t)
	row := webhookRow(t, f.sealFor(t, testHookToken), "")
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil)
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(row, nil)
	f.hooks.EXPECT().Rotate(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(false, nil)

	_, err := f.svc.Rotate(context.Background(), OpenWebhookInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
	})

	assert.Equal(t, http.StatusNotFound, statusOf(err))
}

// Given 设签名密钥 When SetSecret Then 只存密文，应答 has_secret 为真；空串清掉它。
func TestWebhookSetSecret_ThenSealedAndAnsweredAsHasSecret(t *testing.T) {
	f := setupWebhookTest(t)
	row := webhookRow(t, f.sealFor(t, testHookToken), "")
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil).Times(2)
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(row, nil).Times(2)
	f.hooks.EXPECT().SetSecret(gomock.Any(), testUserID, automationSyncID, gomock.Any(), testNowMs).
		DoAndReturn(func(_ context.Context, _ int64, _, sealed string, _ int64) (bool, error) {
			assert.NotContains(t, sealed, "s3cr3t", "密钥只存密文")
			opened, err := f.cfg.Cipher.Open(providerkey.Ref{
				UserID: testUserID, SyncID: automationSyncID, Object: providerkey.RefObjectAutomationWebhook,
			}, sealed)
			require.NoError(t, err)
			assert.Equal(t, "s3cr3t", opened)
			return true, nil
		})
	f.hooks.EXPECT().SetSecret(gomock.Any(), testUserID, automationSyncID, "", testNowMs).
		Return(true, nil)

	hook, err := f.svc.SetSecret(context.Background(), SetWebhookSecretInput{
		UserID: testUserID, AutomationSyncID: automationSyncID, Secret: "s3cr3t",
	})
	require.NoError(t, err)
	assert.True(t, hook.HasSecret)

	cleared, err := f.svc.SetSecret(context.Background(), SetWebhookSecretInput{
		UserID: testUserID, AutomationSyncID: automationSyncID, Secret: "",
	})
	require.NoError(t, err)
	assert.False(t, cleared.HasSecret)
}

// Given 超过 256 字节的密钥 Then 就地拒绝，一个字节都不落库。
func TestWebhookSetSecret_GivenAnOverlongSecret_ThenRejected(t *testing.T) {
	f := setupWebhookTest(t)

	_, err := f.svc.SetSecret(context.Background(), SetWebhookSecretInput{
		UserID: testUserID, AutomationSyncID: automationSyncID,
		Secret: strings.Repeat("a", automation_entity.MaxWebhookSecretBytes+1),
	})

	var httpErr *httputils.Error
	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusBadRequest, httpErr.Status)
	assert.Equal(t, code.AutomationWebhookSecretTooLong, httpErr.Code)
}

// Given 没开过地址 When SetSecret Then 404：签名密钥挂在地址那一行上。
func TestWebhookSetSecret_GivenNoRow_ThenNotFound(t *testing.T) {
	f := setupWebhookTest(t)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil)
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(nil, nil)

	_, err := f.svc.SetSecret(context.Background(), SetWebhookSecretInput{
		UserID: testUserID, AutomationSyncID: automationSyncID, Secret: "s3cr3t",
	})

	assert.Equal(t, http.StatusNotFound, statusOf(err))
}

// Given 一个不认识的地址 When Ingest Then 同一个「没有这条地址」的答案；形状都不对的
// token 根本不必查库。
func TestWebhookIngest_GivenAnUnknownOrMalformedToken_ThenNotFound(t *testing.T) {
	f := setupWebhookTest(t)
	f.hooks.EXPECT().FindByDigest(gomock.Any(), automation_entity.WebhookTokenDigest(testHookToken)).
		Return(nil, nil)

	_, err := f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Body: strings.NewReader(`{}`), ContentLength: 2,
	})
	assert.ErrorIs(t, err, ErrHookNotFound)

	_, err = f.svc.Ingest(context.Background(), IngestHookInput{
		Token: "not a token", Body: strings.NewReader(`{}`), ContentLength: 2,
	})
	assert.ErrorIs(t, err, ErrHookNotFound)
}

// Given 自动化已删除 / 停用 / 关掉了 Webhook When Ingest Then 同样是那个 404：不透露
// 地址为什么失效。
func TestWebhookIngest_GivenAnAutomationThatNoLongerAccepts_ThenNotFound(t *testing.T) {
	cases := map[string]*sync_entity.SyncObject{
		"deleted":        func() *sync_entity.SyncObject { o := webhookAutomation(true, true); o.DeletedAt = 1; return o }(),
		"disabled":       webhookAutomation(false, true),
		"webhook off":    webhookAutomation(true, false),
		"missing object": nil,
	}
	for name, obj := range cases {
		t.Run(name, func(t *testing.T) {
			f := setupWebhookTest(t)
			f.hooks.EXPECT().FindByDigest(gomock.Any(), gomock.Any()).
				Return(webhookRow(t, f.sealFor(t, testHookToken), ""), nil)
			f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(obj, nil)

			_, err := f.svc.Ingest(context.Background(), IngestHookInput{Token: testHookToken})

			assert.ErrorIs(t, err, ErrHookNotFound)
			assert.Empty(t, f.inbox.inputs)
		})
	}
}

// Given 设了签名密钥 When 缺签名 / 签名不对 Then 401，事件一个都不排；签对了就按 webhook
// 来源入队，账号取自那一行。
func TestWebhookIngest_GivenASecret_ThenSignatureRequired(t *testing.T) {
	f := setupWebhookTest(t)
	body := []byte(`{"action":"opened"}`)
	row := webhookRow(t, f.sealForUser(t, 9, testHookToken), f.sealForUser(t, 9, "s3cr3t"))
	row.UserID = 9
	f.hooks.EXPECT().FindByDigest(gomock.Any(), gomock.Any()).Return(row, nil).Times(3)
	f.objects.EXPECT().Find(gomock.Any(), int64(9), automationSyncID).
		Return(webhookAutomation(true, true), nil).Times(3)

	_, err := f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Body: bytes.NewReader(body), ContentLength: int64(len(body)),
	})
	assert.ErrorIs(t, err, ErrHookUnauthorized, "缺签名")

	_, err = f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Body: bytes.NewReader(body), ContentLength: int64(len(body)),
		Signature: automation_entity.SignWebhookBody("wrong", body),
	})
	assert.ErrorIs(t, err, ErrHookUnauthorized, "签名不对")
	assert.Empty(t, f.inbox.inputs)

	eventID, err := f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Body: bytes.NewReader(body), ContentLength: int64(len(body)),
		Signature: automation_entity.SignWebhookBody("s3cr3t", body),
		Headers:   map[string]string{"X-GitHub-Event": "pull_request"},
	})

	require.NoError(t, err)
	assert.Equal(t, testEventID, eventID)
	require.Len(t, f.inbox.inputs, 1)
	assert.Equal(t, int64(9), f.inbox.inputs[0].UserID, "账号来自地址那一行，不来自请求")
	assert.Equal(t, automationSyncID, f.inbox.inputs[0].AutomationSyncID)
	assert.Equal(t, syncwire.AutomationEventSourceWebhook, f.inbox.inputs[0].Source)
	assert.Equal(t, body, f.inbox.inputs[0].Body)
	assert.Equal(t, map[string]string{"X-GitHub-Event": "pull_request"}, f.inbox.inputs[0].Headers)
}

// Given 没设签名密钥 When Ingest Then 不校验签名，请求头与正文原样交给收件箱。
func TestWebhookIngest_GivenNoSecret_ThenAcceptedWithoutSignature(t *testing.T) {
	f := setupWebhookTest(t)
	f.hooks.EXPECT().FindByDigest(gomock.Any(), gomock.Any()).
		Return(webhookRow(t, f.sealFor(t, testHookToken), ""), nil)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil)

	eventID, err := f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Headers: map[string]string{"X-GitHub-Delivery": "d1"},
		Body: strings.NewReader(`{}`), ContentLength: 2,
	})

	require.NoError(t, err)
	assert.Equal(t, testEventID, eventID)
	require.Len(t, f.inbox.inputs, 1)
	assert.Equal(t, map[string]string{"X-GitHub-Delivery": "d1"}, f.inbox.inputs[0].Headers)
}

// countingBody 记下到底被读了多少字节：入口的正文上限要证明「没有把整份正文读进来」，
// 也要证明未知 token 的请求一个字节都不读。
type countingBody struct {
	reader io.Reader
	read   int64
}

func (c *countingBody) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	c.read += int64(n)
	return n, err
}

// Given 一条超过 256 KiB 的正文 When 打到入口 Then 超限，且不把整份正文读进来：声明了长度
// 的按长度当场拒（一个字节都不读），分块传的读满上限加一字节就停。
func TestWebhookIngest_GivenAnOversizedBody_ThenTooLargeWithoutReadingItAll(t *testing.T) {
	f := setupWebhookTest(t)
	f.hooks.EXPECT().FindByDigest(gomock.Any(), gomock.Any()).
		Return(webhookRow(t, f.sealFor(t, testHookToken), ""), nil).Times(2)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil).Times(2)

	declared := &countingBody{reader: strings.NewReader(strings.Repeat("a", 4096))}
	_, err := f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Body: declared, ContentLength: syncwire.AutomationEventBodyLimit + 1,
	})
	assert.ErrorIs(t, err, ErrHookTooLarge)
	assert.Zero(t, declared.read, "声明了长度的超限正文一个字节都不读")

	chunked := &countingBody{reader: strings.NewReader(strings.Repeat("a", syncwire.AutomationEventBodyLimit+4096))}
	_, err = f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Body: chunked, ContentLength: -1,
	})
	assert.ErrorIs(t, err, ErrHookTooLarge)
	assert.Equal(t, int64(syncwire.AutomationEventBodyLimit)+1, chunked.read, "读满上限加一字节就停")
	assert.Empty(t, f.inbox.inputs)
}

// 正文大小的判定排在「这条地址收不收」之后：未知 token 的请求一个字节都不读。
func TestWebhookIngest_GivenAnUnknownTokenWithABigBody_ThenNotFoundWithoutReading(t *testing.T) {
	f := setupWebhookTest(t)
	f.hooks.EXPECT().FindByDigest(gomock.Any(), gomock.Any()).Return(nil, nil)
	body := &countingBody{reader: strings.NewReader(strings.Repeat("a", 4096))}

	_, err := f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Body: body, ContentLength: syncwire.AutomationEventBodyLimit + 1,
	})

	assert.ErrorIs(t, err, ErrHookNotFound)
	assert.Zero(t, body.read)
}

// Given 自动化开着 Webhook 但没有执行设备 When 带着超大正文或错签名打入口 Then 在读正文与验签
// 之前就折成同一个 404，不通过 413 / 401 暴露这条 token 存在或设了密钥。
func TestWebhookIngest_GivenNoExecutionDevice_ThenNotFoundBeforeReadingBodyOrCheckingSignature(t *testing.T) {
	f := setupWebhookTest(t)
	obj := webhookAutomation(true, true)
	obj.Payload = `{"name":"review","enabled":true,"execution_device_fingerprint":"",` +
		`"session_device_fingerprint":"","schedule_enabled":false,` +
		`"schedule_timezone":"Asia/Shanghai","webhook_enabled":true,"source_enabled":false}`
	row := webhookRow(t, f.sealFor(t, testHookToken), f.sealFor(t, "s3cr3t"))
	f.hooks.EXPECT().FindByDigest(gomock.Any(), gomock.Any()).Return(row, nil).Times(2)
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(obj, nil).Times(2)

	big := &countingBody{reader: strings.NewReader(strings.Repeat("a", 4096))}
	_, err := f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Body: big, ContentLength: syncwire.AutomationEventBodyLimit + 1,
	})
	assert.ErrorIs(t, err, ErrHookNotFound, "超大正文也不能变成 413")
	assert.Zero(t, big.read)

	_, err = f.svc.Ingest(context.Background(), IngestHookInput{
		Token: testHookToken, Body: strings.NewReader(`{}`), ContentLength: 2, Signature: "sha256=deadbeef",
	})
	assert.ErrorIs(t, err, ErrHookNotFound, "错签名也不能变成 401")
	assert.Empty(t, f.inbox.inputs)
}

// Given 签名密钥本来就是空的 When 再次清空 Then 幂等返回成功且不发无变化的 UPDATE
// （MySQL 默认 RowsAffected 只计值变化的行，同毫秒重复清空会误判成 404）。
func TestWebhookSetSecret_GivenAlreadyEmptySecret_ThenIdempotentWithoutNoopUpdate(t *testing.T) {
	f := setupWebhookTest(t)
	row := webhookRow(t, f.sealFor(t, testHookToken), "")
	f.objects.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).
		Return(webhookAutomation(true, true), nil)
	f.hooks.EXPECT().Find(gomock.Any(), testUserID, automationSyncID).Return(row, nil)

	hook, err := f.svc.SetSecret(context.Background(), SetWebhookSecretInput{
		UserID: testUserID, AutomationSyncID: automationSyncID, Secret: "",
	})
	require.NoError(t, err)
	assert.False(t, hook.HasSecret)
	assert.Equal(t, testWebhookURL+automation_entity.WebhookPathPrefix+testHookToken, hook.URL)
}
