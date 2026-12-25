// Command pluginreplica 是 e2e 用的第二个 server 副本，连同它的插件来源站。
//
// 正式 server 拒绝内网地址，所以本机的来源站它连不上，这一条也不为测试开口子。副本与正式
// server 用同一份配置、数据库、Redis 与文件目录，走同一棵路由，只有插件来源的域名解析、
// 连接与证书经 plugin_ui_svc.Config 指到本机；除来源站以外的主机一律解析失败，不碰外网。
package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/cago-frame/cago"
	"github.com/cago-frame/cago/configs"
	"github.com/cago-frame/cago/configs/source"
	"github.com/cago-frame/cago/pkg/component"
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_preinstall_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/plugin_ui_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

const (
	// sourceHost 是 httptest 自带证书里的主机名。
	sourceHost = "example.com"
	// publicIP 是来源站解析到的地址：要通过公网地址核对，但从不真的连接它。
	publicIP     = "93.184.216.34"
	readyTimeout = 20 * time.Second
)

// pluginSource 是本机的插件来源站：证书对 sourceHost 有效的 TLS 服务，经真实的 git smart
// HTTP 提供一个仓库。
type pluginSource struct {
	srv    *httptest.Server
	url    string
	caFile string
}

// newPluginSource 把 plugins 目录的内容提交成一个仓库并开始提供；文件都放在 dir 里。
func newPluginSource(plugins, dir string) (*pluginSource, error) {
	work := filepath.Join(dir, "work")
	repos := filepath.Join(dir, "repos")
	if err := os.MkdirAll(repos, 0o700); err != nil {
		return nil, err
	}
	if err := os.CopyFS(work, os.DirFS(plugins)); err != nil {
		return nil, err
	}
	for _, args := range [][]string{
		{"git", "-C", work, "init", "--quiet", "--initial-branch=main"},
		{"git", "-C", work, "add", "--all"},
		{"git", "-C", work, "-c", "user.name=e2e", "-c", "user.email=e2e@agentre.invalid", "commit", "--quiet", "-m", "plugin"},
		{"git", "clone", "--quiet", "--bare", work, filepath.Join(repos, "plugin.git")},
	} {
		cmd := exec.Command(args[0], args[1:]...) //nolint:gosec // 固定的命令，参数来自本进程
		cmd.Env = gitEnv(dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("%s: %w: %s", strings.Join(args[:2], " "), err, out)
		}
	}
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		return nil, fmt.Errorf("git --exec-path: %w", err)
	}

	srv := httptest.NewTLSServer(&cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"),
		Env:  append(gitEnv(dir), "GIT_PROJECT_ROOT="+repos, "GIT_HTTP_EXPORT_ALL=1"),
	})
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{
		Type: "CERTIFICATE", Bytes: srv.Certificate().Raw,
	}), 0o600); err != nil {
		srv.Close()
		return nil, err
	}
	return &pluginSource{srv: srv, url: "https://" + sourceHost + "/plugin.git", caFile: caFile}, nil
}

// gitEnv 不带开发者自己的 git 配置（签名、模板与钩子）。
func gitEnv(home string) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
	}
}

// config 是只能到达这个来源站的 plugin_ui_svc 配置。
func (s *pluginSource) config(dataDir string) plugin_ui_svc.Config {
	roots := x509.NewCertPool()
	roots.AddCert(s.srv.Certificate())
	return plugin_ui_svc.Config{
		DataDir: dataDir,
		LookupIP: func(_ context.Context, host string) ([]net.IPAddr, error) {
			if host != sourceHost {
				return nil, &net.DNSError{Err: "not the e2e plugin source", Name: host, IsNotFound: true}
			}
			return []net.IPAddr{{IP: net.ParseIP(publicIP)}}, nil
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, s.srv.Listener.Addr().String())
		},
		RootCAs:   roots,
		SSLCAInfo: s.caFile,
	}
}

// addressSource 是正式配置，只换掉监听地址：同一个端口已经由正式 server 占着。
type addressSource struct {
	source.Source
	address string
}

func (s addressSource) Scan(ctx context.Context, key string, value interface{}) error {
	if cfg, ok := value.(*mux.Config); ok && key == "http" {
		cfg.Address = []string{s.address}
		return nil
	}
	return s.Source.Scan(ctx, key, value)
}

func freeAddress() (string, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String(), nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "pluginreplica: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("pluginreplica", flag.ContinueOnError)
	configPath := fs.String("config", "", "the E2E config the formal server runs with")
	pluginsDir := fs.String("plugins", "", "directory whose content becomes the plugin repository")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *configPath == "" || *pluginsDir == "" {
		return errors.New("--config and --plugins are required")
	}

	dir, err := os.MkdirTemp("", "agentre-e2e-plugin-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	plugins, err := newPluginSource(*pluginsDir, dir)
	if err != nil {
		return err
	}
	defer plugins.srv.Close()

	address, err := freeAddress()
	if err != nil {
		return err
	}
	src, err := bootstrap.NewConfigSource(*configPath)
	if err != nil {
		return err
	}
	cfg, err := configs.NewConfig("agentre-server-e2e-replica", configs.WithSource(addressSource{src, address}))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serverCfg := bootstrap.LoadServerConfig(ctx, cfg)
	// 只装预览与安装两个端点用得到的仓储。
	user_repo.RegisterUser(user_repo.NewUser())
	sync_repo.RegisterSyncObject(sync_repo.NewSyncObject())
	sync_repo.RegisterSyncState(sync_repo.NewSyncState())
	plugin_ui_repo.RegisterFile(plugin_ui_repo.NewFile())
	plugin_preinstall_repo.RegisterPreinstall(plugin_preinstall_repo.NewPreinstall())
	deps := &api.RouterDeps{Cfg: serverCfg}

	go func() {
		if err := announceWhenReady(ctx, "http://"+address, plugins.url); err != nil {
			fmt.Fprintf(os.Stderr, "pluginreplica: %v\n", err)
			cancel()
		}
	}()
	return cago.New(ctx, cfg).
		Registry(component.Core()).
		Registry(component.Database()).
		Registry(cago.FuncComponent(bootstrap.InstallSQLLogging)).
		Registry(component.Redis()).
		Registry(cago.FuncComponent(func(context.Context, *configs.Config) error {
			bootstrap.RegisterDefaults(serverCfg)
			plugin_ui_svc.SetDefault(plugin_ui_svc.New(
				plugins.config(plugin_ui_svc.DataDirFromGitDir(serverCfg.Git.DataDir))))
			return nil
		})).
		RegistryCancel(mux.HTTP(deps.Router)).
		Start()
}

// announceWhenReady 等到 HTTP 起来后向标准输出写一行就绪信息。
func announceWhenReady(ctx context.Context, baseURL, sourceURL string) error {
	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil)
		if err != nil {
			return err
		}
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return json.NewEncoder(os.Stdout).Encode(struct {
					Ready     bool   `json:"ready"`
					BaseURL   string `json:"base_url"`
					SourceURL string `json:"source_url"`
				}{true, baseURL, sourceURL})
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("not ready: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}
