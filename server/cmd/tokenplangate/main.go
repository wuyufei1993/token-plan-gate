package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/term"

	webassets "tokenplangate/apps/server-web"
	"tokenplangate/server/internal/admin"
	"tokenplangate/server/internal/config"
	"tokenplangate/server/internal/inference"
	"tokenplangate/server/internal/ledger"
	"tokenplangate/server/internal/sub2api"
)

func main() {
	decimal.MarshalJSONWithoutQuotes = true
	if err := run(os.Args[1:]); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func run(args []string) error {
	action := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	f := flag.NewFlagSet(action, flag.ContinueOnError)
	data := f.String("data", "data", "数据目录")
	configPath := f.String("config", "", "JSON 配置文件，serve 默认读取数据目录下的 config.json（如存在）")
	host := f.String("host", "", "HTTP 监听主机，启动时覆盖")
	port := f.Int("port", 0, "HTTP 监听端口，启动时覆盖")
	adminOrigin := f.String("admin-origin", "", "管理站点外部来源（例如 https://admin.example.com）")
	publicURL := f.String("public-url", "", "客户端使用的推理根地址")
	stdin := f.Bool("password-stdin", false, "从标准输入读取管理员密码")
	apply := f.Bool("apply", false, "确认导入旧配置和账本")
	output := f.String("output", "", "导出配置的位置，文件须不存在")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("未知参数 %q", f.Arg(0))
	}
	switch action {
	case "admin-password":
		return setPassword(*data, *stdin)
	case "serve", "import", "export":
	default:
		return fmt.Errorf("未知命令 %q，可用 serve、admin-password、import、export", action)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if action == "import" && !*apply {
		if *configPath == "" {
			return fmt.Errorf("预检需要 --config")
		}
		return migrate(ctx, *data, *configPath, false)
	}
	if err := os.MkdirAll(*data, 0700); err != nil {
		return err
	}
	closeLock, err := lockData(ctx, *data)
	if err != nil {
		return err
	}
	defer closeLock()
	if action == "import" {
		if *configPath == "" {
			return fmt.Errorf("导入需要 --config")
		}
		return migrate(ctx, *data, *configPath, true)
	}
	selectedConfig := *configPath
	if action == "serve" && selectedConfig == "" {
		defaultConfig := filepath.Join(*data, "config.json")
		if _, err := os.Stat(defaultConfig); err == nil {
			selectedConfig = defaultConfig
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	files := legacyFiles{state: config.Defaults()}
	if selectedConfig != "" {
		files, err = readConfig(selectedConfig)
		if err != nil {
			return err
		}
	}
	defaults := files.state
	book, settings, err := open(ctx, *data, defaults)
	if err != nil {
		return err
	}
	defer book.DB.Close()
	if action == "export" {
		if *output == "" {
			return fmt.Errorf("请使用 --output 指定配置文件")
		}
		if _, err := os.Stat(*output); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("导出文件已存在或无法访问")
		}
		data, err := json.MarshalIndent(settings.Snapshot(), "", "  ")
		if err != nil {
			return err
		}
		return atomicFile(*output, data, false)
	}
	password, err := adminPasswordHash(*data, files)
	if err != nil {
		return err
	}
	if *adminOrigin != "" {
		u, e := neturl(*adminOrigin)
		if e != nil || u != "" {
			return fmt.Errorf("--admin-origin 只接受 HTTPS 来源，或用于本机调试的 HTTP 来源")
		}
	}
	address := settings.Snapshot().Gateway.Listen
	if selectedConfig != "" {
		address = defaults.Gateway.Listen
	}
	if *host != "" {
		address.Host = *host
	}
	if *port != 0 {
		address.Port = *port
	}
	if address.Port < 1 || address.Port > 65535 {
		return fmt.Errorf("HTTP 端口超出范围")
	}
	return serve(ctx, address, *adminOrigin, *publicURL, password, book, settings)
}

func adminPasswordHash(dataDir string, files legacyFiles) ([]byte, error) {
	if files.configPath != "" {
		if files.adminPassword == "" {
			return nil, nil
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(files.adminPassword), bcrypt.DefaultCost)
		if err != nil {
			return nil, fmt.Errorf("admin_password 无法加载: %w", err)
		}
		return hash, nil
	}
	hash, err := os.ReadFile(filepath.Join(dataDir, "admin.bcrypt"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if _, err := bcrypt.Cost(hash); err != nil {
		return nil, fmt.Errorf("管理员密码文件无效")
	}
	return hash, nil
}

func open(ctx context.Context, data string, defaults config.State) (*ledger.Store, *config.Store, error) {
	path := filepath.Join(data, "gateway.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, err
	}
	if err = f.Close(); err != nil {
		return nil, nil, err
	}
	book, err := ledger.Open(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	settings, err := config.Open(ctx, book.DB, defaults)
	if err != nil {
		book.DB.Close()
		return nil, nil, err
	}
	return book, settings, nil
}

func lockData(ctx context.Context, path string) (func(), error) {
	db, err := sql.Open("sqlite", filepath.Join(path, "instance.lock"))
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, err
	}
	if _, err = conn.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		conn.Close()
		db.Close()
		return nil, fmt.Errorf("数据目录正被另一个实例使用: %w", err)
	}
	return func() { _, _ = conn.ExecContext(context.Background(), "ROLLBACK"); _ = conn.Close(); _ = db.Close() }, nil
}

func setPassword(dir string, stdin bool) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, "admin.bcrypt")
	fmt.Fprint(os.Stderr, "管理员密码（至少 8 个字节，最长 72 个字节） ")
	var password []byte
	var err error
	if stdin {
		var value string
		value, err = bufio.NewReader(io.LimitReader(os.Stdin, 74)).ReadString('\n')
		if errors.Is(err, io.EOF) {
			err = nil
		}
		password = []byte(strings.TrimRight(value, "\r\n"))
	} else {
		password, err = term.ReadPassword(int(os.Stdin.Fd()))
	}
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return err
	}
	if len(password) < 8 {
		return fmt.Errorf("管理员密码至少需要 8 个字节")
	}
	hash, err := bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if err := atomicFile(path, hash, true); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "密码已保存。启动或重启网关后生效。")
	return nil
}

func atomicFile(path string, data []byte, replace bool) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tokenplangate-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if replace {
		return os.Rename(f.Name(), path)
	}
	return os.Link(f.Name(), path)
}

func newSync(book *ledger.Store, settings *config.Store) (*sub2api.Sync, error) {
	return sub2api.New(book.DB, func() sub2api.Settings { return settings.Snapshot().Sync },
		func(_ context.Context, instant time.Time) (sub2api.Cycle, error) {
			budget := settings.Snapshot().Budget
			start, end := budget.Cycle(instant)
			return sub2api.Cycle{Start: start, End: end, ResetDay: budget.ResetDay, ResetTime: budget.ResetTime}, nil
		}, book.Spend)
}

func serve(ctx context.Context, address config.Listen, origin, publicURL string, password []byte, book *ledger.Store, settings *config.Store) error {
	worker, err := newSync(book, settings)
	if err != nil {
		return err
	}
	proxy := inference.New(func() inference.Config { return settings.Snapshot().Inference() }, func(record inference.Record) {
		state := settings.Snapshot()
		write, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		if err := book.Record(write, record, state.Price, state.Retention.CaptureBytes()); err != nil {
			slog.Error("写入请求账本失败", "id", record.ID, "error", err)
		}
	})
	listener, err := net.Listen("tcp", address.Address())
	if err != nil {
		return fmt.Errorf("绑定 HTTP 地址: %w", err)
	}
	defer listener.Close()
	errorsOut := make(chan error, 1)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	management := &admin.Handler{Settings: settings, Ledger: book, Inference: proxy, Sync: worker, Assets: webassets.Files(), PasswordHash: password, Origin: origin, PublicURL: publicURL,
		RuntimeAddress: address.Address}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz", "/models", "/responses", "/chat/completions", "/messages", "/v1":
			proxy.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			proxy.ServeHTTP(w, r)
			return
		}
		// Keep management deadlines separate from long-running inference streams.
		now := time.Now()
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(now.Add(30 * time.Second))
		_ = controller.SetWriteDeadline(now.Add(45 * time.Second))
		management.ServeHTTP(w, r)
	})
	go func() {
		if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
			errorsOut <- err
		}
	}()
	tasks, cancel := context.WithCancel(ctx)
	defer cancel()
	var jobs sync.WaitGroup
	jobs.Go(func() { worker.Run(tasks) })
	jobs.Go(func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			if err := book.Prune(tasks, settings.Snapshot().Retention, time.Now()); err != nil && tasks.Err() == nil {
				slog.Error("裁剪账本失败", "error", err)
			}
			select {
			case <-tasks.Done():
				return
			case <-ticker.C:
			}
		}
	})
	slog.Info("TokenPlanGate 已启动", "listen", listener.Addr())
	select {
	case <-ctx.Done():
	case err = <-errorsOut:
	}
	cancel()
	drain, end := context.WithTimeout(context.Background(), 35*time.Second)
	defer end()
	if err := server.Shutdown(drain); err != nil {
		slog.Warn("等待连接退出超时", "error", err)
		server.Close()
	}
	jobs.Wait()
	return err
}

func neturl(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.User != nil || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("来源无效")
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || (host != "localhost" && (ip == nil || !ip.IsLoopback()))) {
		return "", fmt.Errorf("来源须为 HTTPS")
	}
	return parsed.Path, nil
}
