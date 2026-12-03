package device_svc

// Config 是构造期固定的那部分参数。
//
// 有效期与轮询间隔**不在这里**（规格 2026-12-03 决策 8）：它们由管理后台改，签发/判定
// 那一刻从 runtimesettings 取当时生效的值，构造期定死会让改完要重启才生效。
type Config struct {
	VerificationURI string // e.g. "https://server.agentre.dev/device"
}

type AuthorizeInput struct {
	DeviceKind  string
	Fingerprint string
	Platform    string
	Version     string
	// Name 是客户端自报的显示名（通常是主机名），可空 —— 缺省时设备名回退到指纹缩写。
	Name string
}

type AuthorizeOutput struct {
	DeviceCode              string
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	Interval                int
	ExpiresIn               int
}

type TokenOutput struct {
	AccessToken      string
	RefreshToken     string
	ExpiresIn        int
	RefreshExpiresIn int
	DeviceID         int64
}

type PendingInfo struct {
	DeviceKind string
	Platform   string
	Version    string
	// Name 是设备自报的主机名，可为空串；空时由前端回退，服务端不编造。
	Name      string
	ExpiresIn int
}

// MintCLIChildInput 是桌面代签 cli 子设备的入参。
type MintCLIChildInput struct {
	UserID         int64
	CallerDeviceID int64
	Fingerprint    string
	Name           string
}
