package activity_entity

// TokenDailyBucket 是 token 用量日滚存的一行：某账号、某天、某台机器、某个维度组合下的
// 五格用量。与会话数（DailyBucket）分表：两者的「哪一天」不同（用量按发生日，会话按
// 建立日），拉取与失败也互不影响。
//
// 同样只有日期、维度与数字。五个字符串维度上的空串都是有含义的值；Subagent 区分主线
// 与子代理。一笔记账只落进一个组合，按任意维度子集求和都是对的。
type TokenDailyBucket struct {
	ID     int64 `gorm:"column:id;primaryKey;autoIncrement"`
	UserID int64 `gorm:"column:user_id"`
	// Day 是 "2006-01-02"，按服务端时区切（char(10)，理由同 DailyBucket.Day）。
	Day             string `gorm:"column:day"`
	PeerFingerprint string `gorm:"column:peer_fingerprint"`
	AgentSyncID     string `gorm:"column:agent_sync_id;default:''"`
	BackendType     string `gorm:"column:backend_type;default:''"`
	ProviderKey     string `gorm:"column:provider_key;default:''"`
	ModelKey        string `gorm:"column:model_key;default:''"`
	ProjectSyncID   string `gorm:"column:project_sync_id;default:''"`
	Subagent        bool   `gorm:"column:subagent;default:false"`
	// InputTokens 只含未命中缓存的输入。
	InputTokens        int64 `gorm:"column:input_tokens;default:0"`
	OutputTokens       int64 `gorm:"column:output_tokens;default:0"`
	CacheReadTokens    int64 `gorm:"column:cache_read_tokens;default:0"`
	CacheWrite5mTokens int64 `gorm:"column:cache_write_5m_tokens;default:0"`
	CacheWrite1hTokens int64 `gorm:"column:cache_write_1h_tokens;default:0"`
	Createtime         int64 `gorm:"column:createtime;default:0"`
	Updatetime         int64 `gorm:"column:updatetime;default:0"`
	// DimsHash 是数据库算的生成列（唯一键的一部分），只读。
	DimsHash []byte `gorm:"column:dims_hash;->"`
}

func (*TokenDailyBucket) TableName() string { return "agent_token_daily" }

// TokenCursor 是一台机器的用量取到了账本的哪一笔，以及取的时候用的下界与时区。
// 下界提前或时区变了，这个游标作废（从 0 重取）。
type TokenCursor struct {
	ID              int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID          int64  `gorm:"column:user_id"`
	PeerFingerprint string `gorm:"column:peer_fingerprint"`
	// RecordCursor 是机器上账本的游标，0 = 还没取过。
	RecordCursor int64 `gorm:"column:record_cursor;default:0"`
	// SinceDay 是取数时的回填下界，空串 = 没有下界。
	SinceDay   string `gorm:"column:since_day;default:''"`
	TimeZone   string `gorm:"column:time_zone;default:''"`
	Createtime int64  `gorm:"column:createtime;default:0"`
	Updatetime int64  `gorm:"column:updatetime;default:0"`
}

func (*TokenCursor) TableName() string { return "agent_token_cursors" }
