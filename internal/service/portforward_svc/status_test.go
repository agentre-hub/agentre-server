package portforward_svc

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStatusForHost(t *testing.T) {
	tests := []struct {
		name   string
		domain string
		host   string
		want   Status
	}{
		{
			name:   "未设置转发域",
			domain: "",
			host:   "app.example.com",
			want:   Status{Enabled: false, SameSite: false},
		},
		{
			name:   "子域同属一个可注册域名",
			domain: "fw.example.com",
			host:   "app.example.com",
			want:   Status{Enabled: true, SameSite: true},
		},
		{
			name:   "同段写法与控制台同属一个可注册域名",
			domain: "*-fw.example.com",
			host:   "app.example.com",
			want:   Status{Enabled: true, SameSite: true},
		},
		{
			name:   "同站但端口不同",
			domain: "fw.example.com:8443",
			host:   "APP.Example.COM.:443",
			want:   Status{Enabled: true, SameSite: true},
		},
		{
			name:   "不同可注册域名",
			domain: "fw.example.com",
			host:   "app.example.org",
			want:   Status{Enabled: true, SameSite: false},
		},
		{
			name:   "IP 访问不同站",
			domain: "fw.example.com",
			host:   "192.168.1.2:8443",
			want:   Status{Enabled: true, SameSite: false},
		},
		{
			name:   "公网后缀不是可注册域名",
			domain: "fw.example.co.uk",
			host:   "a.co.uk",
			want:   Status{Enabled: true, SameSite: false},
		},
		{
			name:   "多段后缀上仍按 eTLD+1 判断",
			domain: "fw.example.co.uk",
			host:   "app.example.co.uk",
			want:   Status{Enabled: true, SameSite: true},
		},
		{
			name:   "两个不同的 github.io 站点不同站",
			domain: "fw.foo.github.io",
			host:   "app.bar.github.io",
			want:   Status{Enabled: true, SameSite: false},
		},
		{
			name:   "localhost 与 fw.localhost 不同站，浏览器不收内嵌页面的 cookie",
			domain: "fw.localhost",
			host:   "localhost:8443",
			want:   Status{Enabled: true, SameSite: false},
		},
		{
			name:   "localhost 的不同子域之间不同站",
			domain: "fw.localhost",
			host:   "app.localhost:5173",
			want:   Status{Enabled: true, SameSite: false},
		},
		{
			name:   "localhost 与普通域名不同站",
			domain: "fw.example.com",
			host:   "localhost:8443",
			want:   Status{Enabled: true, SameSite: false},
		},
		{
			name:   "主机为空时不同站",
			domain: "fw.example.com",
			host:   "",
			want:   Status{Enabled: true, SameSite: false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setPortForwardDomain(t, tt.domain)
			assert.Equal(t, tt.want, StatusForHost(tt.host))
		})
	}
}
