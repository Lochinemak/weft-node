# weft-node

Standalone Go exit server daemon for V2Board (`node_type=weft`). Embeds [`github.com/congwa/weft`](https://github.com/congwa/weft) (`transport` + `exit`) and synchronizes node config, users, and traffic deltas via V2Board UniProxy endpoints.

## One-Click Install (Linux amd64 / arm64)

```bash
wget -N https://raw.githubusercontent.com/Lochinemak/weft-node/main/script/install.sh && \
bash install.sh --api-host 'https://panel.example.com' --node-id 1 --api-key '<server_token>'
```

### Manage Service

```bash
systemctl status weft-node
systemctl restart weft-node
journalctl -u weft-node -f

# Upgrade binary while keeping /etc/weft-node/config.yaml
bash install.sh --update

# Uninstall (add --purge to also remove /etc/weft-node)
bash install.sh --uninstall
```

## Manual Build & Run

```bash
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o weft-node ./cmd/weft-node
cp config.example.yaml config.yaml
chmod 600 config.yaml
./weft-node -c config.yaml
```

Or via flags / environment variables (`WEFT_API_HOST`, `WEFT_SERVER_TOKEN`, `WEFT_NODE_ID`):

```bash
./weft-node --api-host https://panel.example.com --token <server_token> --node-id 1
```

## Firewall & Protocol Notes

- Open the UDP port (or port range, e.g. `15300-15307/udp`) configured as `server_port` in V2Board. If `carry_listen` is configured, open that port as well.
- V2Board users map to Weft credentials as `user = "<user.id>"`, `password = "<user.uuid>"`.
- `tsubasa` enforces a per-instance cap of `max_users = 64`; users are sorted deterministically by ID and excess users are logged with a warning.
- User changes apply with zero-downtime `Server.Reload()`. Listener/obfuscation config changes flush pending traffic and restart the listener automatically.
- `github.com/congwa/weft` is licensed under PolyForm Noncommercial 1.0.0.
