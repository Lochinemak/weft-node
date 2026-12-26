package bridge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/congwa/weft/exit"
	"github.com/congwa/weft/transport"

	"github.com/Lochinemak/weft-node/internal/uniproxy"
)

const (
	DefaultMaxUsers     = 64
	DefaultPullInterval = 60 * time.Second
	DefaultPushInterval = 60 * time.Second
	minPasswordLen      = 8
)

type Options struct {
	Client       *uniproxy.Client
	Logger       *slog.Logger
	MaxUsers     int
	AllowPrivate []string
	DisableOwn   bool
	PullOverride time.Duration
	PushOverride time.Duration
}

type Runner struct {
	client       *uniproxy.Client
	log          *slog.Logger
	maxUsers     int
	extraAllow   []string
	disableOwn   bool
	pullOverride time.Duration
	pushOverride time.Duration

	tracker *TrafficTracker

	mu        sync.Mutex
	activeCfg uniproxy.NodeConfig
	users     []transport.User
	nat       *exit.NAT
	srv       *transport.Server
	srvCancel context.CancelFunc
	srvDone   chan struct{}
}

func NewRunner(opts Options) *Runner {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	maxUsers := opts.MaxUsers
	if maxUsers <= 0 {
		maxUsers = DefaultMaxUsers
	}
	return &Runner{
		client:       opts.Client,
		log:          log,
		maxUsers:     maxUsers,
		extraAllow:   opts.AllowPrivate,
		disableOwn:   opts.DisableOwn,
		pullOverride: opts.PullOverride,
		pushOverride: opts.PushOverride,
		tracker:      NewTrafficTracker(),
	}
}

func (r *Runner) Run(ctx context.Context) error {
	cfg, err := r.waitInitialConfig(ctx)
	if err != nil {
		return err
	}
	users, _, err := r.client.FetchUsers(ctx)
	if err != nil {
		return fmt.Errorf("initial user fetch: %w", err)
	}
	tUsers := r.mapUsers(users)
	if err := r.startServer(ctx, cfg, tUsers); err != nil {
		return err
	}
	defer r.shutdown()

	pullEvery := r.effectiveInterval(cfg.BaseConfig.PullInterval, DefaultPullInterval, r.pullOverride)
	pushEvery := r.effectiveInterval(cfg.BaseConfig.PushInterval, DefaultPushInterval, r.pushOverride)
	pullTick := time.NewTicker(pullEvery)
	pushTick := time.NewTicker(pushEvery)
	defer pullTick.Stop()
	defer pushTick.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-pullTick.C:
			r.syncOnce(ctx, pullTick, pushTick)
		case <-pushTick.C:
			r.pushOnce(ctx)
		}
	}
}

func (r *Runner) waitInitialConfig(ctx context.Context) (uniproxy.NodeConfig, error) {
	for {
		cfg, _, err := r.client.FetchConfig(ctx)
		if err == nil {
			if cfg.EffectiveListen() == "" {
				return uniproxy.NodeConfig{}, errors.New("panel returned empty listen/server_port")
			}
			return cfg, nil
		}
		if ctx.Err() != nil {
			return uniproxy.NodeConfig{}, ctx.Err()
		}
		r.log.Warn("failed to fetch initial config, retrying", "error", err)
		select {
		case <-ctx.Done():
			return uniproxy.NodeConfig{}, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

func (r *Runner) syncOnce(ctx context.Context, pullTick, pushTick *time.Ticker) {
	cfg, cfgChanged, err := r.client.FetchConfig(ctx)
	if err != nil {
		r.log.Warn("poll config failed", "error", err)
	} else if cfgChanged {
		pullTick.Reset(r.effectiveInterval(cfg.BaseConfig.PullInterval, DefaultPullInterval, r.pullOverride))
		pushTick.Reset(r.effectiveInterval(cfg.BaseConfig.PushInterval, DefaultPushInterval, r.pushOverride))
		if r.needsRestart(cfg) {
			r.log.Info("server config changed, restarting weft listener", "listen", cfg.EffectiveListen())
			r.pushOnce(ctx)
			r.mu.Lock()
			curUsers := slices.Clone(r.users)
			r.mu.Unlock()
			if err := r.startServer(ctx, cfg, curUsers); err != nil {
				r.log.Error("restart weft server failed", "error", err)
			}
		}
	}

	users, usersChanged, err := r.client.FetchUsers(ctx)
	if err != nil {
		r.log.Warn("poll users failed", "error", err)
		return
	}
	if !usersChanged {
		return
	}
	mapped := r.mapUsers(users)
	r.mu.Lock()
	srv := r.srv
	r.users = mapped
	r.mu.Unlock()
	if srv == nil {
		return
	}
	added, changed, removed, err := srv.Reload(mapped)
	if err != nil {
		r.log.Error("weft user reload failed", "error", err)
		return
	}
	if len(added) > 0 || len(changed) > 0 || len(removed) > 0 {
		r.log.Info("weft users reloaded", "total", len(mapped), "added", len(added), "changed", len(changed), "removed", len(removed))
	}
}

func (r *Runner) pushOnce(ctx context.Context) {
	r.mu.Lock()
	srv := r.srv
	r.mu.Unlock()
	if srv == nil {
		return
	}
	deltas, snap := r.tracker.Compute(srv.Stats())
	if len(deltas) == 0 {
		return
	}
	if err := r.client.PushTraffic(ctx, deltas); err != nil {
		r.log.Warn("push traffic failed", "users", len(deltas), "error", err)
		return
	}
	r.tracker.Commit(snap)
	r.log.Debug("pushed traffic", "users", len(deltas))
}

func (r *Runner) shutdown() {
	flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r.pushOnce(flushCtx)
	r.stopServer()
}

func (r *Runner) startServer(parent context.Context, cfg uniproxy.NodeConfig, users []transport.User) error {
	r.stopServer()
	r.tracker.Reset()

	prefixes, err := parsePrefixes(append(slices.Clone(cfg.AllowPrivate), r.extraAllow...))
	if err != nil {
		return err
	}
	policy := exit.Policy{
		Allow:   prefixes,
		Refused: rateLimitedRefusal(r.log),
	}
	if !r.disableOwn {
		policy.Own = exit.OwnAddrs()
	}
	nat := exit.NewNAT(policy, nil)
	srv, err := transport.NewServer(transport.ServerConfig{
		Listen:        cfg.EffectiveListen(),
		CarryListen:   strings.TrimSpace(cfg.CarryListen),
		ChainPassword: strings.TrimSpace(cfg.ChainPassword),
		Users:         users,
		Look: transport.Look{
			Kind: strings.TrimSpace(cfg.Look),
			Site: strings.TrimSpace(cfg.LookSite),
		},
		Device: nat,
		Dial:   policy.Dial,
		Logf: func(problem bool, line string) {
			if problem {
				r.log.Warn(line)
			} else {
				r.log.Debug(line)
			}
		},
	})
	if err != nil {
		nat.Close()
		return fmt.Errorf("start weft server: %w", err)
	}

	srvCtx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Run(srvCtx); err != nil && srvCtx.Err() == nil {
			r.log.Error("weft server stopped unexpectedly", "error", err)
		}
	}()

	r.mu.Lock()
	r.activeCfg = cfg
	r.users = users
	r.nat = nat
	r.srv = srv
	r.srvCancel = cancel
	r.srvDone = done
	r.mu.Unlock()

	r.log.Info("weft server started", "listen", cfg.EffectiveListen(), "carry_listen", cfg.CarryListen, "users", len(users), "look", cfg.Look)
	return nil
}

func (r *Runner) stopServer() {
	r.mu.Lock()
	cancel := r.srvCancel
	done := r.srvDone
	srv := r.srv
	nat := r.nat
	r.srvCancel = nil
	r.srvDone = nil
	r.srv = nil
	r.nat = nil
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if srv != nil {
		srv.Close()
	}
	if nat != nil {
		nat.Close()
	}
	if done != nil {
		<-done
	}
}

func (r *Runner) needsRestart(next uniproxy.NodeConfig) bool {
	r.mu.Lock()
	cur := r.activeCfg
	r.mu.Unlock()
	return cur.EffectiveListen() != next.EffectiveListen() ||
		strings.TrimSpace(cur.CarryListen) != strings.TrimSpace(next.CarryListen) ||
		strings.TrimSpace(cur.ChainPassword) != strings.TrimSpace(next.ChainPassword) ||
		strings.TrimSpace(cur.Look) != strings.TrimSpace(next.Look) ||
		strings.TrimSpace(cur.LookSite) != strings.TrimSpace(next.LookSite) ||
		!slices.Equal(cur.AllowPrivate, next.AllowPrivate)
}

func (r *Runner) mapUsers(raw []uniproxy.User) []transport.User {
	sorted := slices.Clone(raw)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	out := make([]transport.User, 0, min(len(sorted), r.maxUsers))
	skippedShort := 0
	for _, u := range sorted {
		if u.ID <= 0 || len(u.UUID) < minPasswordLen {
			skippedShort++
			continue
		}
		if len(out) >= r.maxUsers {
			r.log.Warn("user count exceeds tsubasa max_users cap; extra users skipped",
				"cap", r.maxUsers, "total", len(sorted))
			break
		}
		out = append(out, transport.User{
			Name:     strconv.Itoa(u.ID),
			Password: u.UUID,
		})
	}
	if skippedShort > 0 {
		r.log.Warn("skipped users with invalid id or short uuid", "count", skippedShort)
	}
	return out
}

func (r *Runner) effectiveInterval(panelSecs int, fallback, override time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	if panelSecs > 0 {
		return time.Duration(panelSecs) * time.Second
	}
	return fallback
}

func parsePrefixes(raw []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if ip, err := netip.ParseAddr(s); err == nil {
			ip = ip.Unmap()
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, fmt.Errorf("invalid allow_private prefix %q: %w", s, err)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func rateLimitedRefusal(log *slog.Logger) func(error) {
	var last atomic.Int64
	return func(err error) {
		now, prev := time.Now().UnixNano(), last.Load()
		if now-prev > int64(10*time.Second) && last.CompareAndSwap(prev, now) {
			log.Warn("refused target", "reason", err)
		}
	}
}
