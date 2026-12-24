package api_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/redis"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/service/market_svc"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

const (
	goldenPluginSyncID       = "01JZ7W2A8KZ4R5T6Y7U8PLUG01"
	goldenMarketSourceSyncID = "01JZ7W2A8KZ4R5T6Y7U8MSRC01"
	goldenPluginNowMs        = int64(1700000000000)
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

// goldenClaimingPlugin 是账号里一个在 claimedAt 被选择、接管 demo-chart 标签的插件。
func goldenClaimingPlugin(syncID, key string, version int64, enabled bool, claimedAt int64) *sync_entity.SyncObject {
	raw, err := json.Marshal(syncwire.PluginPayload{
		Key: key, Name: "Plugin " + key, Version: "1.0.0", Enabled: enabled, ClaimedAt: claimedAt,
		Source: syncwire.PluginSourceRef{Type: syncwire.PluginSourceIndex, URL: "https://example.com/index.json"},
		Manifest: syncwire.PluginManifest{UI: &syncwire.PluginManifestUI{
			API: 1, Entry: syncwire.PluginUIFile{Path: "ui/index.html", SHA256: strings.Repeat("0", 64), Size: 15},
			Claims: []syncwire.PluginUIClaim{{Placement: syncwire.PluginUIPlacementTag, Name: "demo-chart"}},
		}},
		Placement: syncwire.PluginPlacement{Mode: syncwire.PluginPlacementSession},
	})
	if err != nil {
		panic(err)
	}
	return &sync_entity.SyncObject{
		UserID: goldenUserID, Kind: sync_entity.KindPlugin, SyncID: syncID, Version: version, Payload: string(raw),
	}
}

func goldenPluginInstallRequest(archive []byte, stale bool) string {
	archiveSum := sha256.Sum256(archive)
	archiveSHA := hex.EncodeToString(archiveSum[:])
	entrySum := sha256.Sum256([]byte("<!doctype html>"))
	entrySHA := hex.EncodeToString(entrySum[:])
	if stale {
		entrySHA = "0000000000000000000000000000000000000000000000000000000000000000"
	}
	libSum := sha256.Sum256([]byte("lib()"))
	libSHA := hex.EncodeToString(libSum[:])
	raw, err := json.Marshal(syncwire.PluginInstallRequest{
		Key: "demo-chart",
		Source: syncwire.PluginSourceRef{
			Type:    syncwire.PluginSourceIndex,
			URL:     "https://example.com/index.json",
			Archive: "https://example.com/" + archiveSHA + ".tar.gz",
			SHA256:  archiveSHA,
		},
		Files: []syncwire.PluginUIFile{
			{Path: "ui/index.html", SHA256: entrySHA, Size: int64(len("<!doctype html>"))},
			{Path: "ui/lib.js", SHA256: libSHA, Size: int64(len("lib()"))},
		},
	})
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// goldenMarketSourceObject 是账号里一条指向本机 TLS 索引的自定义市场来源。
func goldenMarketSourceObject() *sync_entity.SyncObject {
	raw, err := json.Marshal(syncwire.PluginSourcePayload{
		Name: "Team Market",
		URL:  "https://example.com/market/index.json",
	})
	if err != nil {
		panic(err)
	}
	return &sync_entity.SyncObject{
		UserID:  goldenUserID,
		Kind:    sync_entity.KindPluginSource,
		SyncID:  goldenMarketSourceSyncID,
		Version: 12,
		Payload: string(raw),
	}
}

// installGoldenPluginSource 让插件与市场服务从本机的 TLS 服务取压缩包与索引，不碰外网。
func installGoldenPluginSource(t *testing.T) {
	t.Helper()
	archives := map[string][]byte{}
	for _, withEntry := range []bool{true, false} {
		archive := goldenPluginArchive(withEntry)
		sum := sha256.Sum256(archive)
		archives["/"+hex.EncodeToString(sum[:])+".tar.gz"] = archive
	}
	validArchive := goldenPluginArchive(true)
	validSum := sha256.Sum256(validArchive)
	validSHA := hex.EncodeToString(validSum[:])
	archives["/market/index.json"] = []byte(`{"plugins":[{"id":"demo-chart","name":"demo-chart","display_name":"Demo Chart","version":"1.2.0","archive":"https://example.com/` + validSHA + `.tar.gz","sha256":"` + validSHA + `"}]}`)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(archives[r.URL.Path])
	}))
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	previous := plugin_ui_svc.Default()
	plugin_ui_svc.SetDefault(plugin_ui_svc.New(plugin_ui_svc.Config{
		DataDir:   t.TempDir(),
		Now:       func() int64 { return goldenPluginNowMs },
		NewSyncID: func(int64) string { return goldenPluginSyncID },
		RootCAs:   roots,
		LookupIP: func(context.Context, string) ([]net.IPAddr, error) {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}))
	t.Cleanup(func() { plugin_ui_svc.SetDefault(previous) })

	prevMarket := market_svc.Default()
	market_svc.SetDefault(market_svc.New(
		market_svc.Config{
			SourceFetcher: plugin_ui_svc.DefaultIndexFetcher(),
			Now:           func() int64 { return goldenPluginNowMs },
		},
		market_svc.NewHTTPUpstream(),
		redis.Default(),
	))
	t.Cleanup(func() { market_svc.SetDefault(prevMarket) })
}
