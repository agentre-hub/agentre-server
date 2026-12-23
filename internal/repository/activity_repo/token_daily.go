package activity_repo

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/cago-frame/cago/database/db"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
)

//go:generate mockgen -source token_daily.go -destination mock_activity_repo/mock_token_daily.go

// TokenDailyRepo 是 token 用量两张表（agent_token_daily、agent_token_cursors）的数据访问。
type TokenDailyRepo interface {
	// ReplaceBucketsFrom 用一台机器的一份完整答复替换它 day >= fromDay 的行；fromDay
	// 为空串时替换这台机器的全部行。buckets 为空时只删。账号与机器取参数里的这两个，
	// 载荷里的同名字段不作数。
	ReplaceBucketsFrom(
		ctx context.Context, userID int64, peerFingerprint, fromDay string,
		buckets []*activity_entity.TokenDailyBucket,
	) error
	// ListLastDay 交出这台机器存着的最后一天的全部行；一行都没有时为空。
	ListLastDay(ctx context.Context, userID int64, peerFingerprint string) ([]*activity_entity.TokenDailyBucket, error)
	// GetCursor 交出这台机器的游标；没有行时返回零值（RecordCursor=0）。
	GetCursor(ctx context.Context, userID int64, peerFingerprint string) (activity_entity.TokenCursor, error)
	// SaveCursor 按 (user_id, peer_fingerprint) upsert 游标。
	SaveCursor(ctx context.Context, cursor *activity_entity.TokenCursor) error
	// DeleteByUser 删掉这个账号的全部用量行与游标。
	DeleteByUser(ctx context.Context, userID int64) error
	// SumByDims 按给定的维度分组，把五格各自求和；没要的维度在结果里是零值。维度任选
	// 自 DimDay、DimAgent、DimProvider、DimModel、DimProject、DimMachine、DimSubagent，
	// 至少一个。不排序。任一格的合计超出 int64 时报错。
	SumByDims(ctx context.Context, q DailyQuery, dims ...Dim) ([]*activity_entity.TokenDailyBucket, error)
	// FirstDay 是区间内最早有用量的那天，没有时为空串。
	FirstDay(ctx context.Context, q DailyQuery) (string, error)
	// ListUsedModels 列出这个账号出现过的「供应商 × 模型」，模型是记账时的原名。
	ListUsedModels(ctx context.Context, userID int64) ([]UsedModel, error)
	// ListCursors 列出这个账号每台上报过的机器的游标；Updatetime 是最近一次成功拉取。
	ListCursors(ctx context.Context, userID int64) ([]*activity_entity.TokenCursor, error)
}

// UsedModel 是一对用过的供应商与模型，空串同样是有含义的值。
type UsedModel struct {
	ProviderKey string `gorm:"column:provider_key"`
	ModelKey    string `gorm:"column:model_key"`
}

var defaultTokenDaily TokenDailyRepo

func TokenDaily() TokenDailyRepo          { return defaultTokenDaily }
func RegisterTokenDaily(i TokenDailyRepo) { defaultTokenDaily = i }
func NewTokenDaily() TokenDailyRepo       { return &tokenDailyRepo{} }

// tokenInsertBatch 是一条 INSERT 里的行数：16 列乘上它远在占位符上限 65535 之内。
const tokenInsertBatch = 1000

type tokenDailyRepo struct{}

// ReplaceBucketsFrom 在一个事务里先删这一段、再分批写这一段。
func (r *tokenDailyRepo) ReplaceBucketsFrom(
	ctx context.Context, userID int64, peerFingerprint, fromDay string,
	buckets []*activity_entity.TokenDailyBucket,
) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		scoped := tx.Where("user_id=? AND peer_fingerprint=?", userID, peerFingerprint)
		if fromDay != "" {
			scoped = scoped.Where("day>=?", fromDay)
		}
		if err := scoped.Delete(&activity_entity.TokenDailyBucket{}).Error; err != nil {
			return err
		}
		rows := make([]*activity_entity.TokenDailyBucket, 0, len(buckets))
		for _, b := range buckets {
			row := *b
			row.UserID = userID
			row.PeerFingerprint = peerFingerprint
			rows = append(rows, &row)
		}
		for batch := range slices.Chunk(rows, tokenInsertBatch) {
			if err := tx.Create(batch).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *tokenDailyRepo) ListLastDay(
	ctx context.Context, userID int64, peerFingerprint string,
) ([]*activity_entity.TokenDailyBucket, error) {
	latest := db.Ctx(ctx).Model(&activity_entity.TokenDailyBucket{}).Select("MAX(day)").
		Where("user_id=? AND peer_fingerprint=?", userID, peerFingerprint)
	var out []*activity_entity.TokenDailyBucket
	if err := db.Ctx(ctx).Where("user_id=? AND peer_fingerprint=? AND day=(?)", userID, peerFingerprint, latest).
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *tokenDailyRepo) GetCursor(
	ctx context.Context, userID int64, peerFingerprint string,
) (activity_entity.TokenCursor, error) {
	var out activity_entity.TokenCursor
	if err := db.Ctx(ctx).Where("user_id=? AND peer_fingerprint=?", userID, peerFingerprint).
		Limit(1).Find(&out).Error; err != nil {
		return activity_entity.TokenCursor{}, err
	}
	return out, nil
}

// SaveCursor 只在表上恰好一个唯一键时安全：uk_agent_token_cursors_identity。
func (r *tokenDailyRepo) SaveCursor(ctx context.Context, cursor *activity_entity.TokenCursor) error {
	row := *cursor
	return db.Ctx(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "peer_fingerprint"}},
		DoUpdates: clause.AssignmentColumns([]string{"record_cursor", "since_day", "time_zone", "updatetime"}),
	}).Create(&row).Error
}

func (r *tokenDailyRepo) DeleteByUser(ctx context.Context, userID int64) error {
	return db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("user_id=?", userID).Delete(&activity_entity.TokenDailyBucket{}).Error; err != nil {
			return err
		}
		return tx.Where("user_id=?", userID).Delete(&activity_entity.TokenCursor{}).Error
	})
}

// tokenDims 是 SumByDims 认得的维度与它们的列。
var tokenDims = map[Dim]string{
	DimDay:      "day",
	DimAgent:    "agent_sync_id",
	DimProvider: "provider_key",
	DimModel:    "model_key",
	DimProject:  "project_sync_id",
	DimMachine:  "peer_fingerprint",
	DimSubagent: "subagent",
}

var tokenCells = []string{
	"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens",
}

func (r *tokenDailyRepo) SumByDims(
	ctx context.Context, q DailyQuery, dims ...Dim,
) ([]*activity_entity.TokenDailyBucket, error) {
	if len(dims) == 0 {
		return nil, errors.New("activity_repo: SumByDims needs at least one dimension")
	}
	tx := q.scope(db.Ctx(ctx).Model(&activity_entity.TokenDailyBucket{}))
	columns := make([]string, 0, len(dims)+len(tokenCells))
	for _, d := range dims {
		column, ok := tokenDims[d]
		if !ok {
			return nil, fmt.Errorf("activity_repo: unknown token dimension %d", d)
		}
		columns = append(columns, column)
		tx = tx.Group(column)
	}
	for _, cell := range tokenCells {
		columns = append(columns, "SUM("+cell+") AS "+cell)
	}
	var out []*activity_entity.TokenDailyBucket
	if err := tx.Select(strings.Join(columns, ", ")).Scan(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// FirstDay 沿 (user_id, day, …) 唯一键取第一行。投影另起别名，ORDER BY 才认列而不是别名。
func (r *tokenDailyRepo) FirstDay(ctx context.Context, q DailyQuery) (string, error) {
	var row struct {
		FirstDay string `gorm:"column:first_day"`
	}
	if err := q.scope(db.Ctx(ctx).Model(&activity_entity.TokenDailyBucket{})).
		Select("day AS first_day").Order("day").Limit(1).Scan(&row).Error; err != nil {
		return "", err
	}
	return row.FirstDay, nil
}

func (r *tokenDailyRepo) ListUsedModels(ctx context.Context, userID int64) ([]UsedModel, error) {
	var out []UsedModel
	if err := db.Ctx(ctx).Model(&activity_entity.TokenDailyBucket{}).Distinct("provider_key", "model_key").
		Where("user_id=?", userID).Scan(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *tokenDailyRepo) ListCursors(ctx context.Context, userID int64) ([]*activity_entity.TokenCursor, error) {
	var out []*activity_entity.TokenCursor
	if err := db.Ctx(ctx).Where("user_id=?", userID).Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}
