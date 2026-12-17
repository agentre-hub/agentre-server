package runtimesettings

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// TestDefaults_GivenNothingStored_ThenEqualTodaysCodeDefaults 把 LoadServerConfig 里今天
// 的缺省值抄成预期值：这个包是那些值的唯一真相来源之后，本测试就是「搬家没搬错」的
// 那一颗钉子。
func TestDefaults_GivenNothingStored_ThenEqualTodaysCodeDefaults(t *testing.T) {
	want := Values{
		RegistrationOpen: true,
		SessionTTL:       14 * 24 * time.Hour,
		AccessTTL:        2 * time.Hour,
		RefreshTTL:       30 * 24 * time.Hour,
		DeviceCodeTTL:    10 * time.Minute,
		PollInterval:     5 * time.Second,
		PasskeyMax:       10,
		RateLimit: RateLimit{
			AuthorizePerIP:            3,
			GithubAuthorizePerIP:      10,
			GithubCallbackPerIP:       10,
			PasskeyRegisterPerIP:      10,
			PasskeyRegisterPerAccount: 10,
			PasskeyLoginPerIP:         10,
			IntrospectPerAccount:      300,
			EngineLeasePerDevice:      60,
			AutomationHookPerIP:       600,
			AutomationHookPerToken:    60,
		},
		ReleaseEnabled:  false,
		ReleaseCacheTTL: time.Hour,
		GitQuotaBytes:   5 * 1024 * 1024 * 1024,
	}

	assert.Equal(t, want, Defaults())
}

// TestDefaults_GivenCalledTwice_ThenSlicesAreIndependent 防一次 Defaults 的返回值被调用方
// 就地改掉之后，下一次拿到的缺省值也变了。
func TestDefaults_GivenCalledTwice_WhenFirstResultIsMutated_ThenTheNextIsUnchanged(t *testing.T) {
	first := Defaults()
	first.AllowedEmailDomains = append(first.AllowedEmailDomains, "example.com")
	first.TrustedProxies = append(first.TrustedProxies, "10.0.0.1")

	second := Defaults()
	assert.Empty(t, second.AllowedEmailDomains)
	assert.Empty(t, second.TrustedProxies)
}

func TestSections_GivenNothing_ThenEverySectionInPageOrder(t *testing.T) {
	assert.Equal(t, []string{
		SectionRegistration,
		SectionAuth,
		SectionRateLimit,
		SectionNetwork,
		SectionRelease,
		SectionGit,
	}, Sections())
}
