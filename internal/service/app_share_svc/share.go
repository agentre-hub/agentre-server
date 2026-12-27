// Package app_share_svc 编排应用分享的管理生命周期（开、关、换地址、密码、有效期、内容更新、删除）
// 与匿名访问判定（限流、密码校验与锁定、可用性检查、计数）。
package app_share_svc

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/dberr"
	"github.com/agentre-hub/agentre-server/internal/pkg/hashutil"
	"github.com/agentre-hub/agentre-server/internal/repository/app_share_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/portforward_svc"
)

const (
	uniqueKeyPrefix            = "uk_app_shares_prefix"
	uniqueKeyTarget            = "uk_app_shares_target"
	maxPrefixCollisions        = 5
	defaultPerShareClientQuota = int64(300)
	defaultPerShareQuota       = int64(3000)
	defaultPasswordMaxFail     = int64(5)
	defaultPasswordWindow      = 10 * time.Minute
	defaultPasswordLockout     = 10 * time.Minute
	defaultAuthCookieTTL       = 24 * time.Hour
)

// Config 是应用分享服务的运行配置。
type Config struct {
	PublicURL               string
	PerShareClientRateLimit int64
	PerShareRateLimit       int64
	PasswordMaxAttempts     int64
	PasswordWindow          time.Duration
	PasswordLockout         time.Duration
	AuthCookieTTL           time.Duration
}

func (c Config) withDefaults() Config {
	if c.PerShareClientRateLimit <= 0 {
		c.PerShareClientRateLimit = defaultPerShareClientQuota
	}
	if c.PerShareRateLimit <= 0 {
		c.PerShareRateLimit = defaultPerShareQuota
	}
	if c.PasswordMaxAttempts <= 0 {
		c.PasswordMaxAttempts = defaultPasswordMaxFail
	}
	if c.PasswordWindow <= 0 {
		c.PasswordWindow = defaultPasswordWindow
	}
	if c.PasswordLockout <= 0 {
		c.PasswordLockout = defaultPasswordLockout
	}
	if c.AuthCookieTTL <= 0 {
		c.AuthCookieTTL = defaultAuthCookieTTL
	}
	return c
}

// ShareView 是服务层返回给控制器的分享视图，不含密码摘要。
type ShareView struct {
	ID                int64
	Kind              string
	Ref               string
	DeviceFingerprint string
	MappingID         int64
	Prefix            string
	URL               string
	Status            string
	HasPassword       bool
	ExpiresAt         int64
	OpenCount         int64
	VisitorAware      bool
	UsesAgents        bool
	AgentAck          bool
	Title             string
	ContentSHA256     string
	CreatedAt         int64
	UpdatedAt         int64
}

// OpenInput 是创建或重新打开分享的入参。
type OpenInput struct {
	Kind              string
	Ref               string
	DeviceFingerprint string
	MappingID         int64
	Title             string
	Password          string
	Expiry            string
	VisitorAware      bool
	UsesAgents        bool
	AgentAck          bool
	HTML              string
}

// UpdateInput 是更新分享配置的入参；指针字段为 nil 表示保持原值不变。
type UpdateInput struct {
	Status       *string
	RotatePrefix bool
	Password     *string
	Expiry       *string
	Title        *string
	MappingID    *int64
	VisitorAware *bool
	UsesAgents   *bool
	AgentAck     *bool
	HTML         *string
}

// Shares 负责应用分享的管理与匿名访问。
type Shares struct {
	cfg             Config
	repo            app_share_repo.AppShareRepo
	rc              *goredis.Client
	now             func() int64
	bcryptCost      int
	comparePassword func(hash, password []byte) error
}

// New 构造应用分享服务。
func New(cfg Config, repo app_share_repo.AppShareRepo, rc *goredis.Client) *Shares {
	return &Shares{
		cfg:             cfg.withDefaults(),
		repo:            repo,
		rc:              rc,
		now:             func() int64 { return time.Now().UnixMilli() },
		bcryptCost:      bcrypt.DefaultCost,
		comparePassword: bcrypt.CompareHashAndPassword,
	}
}

var defaultShares *Shares

func Default() *Shares     { return defaultShares }
func SetDefault(s *Shares) { defaultShares = s }

func (s *Shares) shareRepo() app_share_repo.AppShareRepo {
	if s.repo != nil {
		return s.repo
	}
	return app_share_repo.Share()
}

// ShareURL 拼出分享访问地址；未配置应用域名时返回空串。
func (s *Shares) ShareURL(prefix string) string {
	domain := portforward_svc.PortForwardDomain()
	if domain == "" || prefix == "" {
		return ""
	}
	scheme := "http"
	var port string
	if pub, err := url.Parse(s.cfg.PublicURL); err == nil && pub.Scheme != "" {
		scheme = pub.Scheme
		port = pub.Port()
	}
	host := prefix + "." + domain
	if port != "" {
		host += ":" + port
	}
	return (&url.URL{Scheme: scheme, Host: host, Path: "/"}).String()
}

func (s *Shares) toView(row *app_share_entity.AppShare) ShareView {
	contentSHA256 := ""
	if row.Kind == app_share_entity.KindWeb {
		contentSHA256 = row.ContentSHA256
	}
	return ShareView{
		ID:                row.ID,
		Kind:              row.Kind,
		Ref:               row.Ref,
		DeviceFingerprint: row.DeviceFingerprint,
		MappingID:         row.MappingID,
		Prefix:            row.Prefix,
		URL:               s.ShareURL(row.Prefix),
		Status:            row.Status,
		HasPassword:       row.HasPassword(),
		ExpiresAt:         row.ExpiresAt,
		OpenCount:         row.OpenCount,
		VisitorAware:      row.VisitorAware,
		UsesAgents:        row.UsesAgents,
		AgentAck:          row.AgentAck,
		Title:             row.Title,
		ContentSHA256:     contentSHA256,
		CreatedAt:         row.Createtime,
		UpdatedAt:         row.Updatetime,
	}
}

// List 返回该账号名下的全部分享记录。
func (s *Shares) List(ctx context.Context, userID int64) ([]ShareView, error) {
	rows, err := s.shareRepo().ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]ShareView, 0, len(rows))
	for _, row := range rows {
		out = append(out, s.toView(row))
	}
	return out, nil
}

// GetByRef 按 (kind, ref, device_fingerprint) 查询一条分享。
// 未配置应用域名时直接返回 503 AppShareDomainNotConfigured，使桌面端与控制台打开分享窗口即可提示原因。
func (s *Shares) GetByRef(
	ctx context.Context, userID int64, kind, ref, deviceFingerprint string,
) (*ShareView, error) {
	if !app_share_entity.ValidKind(kind) || strings.TrimSpace(ref) == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if portforward_svc.PortForwardDomain() == "" {
		return nil, i18n.NewErrorWithStatus(ctx, http.StatusServiceUnavailable, code.AppShareDomainNotConfigured)
	}
	if kind == app_share_entity.KindWeb {
		deviceFingerprint = ""
	}
	row, err := s.shareRepo().FindByTarget(ctx, userID, kind, ref, deviceFingerprint)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, i18n.NewNotFoundError(ctx, code.AppShareNotFound)
	}
	view := s.toView(row)
	return &view, nil
}

// Open 创建或重新打开一条分享。同一目标已有记录时沿用原地址并切回开启状态。
func (s *Shares) Open(ctx context.Context, userID int64, in OpenInput) (*ShareView, error) {
	if portforward_svc.PortForwardDomain() == "" {
		return nil, i18n.NewErrorWithStatus(ctx, http.StatusServiceUnavailable, code.AppShareDomainNotConfigured)
	}
	if !app_share_entity.ValidKind(in.Kind) {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	ref := strings.TrimSpace(in.Ref)
	if ref == "" || len(ref) > app_share_entity.MaxRefLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	title := strings.TrimSpace(in.Title)
	if len(title) > app_share_entity.MaxTitleLen {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}

	var fp string
	var mappingID int64
	switch in.Kind {
	case app_share_entity.KindWeb:
		if err := validateWebHTML(ctx, in.HTML); err != nil {
			return nil, err
		}
		if err := s.requireShareable(ctx, userID, in.Kind, ref, ""); err != nil {
			return nil, err
		}
	case app_share_entity.KindProgram:
		fp = strings.TrimSpace(in.DeviceFingerprint)
		if fp == "" || len(fp) > app_share_entity.MaxFingerprintLen || in.MappingID <= 0 {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		if err := s.requireShareable(ctx, userID, in.Kind, ref, fp); err != nil {
			return nil, err
		}
		if !in.VisitorAware && in.UsesAgents && !in.AgentAck {
			return nil, i18n.NewError(ctx, code.AppShareAgentAckRequired)
		}
		mappingID = in.MappingID
	}

	nowMs := s.now()
	expiresAt, err := computeExpiresAt(ctx, nowMs, in.Expiry)
	if err != nil {
		return nil, err
	}

	var passwordHash string
	if in.Password != "" {
		passwordHash, err = s.hashPassword(ctx, in.Password)
		if err != nil {
			return nil, err
		}
	}

	existing, err := s.shareRepo().FindByTarget(ctx, userID, in.Kind, ref, fp)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return s.reopenExisting(ctx, existing, reopenParams{
			mappingID:    mappingID,
			title:        title,
			passwordHash: passwordHash,
			hasPassword:  in.Password != "",
			expirySet:    in.Expiry != "",
			expiresAt:    expiresAt,
			visitorAware: in.VisitorAware,
			usesAgents:   in.UsesAgents,
			agentAck:     in.AgentAck,
			html:         in.HTML,
			nowMs:        nowMs,
		})
	}

	for attempt := 1; ; attempt++ {
		prefix, err := randomSharePrefix()
		if err != nil {
			return nil, err
		}
		row := &app_share_entity.AppShare{
			UserID:            userID,
			Kind:              in.Kind,
			Ref:               ref,
			DeviceFingerprint: fp,
			MappingID:         mappingID,
			Prefix:            prefix,
			Status:            app_share_entity.StatusOn,
			PasswordHash:      passwordHash,
			ExpiresAt:         expiresAt,
			VisitorAware:      in.VisitorAware,
			UsesAgents:        in.UsesAgents,
			AgentAck:          in.AgentAck,
			Title:             title,
			Createtime:        nowMs,
			Updatetime:        nowMs,
		}
		if row.Kind == app_share_entity.KindWeb {
			row.ContentSHA256 = hashutil.SHA256Hex(in.HTML)
		}
		if passwordHash != "" {
			row.PasswordVersion = 1
		}
		err = db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
			txCtx := db.WithContextDB(ctx, tx)
			if err := s.shareRepo().Create(txCtx, row); err != nil {
				return err
			}
			if row.Kind == app_share_entity.KindWeb {
				return s.shareRepo().UpsertContent(txCtx, &app_share_entity.AppShareContent{
					ShareID:    row.ID,
					UserID:     userID,
					HTML:       in.HTML,
					Updatetime: nowMs,
				})
			}
			return nil
		})
		if err == nil {
			view := s.toView(row)
			return &view, nil
		}
		if dberr.IsDuplicateKey(err, uniqueKeyTarget) {
			winner, ferr := s.shareRepo().FindByTarget(ctx, userID, in.Kind, ref, fp)
			if ferr != nil {
				return nil, ferr
			}
			if winner != nil {
				return s.reopenExisting(ctx, winner, reopenParams{
					mappingID:    mappingID,
					title:        title,
					passwordHash: passwordHash,
					hasPassword:  in.Password != "",
					expirySet:    in.Expiry != "",
					expiresAt:    expiresAt,
					visitorAware: in.VisitorAware,
					usesAgents:   in.UsesAgents,
					agentAck:     in.AgentAck,
					html:         in.HTML,
					nowMs:        nowMs,
				})
			}
			return nil, err
		}
		if dberr.IsDuplicateKey(err, uniqueKeyPrefix) {
			if attempt >= maxPrefixCollisions {
				logger.Ctx(ctx).Error("app share prefix collided too many times",
					zap.Int("attempts", attempt), zap.Error(err))
				return nil, err
			}
			continue
		}
		return nil, err
	}
}

type reopenParams struct {
	mappingID    int64
	title        string
	passwordHash string
	hasPassword  bool
	expirySet    bool
	expiresAt    int64
	visitorAware bool
	usesAgents   bool
	agentAck     bool
	html         string
	nowMs        int64
}

func (s *Shares) reopenExisting(
	ctx context.Context, existing *app_share_entity.AppShare, p reopenParams,
) (*ShareView, error) {
	updated := *existing
	updated.Status = app_share_entity.StatusOn
	if updated.Kind == app_share_entity.KindProgram {
		updated.MappingID = p.mappingID
		updated.VisitorAware = p.visitorAware
		updated.UsesAgents = p.usesAgents
		updated.AgentAck = p.agentAck
		updated.ContentSHA256 = ""
	} else {
		updated.ContentSHA256 = hashutil.SHA256Hex(p.html)
	}
	if p.title != "" {
		updated.Title = p.title
	}
	if p.hasPassword {
		updated.PasswordHash = p.passwordHash
		updated.PasswordVersion++
	}
	if p.expirySet || existing.IsExpired(p.nowMs) {
		updated.ExpiresAt = p.expiresAt
	}
	updated.Updatetime = p.nowMs

	err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := s.shareRepo().Update(txCtx, &updated); err != nil {
			return err
		}
		if updated.Kind == app_share_entity.KindWeb {
			return s.shareRepo().UpsertContent(txCtx, &app_share_entity.AppShareContent{
				ShareID:    updated.ID,
				UserID:     updated.UserID,
				HTML:       p.html,
				Updatetime: p.nowMs,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	view := s.toView(&updated)
	return &view, nil
}

// Update 更新一条分享的开关、地址、密码、有效期或网页内容。
// 关闭分享时会同步删除 server 上保存的网页内容快照。
func (s *Shares) Update(ctx context.Context, userID, shareID int64, in UpdateInput) (*ShareView, error) {
	row, err := s.shareRepo().FindByID(ctx, shareID)
	if err != nil {
		return nil, err
	}
	if row == nil || row.UserID != userID {
		return nil, i18n.NewNotFoundError(ctx, code.AppShareNotFound)
	}

	updated := *row
	nowMs := s.now()

	if in.Status != nil {
		if !app_share_entity.ValidStatus(*in.Status) {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		updated.Status = *in.Status
	}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if len(title) > app_share_entity.MaxTitleLen {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		updated.Title = title
	}
	if in.MappingID != nil && updated.Kind == app_share_entity.KindProgram {
		if *in.MappingID <= 0 {
			return nil, i18n.NewError(ctx, code.InvalidParameter)
		}
		updated.MappingID = *in.MappingID
	}
	if in.VisitorAware != nil {
		updated.VisitorAware = *in.VisitorAware
	}
	if in.UsesAgents != nil {
		updated.UsesAgents = *in.UsesAgents
	}
	if in.AgentAck != nil {
		updated.AgentAck = *in.AgentAck
	}
	if in.Expiry != nil {
		expiresAt, err := computeExpiresAt(ctx, nowMs, *in.Expiry)
		if err != nil {
			return nil, err
		}
		updated.ExpiresAt = expiresAt
	}
	if in.Password != nil {
		if *in.Password == "" {
			if updated.PasswordHash != "" {
				updated.PasswordHash = ""
				updated.PasswordVersion++
			}
		} else {
			hash, err := s.hashPassword(ctx, *in.Password)
			if err != nil {
				return nil, err
			}
			updated.PasswordHash = hash
			updated.PasswordVersion++
		}
	}

	// 开启或换地址都要求服务端已配置应用域名。
	opening := in.Status != nil && *in.Status == app_share_entity.StatusOn
	if (opening || in.RotatePrefix) && portforward_svc.PortForwardDomain() == "" {
		return nil, i18n.NewErrorWithStatus(ctx, http.StatusServiceUnavailable, code.AppShareDomainNotConfigured)
	}

	// 关闭总是允许；会让应用继续或重新被访客看到的改动，都要应用允许分享。
	closing := in.Status != nil && *in.Status == app_share_entity.StatusOff
	if !closing && (opening || in.RotatePrefix || in.HTML != nil) {
		if err := s.requireShareable(ctx, userID, updated.Kind, updated.Ref, updated.DeviceFingerprint); err != nil {
			return nil, err
		}
	}

	if updated.Status == app_share_entity.StatusOn && updated.RequiresAgentAck() && !updated.AgentAck {
		return nil, i18n.NewError(ctx, code.AppShareAgentAckRequired)
	}

	var writeHTML *string
	if in.HTML != nil && updated.Kind == app_share_entity.KindWeb {
		if err := validateWebHTML(ctx, *in.HTML); err != nil {
			return nil, err
		}
		if updated.Status == app_share_entity.StatusOn {
			writeHTML = in.HTML
		}
	}
	// 关闭分享后内容会被删掉；重新打开网页分享时若库里已无内容且未传 html，则拒绝打开。
	if opening && updated.Kind == app_share_entity.KindWeb && writeHTML == nil {
		existingContent, err := s.shareRepo().FindContent(ctx, updated.ID)
		if err != nil {
			return nil, err
		}
		if existingContent == nil {
			return nil, i18n.NewError(ctx, code.AppShareContentRequired)
		}
		if updated.ContentSHA256 == "" {
			updated.ContentSHA256 = hashutil.SHA256Hex(existingContent.HTML)
		}
	}

	updated.Updatetime = nowMs
	switch updated.Kind {
	case app_share_entity.KindWeb:
		if closing {
			updated.ContentSHA256 = ""
		} else if writeHTML != nil {
			updated.ContentSHA256 = hashutil.SHA256Hex(*writeHTML)
		}
	case app_share_entity.KindProgram:
		updated.ContentSHA256 = ""
	}

	attempts := 1
	if in.RotatePrefix {
		attempts = maxPrefixCollisions
	}
	for attempt := 1; attempt <= attempts; attempt++ {
		if in.RotatePrefix {
			prefix, err := randomSharePrefix()
			if err != nil {
				return nil, err
			}
			updated.Prefix = prefix
		}
		err = db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
			txCtx := db.WithContextDB(ctx, tx)
			if err := s.shareRepo().Update(txCtx, &updated); err != nil {
				return err
			}
			if updated.Kind == app_share_entity.KindWeb {
				if closing {
					return s.shareRepo().DeleteContent(txCtx, updated.ID)
				}
				if writeHTML != nil {
					return s.shareRepo().UpsertContent(txCtx, &app_share_entity.AppShareContent{
						ShareID:    updated.ID,
						UserID:     updated.UserID,
						HTML:       *writeHTML,
						Updatetime: nowMs,
					})
				}
			}
			return nil
		})
		if err == nil {
			view := s.toView(&updated)
			return &view, nil
		}
		if in.RotatePrefix && dberr.IsDuplicateKey(err, uniqueKeyPrefix) && attempt < attempts {
			continue
		}
		return nil, err
	}
	return nil, err
}

// UpdateContent 更新网页应用的分享内容快照，地址保持不变。
func (s *Shares) UpdateContent(ctx context.Context, userID, shareID int64, html string) (*ShareView, error) {
	if err := validateWebHTML(ctx, html); err != nil {
		return nil, err
	}
	row, err := s.shareRepo().FindByID(ctx, shareID)
	if err != nil {
		return nil, err
	}
	if row == nil || row.UserID != userID {
		return nil, i18n.NewNotFoundError(ctx, code.AppShareNotFound)
	}
	if row.Kind != app_share_entity.KindWeb || row.Status != app_share_entity.StatusOn {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := s.requireShareable(ctx, userID, row.Kind, row.Ref, ""); err != nil {
		return nil, err
	}
	nowMs := s.now()
	updated := *row
	updated.ContentSHA256 = hashutil.SHA256Hex(html)
	updated.Updatetime = nowMs
	err = db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := s.shareRepo().UpsertContent(txCtx, &app_share_entity.AppShareContent{
			ShareID:    updated.ID,
			UserID:     userID,
			HTML:       html,
			Updatetime: nowMs,
		}); err != nil {
			return err
		}
		return s.shareRepo().Update(txCtx, &updated)
	})
	if err != nil {
		return nil, err
	}
	view := s.toView(&updated)
	return &view, nil
}

// Delete 永久删除一条分享及其保存的网页内容。
func (s *Shares) Delete(ctx context.Context, userID, shareID int64) error {
	row, err := s.shareRepo().FindByID(ctx, shareID)
	if err != nil {
		return err
	}
	if row == nil || row.UserID != userID {
		return i18n.NewNotFoundError(ctx, code.AppShareNotFound)
	}
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := s.shareRepo().DeleteContent(txCtx, shareID); err != nil {
			return err
		}
		return s.shareRepo().Delete(txCtx, shareID)
	})
}

// DeleteByTarget 按目标引用永久删除对应分享及其网页内容；不受应用域名配置状态影响，供应用删除联动调用。
func (s *Shares) DeleteByTarget(
	ctx context.Context, userID int64, kind, ref, deviceFingerprint string,
) error {
	if !app_share_entity.ValidKind(kind) || strings.TrimSpace(ref) == "" {
		return nil
	}
	if kind == app_share_entity.KindWeb {
		deviceFingerprint = ""
	}
	row, err := s.shareRepo().FindByTarget(ctx, userID, kind, ref, deviceFingerprint)
	if err != nil || row == nil {
		return err
	}
	return s.Delete(ctx, userID, row.ID)
}

// PurgeDeviceShares 在撤销设备时删除挂在该设备上的程序应用分享，使分享立即失效。
func (s *Shares) PurgeDeviceShares(ctx context.Context, userID int64, deviceFingerprint string) error {
	if deviceFingerprint == "" {
		return nil
	}
	return s.shareRepo().DeleteByDevice(ctx, userID, deviceFingerprint)
}

func (s *Shares) requireActiveDevice(
	ctx context.Context, userID int64, fingerprint string,
) (*device_entity.Device, error) {
	repo := device_repo.Device()
	if repo == nil {
		return nil, i18n.NewNotFoundError(ctx, code.DeviceNotFound)
	}
	d, err := repo.FindByFingerprint(ctx, userID, fingerprint)
	if err != nil {
		return nil, err
	}
	if !d.UsableBy(userID) {
		return nil, i18n.NewNotFoundError(ctx, code.DeviceNotFound)
	}
	return d, nil
}

func (s *Shares) hashPassword(ctx context.Context, password string) (string, error) {
	if utf8.RuneCountInString(password) < app_share_entity.MinPasswordRunes {
		return "", i18n.NewError(ctx, code.AppSharePasswordTooShort)
	}
	if len(password) > app_share_entity.MaxPasswordBytes {
		return "", i18n.NewError(ctx, code.AppSharePasswordTooLong)
	}
	cost := s.bcryptCost
	if cost == 0 {
		cost = bcrypt.DefaultCost
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

func validateWebHTML(ctx context.Context, html string) error {
	if len(html) == 0 {
		return i18n.NewError(ctx, code.AppShareContentRequired)
	}
	if len(html) > app_share_entity.MaxContentBytes {
		return i18n.NewErrorWithStatus(ctx, http.StatusRequestEntityTooLarge, code.AppShareContentTooLarge)
	}
	return nil
}

func computeExpiresAt(ctx context.Context, nowMs int64, expiry string) (int64, error) {
	dur, ok := app_share_entity.ExpiryDuration(expiry)
	if !ok {
		return 0, i18n.NewError(ctx, code.AppShareInvalidExpiry)
	}
	if dur == 0 {
		return 0, nil
	}
	return nowMs + dur.Milliseconds(), nil
}

// randomSharePrefix 生成形如 s-<20 位小写 base32> 的分享前缀（100 位随机熵）。
func randomSharePrefix() (string, error) {
	buf := make([]byte, 13) // 104 bits -> 21 base32 chars, take first 20 (full 5 bits each)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	enc := strings.ToLower(strings.TrimRight(base32.StdEncoding.EncodeToString(buf), "="))
	return app_share_entity.PrefixTag + enc[:app_share_entity.PrefixRandomLength], nil
}
