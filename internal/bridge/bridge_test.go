package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"sync"
	"testing"
	"time"

	weftcfg "github.com/congwa/weft/core/config"
	"github.com/congwa/weft/kernel"
	"github.com/congwa/weft/transport"

	"github.com/Lochinemak/weft-node/internal/uniproxy"
)

func TestTrafficTrackerDeltaAndReset(t *testing.T) {
	tr := NewTrafficTracker()
	d, snap := tr.Compute([]transport.UserStats{{Name: "10", Up: 100, Down: 250}})
	if d[10] != [2]uint64{100, 250} {
		t.Fatalf("unexpected initial delta: %+v", d)
	}
	// Before commit, failed push keeps full delta.
	d2, _ := tr.Compute([]transport.UserStats{{Name: "10", Up: 150, Down: 300}})
	if d2[10] != [2]uint64{150, 300} {
		t.Fatalf("uncommitted delta should include prior bytes: %+v", d2)
	}
	tr.Commit(snap)
	d3, snap3 := tr.Compute([]transport.UserStats{{Name: "10", Up: 150, Down: 300}})
	if d3[10] != [2]uint64{50, 50} {
		t.Fatalf("unexpected incremental delta: %+v", d3)
	}
	tr.Commit(snap3)
	// Counter reset after server restart.
	d4, _ := tr.Compute([]transport.UserStats{{Name: "10", Up: 20, Down: 40}})
	if d4[10] != [2]uint64{20, 40} {
		t.Fatalf("unexpected post-reset delta: %+v", d4)
	}
}

func TestMapUsersRespectsCapAndMinPassword(t *testing.T) {
	r := NewRunner(Options{MaxUsers: 3, Logger: slog.New(slog.DiscardHandler)})
	raw := []uniproxy.User{
		{ID: 5, UUID: "12345678-aaaa-bbbb-cccc-000000000005"},
		{ID: 1, UUID: "short"},
		{ID: 2, UUID: "12345678-aaaa-bbbb-cccc-000000000002"},
		{ID: 4, UUID: "12345678-aaaa-bbbb-cccc-000000000004"},
		{ID: 3, UUID: "12345678-aaaa-bbbb-cccc-000000000003"},
	}
	got := r.mapUsers(raw)
	if len(got) != 3 {
		t.Fatalf("expected 3 users, got %d", len(got))
	}
	if got[0].Name != "2" || got[1].Name != "3" || got[2].Name != "4" {
		t.Fatalf("unexpected user order: %+v", got)
	}
}

func TestLoopbackEndToEndAndTrafficPush(t *testing.T) {
	// Pick a free UDP port for the weft exit listener.
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("alloc udp port: %v", err)
	}
	udpPort := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()

	// Start a local TCP echo server as the proxy destination.
	echoLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("start echo server: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	const userID = 42
	const userUUID = "12345678-1234-1234-1234-1234567890ab"

	var (
		mu       sync.Mutex
		pushedUp uint64
		pushedDn uint64
		configN  int
		userN    int
	)
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "secret-token" || r.URL.Query().Get("node_type") != "weft" {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/v1/server/UniProxy/config":
			const tag = `"cfg-v1"`
			if r.Header.Get("If-None-Match") == tag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			mu.Lock()
			configN++
			mu.Unlock()
			w.Header().Set("ETag", tag)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"listen":        fmt.Sprintf("127.0.0.1:%d", udpPort),
				"allow_private": []string{"127.0.0.1/32"},
				"base_config":   map[string]int{"pull_interval": 1, "push_interval": 1},
			})
		case "/api/v1/server/UniProxy/user":
			const tag = `"usr-v1"`
			if r.Header.Get("If-None-Match") == tag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			mu.Lock()
			userN++
			mu.Unlock()
			w.Header().Set("ETag", tag)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"users": []map[string]any{
					{"id": userID, "uuid": userUUID},
				},
			})
		case "/api/v1/server/UniProxy/push":
			var body map[string][2]uint64
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			if pair, ok := body[strconv.Itoa(userID)]; ok {
				pushedUp += pair[0]
				pushedDn += pair[1]
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"data": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer panel.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client := uniproxy.NewClient(panel.URL, "secret-token", 7, 5*time.Second)
	runner := NewRunner(Options{
		Client:       client,
		Logger:       slog.New(slog.DiscardHandler),
		DisableOwn:   true,
		PullOverride: 200 * time.Millisecond,
		PushOverride: 200 * time.Millisecond,
	})
	runDone := make(chan error, 1)
	go func() { runDone <- runner.Run(ctx) }()

	// Wait until server is ready.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runner.mu.Lock()
		ready := runner.srv != nil
		runner.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	node, err := kernel.New(kernel.Options{
		Node: weftcfg.Node{
			Name:     "loopback",
			User:     strconv.Itoa(userID),
			Password: userUUID,
			Entries:  []string{fmt.Sprintf("127.0.0.1:%d", udpPort)},
			Paths:    2,
		},
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			ip, err := netip.ParseAddr(host)
			if err != nil {
				return nil, err
			}
			return []netip.Addr{ip}, nil
		},
	})
	if err != nil {
		t.Fatalf("kernel.New: %v", err)
	}
	defer node.Close()

	echoAddr := echoLn.Addr().(*net.TCPAddr)
	dialCtx, dialCancel := context.WithTimeout(ctx, 8*time.Second)
	defer dialCancel()
	conn, err := node.DialTCP(dialCtx, "127.0.0.1", uint16(echoAddr.Port))
	if err != nil {
		t.Fatalf("DialTCP through weft-node: %v", err)
	}
	msg := []byte("hello-weft-uniproxy-bridge")
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("Write: %v", err)
	}
	reply := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("ReadFull: %v", err)
	}
	if string(reply) != string(msg) {
		t.Fatalf("echo mismatch: got %q want %q", reply, msg)
	}
	_ = conn.Close()

	// Wait for UniProxy/push to receive reported traffic.
	pushDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(pushDeadline) {
		mu.Lock()
		ok := pushedUp > 0 && pushedDn > 0
		mu.Unlock()
		if ok {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	cancel()
	if err := <-runDone; err != nil {
		t.Fatalf("runner.Run returned error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if pushedUp == 0 || pushedDn == 0 {
		t.Fatalf("expected non-zero pushed traffic, got up=%d down=%d", pushedUp, pushedDn)
	}
	if configN != 1 || userN != 1 {
		t.Fatalf("expected ETag 304 caching (1 fetch each), got config=%d user=%d", configN, userN)
	}
}
