package api_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

// goldenPluginArchive 造录制用的插件压缩包；withEntry 为 false 时缺入口网页。
func goldenPluginArchive(withEntry bool) []byte {
	files := [][2]string{
		{"plugin.json", `{"name":"demo-chart","version":"1.2.0","description":"Draws charts","extensions":{"com.agentrehub":{` +
			`"displayName":"Demo Chart","ui":{"api":1,"entry":"ui/index.html","assets":["ui/lib.js"],` +
			`"claims":[{"placement":"tag","name":"demo-chart"},{"placement":"sidebar","name":"demo"}],` +
			`"actions":["expand","message"],"domains":["tiles.example.org"]}}}}`},
		{"ui/lib.js", "lib()"},
	}
	if withEntry {
		files = append(files, [2]string{"ui/index.html", "<!doctype html>"})
	}
	var buf bytes.Buffer
	// 不压缩：校验值进样本，不能随 Go 的压缩实现变化。
	gz, err := gzip.NewWriterLevel(&buf, gzip.NoCompression)
	if err != nil {
		panic(err)
	}
	tw := tar.NewWriter(gz)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: f[0], Mode: 0o644, Size: int64(len(f[1]))}); err != nil {
			panic(err)
		}
		if _, err := tw.Write([]byte(f[1])); err != nil {
			panic(err)
		}
	}
	if err := tw.Close(); err != nil {
		panic(err)
	}
	if err := gz.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func goldenPluginRequest(archive []byte) string {
	sum := sha256.Sum256(archive)
	sha := hex.EncodeToString(sum[:])
	return `{"key":"demo-chart","source":{"type":"index","url":"https://example.com/index.json",` +
		`"archive":"https://example.com/` + sha + `.tar.gz","sha256":"` + sha + `"}}`
}

// installGoldenPluginSource 让插件服务从本机的 TLS 服务取这两个压缩包，不碰外网。
func installGoldenPluginSource(t *testing.T) {
	t.Helper()
	archives := map[string][]byte{}
	for _, withEntry := range []bool{true, false} {
		archive := goldenPluginArchive(withEntry)
		sum := sha256.Sum256(archive)
		archives["/"+hex.EncodeToString(sum[:])+".tar.gz"] = archive
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archives[r.URL.Path])
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	previous := plugin_ui_svc.Default()
	plugin_ui_svc.SetDefault(plugin_ui_svc.New(plugin_ui_svc.Config{
		RootCAs: roots,
		LookupIP: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}))
	t.Cleanup(func() { plugin_ui_svc.SetDefault(previous) })
}
