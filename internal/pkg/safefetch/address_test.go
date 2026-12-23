package safefetch

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const publicIP = "93.184.216.34"

func staticLookup(ips ...string) LookupIPFunc {
	return func(context.Context, string) ([]net.IPAddr, error) {
		out := make([]net.IPAddr, 0, len(ips))
		for _, s := range ips {
			out = append(out, net.IPAddr{IP: net.ParseIP(s)})
		}
		return out, nil
	}
}

func TestResolve_RejectsInvalidSchemesAndUserinfo(t *testing.T) {
	cases := map[string]string{
		"empty":         "",
		"http scheme":   "http://github.com/org/repo.git",
		"ssh scheme":    "ssh://git@github.com/org/repo.git",
		"scp style":     "git@github.com:org/repo.git",
		"file scheme":   "file:///etc/passwd",
		"userinfo":      "https://user:pass@github.com/org/repo.git",
		"username only": "https://token@github.com/org/repo.git",
		"empty host":    "https:///org/repo.git",
		"control char":  "https://github.com/org/repo\n.git",
		"fragment":      "https://github.com/org/repo.git#main",
		"bad port":      "https://github.com:70000/org/repo.git",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Resolve(context.Background(), raw, false, staticLookup(publicIP))
			assert.ErrorIs(t, err, ErrInvalidURL)
			assert.ErrorIs(t, CheckURL(raw), ErrInvalidURL)
		})
	}
	assert.NoError(t, CheckURL("https://github.com:8443/org/repo.git?x=1"))
}

func TestResolve_BlocksEveryNonPublicAddress(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "::1", "10.0.0.5", "172.16.0.1", "192.168.1.10",
		"169.254.169.254", "100.100.100.200", "168.63.129.16", "fd00:ec2::254",
		"fe80::1", "fec0::1", "fc00::1", "100.64.0.1", "0.0.0.0", "255.255.255.255",
		"224.0.0.1", "ff02::1", "192.88.99.1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:0:127.0.0.1",
		"64:ff9b::127.0.0.1", "64:ff9b:1::1", "2002:7f00:1::1", "2001:0:7f00:1::1",
		"::127.0.0.1", "::0.0.0.2", "2001:db8::1", "3fff::1",
	}
	for _, ip := range blocked {
		t.Run(ip, func(t *testing.T) {
			_, err := Resolve(context.Background(), "https://git.example.com/a", false, staticLookup(ip))
			assert.ErrorIs(t, err, ErrAddressBlocked)
			// 一个公网地址掩护不了同一次解析里的内网地址。
			_, err = Resolve(context.Background(), "https://git.example.com/a", false, staticLookup(publicIP, ip))
			assert.ErrorIs(t, err, ErrAddressBlocked)
		})
	}
}

func TestResolve_ChecksAddressLiteralsIncludingZones(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "[::1]", "[::ffff:10.0.0.1]", "[2002:7f00:1::1%25eth0]"} {
		t.Run(host, func(t *testing.T) {
			_, err := Resolve(context.Background(), "https://"+host+"/a", false, staticLookup(publicIP))
			assert.ErrorIs(t, err, ErrAddressBlocked)
		})
	}
}

func TestResolve_AllowPrivateSkipsOnlyTheAddressCheck(t *testing.T) {
	target, err := Resolve(context.Background(), "https://git.example.com:8443/org/repo.git", true, staticLookup("127.0.0.1"))
	require.NoError(t, err)
	assert.Equal(t, "git.example.com:8443:127.0.0.1", target.CurloptResolve())

	_, err = Resolve(context.Background(), "http://git.example.com/org/repo.git", true, staticLookup("127.0.0.1"))
	assert.ErrorIs(t, err, ErrInvalidURL)
}

func TestResolve_PinsAllAddresses(t *testing.T) {
	target, err := Resolve(context.Background(), "https://github.com/org/repo.git", false,
		staticLookup("2001:4860:4860::8888", publicIP))
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/org/repo.git", target.URL)
	assert.Equal(t, "github.com:443:[2001:4860:4860::8888],"+publicIP, target.CurloptResolve())
}

func TestResolve_EmptyLookupReturnsRealError(t *testing.T) {
	_, err := Resolve(context.Background(), "https://git.example.com/org/repo.git", false, staticLookup())
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "%!w(<nil>)")
}
