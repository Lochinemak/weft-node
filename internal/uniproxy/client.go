package uniproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type BaseConfig struct {
	PushInterval int `json:"push_interval"`
	PullInterval int `json:"pull_interval"`
}

type NodeConfig struct {
	Listen        string     `json:"listen"`
	ServerPort    any        `json:"server_port"`
	CarryListen   string     `json:"carry_listen"`
	ChainPassword string     `json:"chain_password"`
	Look          string     `json:"look"`
	LookSite      string     `json:"look_site"`
	AllowPrivate  []string   `json:"allow_private"`
	BaseConfig    BaseConfig `json:"base_config"`
}

func (c NodeConfig) EffectiveListen() string {
	if s := strings.TrimSpace(c.Listen); s != "" {
		return s
	}
	switch v := c.ServerPort.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return ""
		}
		if strings.Contains(s, ":") {
			return s
		}
		return ":" + s
	case float64:
		if v > 0 {
			return ":" + strconv.Itoa(int(v))
		}
	case int:
		if v > 0 {
			return ":" + strconv.Itoa(v)
		}
	}
	return ""
}

type User struct {
	ID          int    `json:"id"`
	UUID        string `json:"uuid"`
	SpeedLimit  int    `json:"speed_limit"`
	DeviceLimit int    `json:"device_limit"`
}

type Client struct {
	apiHost  string
	token    string
	nodeID   int
	nodeType string
	http     *http.Client

	mu         sync.Mutex
	configETag string
	userETag   string
}

func NewClient(apiHost, token string, nodeID int, timeout time.Duration) *Client {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	return &Client{
		apiHost:  strings.TrimRight(strings.TrimSpace(apiHost), "/"),
		token:    strings.TrimSpace(token),
		nodeID:   nodeID,
		nodeType: "weft",
		http:     &http.Client{Timeout: timeout},
	}
}

func (c *Client) endpoint(action string) string {
	q := url.Values{}
	q.Set("token", c.token)
	q.Set("node_id", strconv.Itoa(c.nodeID))
	q.Set("node_type", c.nodeType)
	return fmt.Sprintf("%s/api/v1/server/UniProxy/%s?%s", c.apiHost, action, q.Encode())
}

// FetchConfig returns (cfg, changed, err). When changed is false (HTTP 304), cfg is zero.
func (c *Client) FetchConfig(ctx context.Context) (NodeConfig, bool, error) {
	c.mu.Lock()
	etag := c.configETag
	c.mu.Unlock()

	body, newETag, notModified, err := c.get(ctx, "config", etag)
	if err != nil || notModified {
		return NodeConfig{}, false, err
	}
	var cfg NodeConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		return NodeConfig{}, false, fmt.Errorf("decode config: %w", err)
	}
	c.mu.Lock()
	c.configETag = newETag
	c.mu.Unlock()
	return cfg, true, nil
}

// FetchUsers returns (users, changed, err). When changed is false (HTTP 304), users is nil.
func (c *Client) FetchUsers(ctx context.Context) ([]User, bool, error) {
	c.mu.Lock()
	etag := c.userETag
	c.mu.Unlock()

	body, newETag, notModified, err := c.get(ctx, "user", etag)
	if err != nil || notModified {
		return nil, false, err
	}
	var resp struct {
		Users []User `json:"users"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, false, fmt.Errorf("decode users: %w", err)
	}
	c.mu.Lock()
	c.userETag = newETag
	c.mu.Unlock()
	return resp.Users, true, nil
}

// PushTraffic submits per-user [upload, download] byte deltas to UniProxy/push.
func (c *Client) PushTraffic(ctx context.Context, deltas map[int][2]uint64) error {
	if len(deltas) == 0 {
		return nil
	}
	payload := make(map[string][2]uint64, len(deltas))
	for uid, pair := range deltas {
		payload[strconv.Itoa(uid)] = pair
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint("push"), bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("push returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (c *Client) get(ctx context.Context, action, etag string) ([]byte, string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint(action), nil)
	if err != nil {
		return nil, "", false, err
	}
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil, etag, true, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, "", false, fmt.Errorf("%s returned HTTP %d: %s", action, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", false, err
	}
	return body, resp.Header.Get("ETag"), false, nil
}
