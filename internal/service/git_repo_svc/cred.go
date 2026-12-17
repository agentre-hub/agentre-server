package git_repo_svc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"
	goredis "github.com/redis/go-redis/v9"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/hashutil"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/personal_token_svc"
)

const (
	// GitCredPrefix 是短期 git 凭据明文前缀，与个人令牌 agr_pat_ 区分，且绝不被其它鉴权入口接受。
	GitCredPrefix = "agr_git_"
	// GitCredUsername 是 Basic 鉴权的展示用户名；服务端校验时忽略用户名。
	GitCredUsername = "agentre"
	// GitCredTTL 是短期 git 凭据的有效期（1 小时）。
	GitCredTTL = time.Hour

	gitCredKeyPrefix = "git_cred:"
	gitCredBytes     = 32
)

type credRecord struct {
	AccountID int64 `json:"account_id"`
	DeviceID  int64 `json:"device_id"`
	ExpiresAt int64 `json:"expires_at"`
}

// CredStore 是短期 git 凭据的持久化接口（生产实现为 Redis）。
type CredStore interface {
	Save(ctx context.Context, hash string, rec credRecord, ttl time.Duration) error
	Load(ctx context.Context, hash string) (*credRecord, error)
}

type redisCredStore struct {
	rc *goredis.Client
}

func newRedisCredStore(rc *goredis.Client) CredStore {
	return &redisCredStore{rc: rc}
}

type memoryCredStore struct {
	mu      sync.Mutex
	records map[string]credRecord
}

// NewMemoryCredStore 返回进程内内存凭据存储，供无 Redis 的单元测试使用。
func NewMemoryCredStore() CredStore {
	return &memoryCredStore{records: map[string]credRecord{}}
}

func (m *memoryCredStore) Save(_ context.Context, hash string, rec credRecord, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.records[hash] = rec
	return nil
}

func (m *memoryCredStore) Load(_ context.Context, hash string) (*credRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.records[hash]
	if !ok {
		return nil, ErrGitUnauthorized
	}
	cp := rec
	return &cp, nil
}

func (r *redisCredStore) Save(ctx context.Context, hash string, rec credRecord, ttl time.Duration) error {
	body, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return r.rc.Set(ctx, gitCredKeyPrefix+hash, body, ttl).Err()
}

func (r *redisCredStore) Load(ctx context.Context, hash string) (*credRecord, error) {
	body, err := r.rc.Get(ctx, gitCredKeyPrefix+hash).Bytes()
	if errors.Is(err, goredis.Nil) {
		return nil, ErrGitUnauthorized
	}
	if err != nil {
		return nil, fmt.Errorf("git_repo_svc: load cred: %w", err)
	}
	var rec credRecord
	if err := json.Unmarshal(body, &rec); err != nil {
		return nil, fmt.Errorf("git_repo_svc: decode cred: %w", err)
	}
	return &rec, nil
}

// IssueCredential 为桌面端或 agentred 签发 1 小时有效的短期 git 凭据。
// cli 设备、个人令牌与浏览器会话一律 403。
func (s *gitRepoSvc) IssueCredential(ctx context.Context, accountID, deviceID int64, deviceKind string) (*Credential, error) {
	if accountID <= 0 || deviceID <= 0 {
		return nil, i18n.NewForbiddenError(ctx, code.Forbidden)
	}
	if deviceKind != device_entity.KindDesktop && deviceKind != device_entity.KindAgentred {
		return nil, i18n.NewForbiddenError(ctx, code.Forbidden)
	}
	if s.creds == nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	buf := make([]byte, gitCredBytes)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	password := GitCredPrefix + base64.RawURLEncoding.EncodeToString(buf)
	expiresAt := s.now() + int64(GitCredTTL/time.Millisecond)
	rec := credRecord{
		AccountID: accountID,
		DeviceID:  deviceID,
		ExpiresAt: expiresAt,
	}
	if err := s.creds.Save(ctx, hashutil.SHA256Hex(password), rec, GitCredTTL); err != nil {
		return nil, err
	}
	return &Credential{
		Username:  GitCredUsername,
		Password:  password,
		ExpiresAt: expiresAt,
	}, nil
}

// AuthenticateGit 核验 /git/* Basic 密码（短期 git 凭据或个人令牌），并复查账号与设备状态。
// 密码只在此处哈希一次按摘要查找，不逐字节比对明文，也不进日志。
func (s *gitRepoSvc) AuthenticateGit(ctx context.Context, password string, needWrite bool) (*GitAuth, error) {
	if password == "" {
		return nil, ErrGitUnauthorized
	}
	if strings.HasPrefix(password, GitCredPrefix) {
		return s.authenticateGitCred(ctx, password)
	}
	if strings.HasPrefix(password, personal_token_svc.TokenPrefix) {
		return s.authenticatePersonalToken(ctx, password, needWrite)
	}
	return nil, ErrGitUnauthorized
}

func (s *gitRepoSvc) authenticateGitCred(ctx context.Context, password string) (*GitAuth, error) {
	if s.creds == nil {
		return nil, ErrGitUnauthorized
	}
	rec, err := s.creds.Load(ctx, hashutil.SHA256Hex(password))
	if err != nil {
		return nil, err
	}
	if rec.ExpiresAt <= s.now() {
		return nil, ErrGitUnauthorized
	}
	if gate := s.accountGate(); gate != nil {
		if err := gate.Check(ctx, rec.AccountID); err != nil {
			return nil, ErrGitUnauthorized
		}
	}
	d, err := device_repo.Device().Find(ctx, rec.DeviceID)
	if err != nil {
		return nil, err
	}
	if d == nil || !d.IsActive() || d.UserID != rec.AccountID ||
		(d.Kind != device_entity.KindDesktop && d.Kind != device_entity.KindAgentred) {
		return nil, ErrGitUnauthorized
	}
	return &GitAuth{
		AccountID: rec.AccountID,
		CanWrite:  true,
	}, nil
}

func (s *gitRepoSvc) authenticatePersonalToken(ctx context.Context, password string, needWrite bool) (*GitAuth, error) {
	pat := s.patResolver()
	if pat == nil {
		return nil, ErrGitUnauthorized
	}
	principal, err := pat.ResolveBearer(ctx, password)
	if errors.Is(err, device_svc.ErrBearerInvalid) {
		return nil, ErrGitUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if gate := s.accountGate(); gate != nil {
		if err := gate.Check(ctx, principal.AccountID); err != nil {
			return nil, ErrGitUnauthorized
		}
	}
	hasWrite := slices.Contains(principal.Scopes, personal_token_entity.ScopeGitWrite)
	hasRead := hasWrite || slices.Contains(principal.Scopes, personal_token_entity.ScopeGitRead)
	if (needWrite && !hasWrite) || (!needWrite && !hasRead) {
		return nil, ErrGitForbidden
	}
	return &GitAuth{
		AccountID: principal.AccountID,
		CanWrite:  hasWrite,
	}, nil
}
