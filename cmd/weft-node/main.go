package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Lochinemak/weft-node/internal/bridge"
	"github.com/Lochinemak/weft-node/internal/uniproxy"
)

var version = "dev"

type fileConfig struct {
	APIHost      string   `yaml:"api_host"`
	Token        string   `yaml:"token"`
	NodeID       int      `yaml:"node_id"`
	MaxUsers     int      `yaml:"max_users"`
	LogLevel     string   `yaml:"log_level"`
	AllowPrivate []string `yaml:"allow_private"`
	TimeoutSec   int      `yaml:"timeout_sec"`
}

func main() {
	var (
		showVer  = flag.Bool("version", false, "print version and exit")
		cfgPath  = flag.String("c", "", "path to YAML config file")
		apiHost  = flag.String("api-host", "", "v2board panel URL (e.g. https://panel.example.com)")
		token    = flag.String("token", "", "v2board server_token")
		nodeID   = flag.Int("node-id", 0, "v2board weft node ID")
		maxUsers = flag.Int("max-users", 0, "maximum active users (tsubasa cap defaults to 64)")
		logLevel = flag.String("log-level", "", "log level: debug, info, warn, error")
	)
	flag.Parse()

	if *showVer {
		fmt.Printf("weft-node %s\n", version)
		return
	}

	cfg := fileConfig{
		APIHost:  os.Getenv("WEFT_API_HOST"),
		Token:    os.Getenv("WEFT_SERVER_TOKEN"),
		LogLevel: os.Getenv("WEFT_LOG_LEVEL"),
	}
	if v := os.Getenv("WEFT_NODE_ID"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			cfg.NodeID = n
		}
	}
	if *cfgPath != "" {
		raw, err := os.ReadFile(*cfgPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "read config: %v\n", err)
			os.Exit(1)
		}
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			fmt.Fprintf(os.Stderr, "parse config: %v\n", err)
			os.Exit(1)
		}
	}
	if *apiHost != "" {
		cfg.APIHost = *apiHost
	}
	if *token != "" {
		cfg.Token = *token
	}
	if *nodeID > 0 {
		cfg.NodeID = *nodeID
	}
	if *maxUsers > 0 {
		cfg.MaxUsers = *maxUsers
	}
	if *logLevel != "" {
		cfg.LogLevel = *logLevel
	}
	if cfg.APIHost == "" || cfg.Token == "" || cfg.NodeID <= 0 {
		fmt.Fprintln(os.Stderr, "api_host, token and node_id are required")
		os.Exit(2)
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: parseLevel(cfg.LogLevel)}))
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	client := uniproxy.NewClient(cfg.APIHost, cfg.Token, cfg.NodeID, timeout)
	runner := bridge.NewRunner(bridge.Options{
		Client:       client,
		Logger:       logger,
		MaxUsers:     cfg.MaxUsers,
		AllowPrivate: cfg.AllowPrivate,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := runner.Run(ctx); err != nil {
		logger.Error("weft-node exited with error", "error", err)
		os.Exit(1)
	}
	logger.Info("weft-node stopped")
}

func parseLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
