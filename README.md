# weft-node

Standalone Go exit server daemon for V2Board (`node_type=weft`). Embeds [`github.com/congwa/weft`](https://github.com/congwa/weft) (`transport` + `exit`) and synchronizes node config, users, and traffic deltas via V2Board UniProxy endpoints.

## One-Click Install (Linux amd64 / arm64)

```bash
wget -N https://raw.githubusercontent.com/Lochinemak/weft-node/main/script/install.sh && \
bash install.sh --api-host 'https://panel.example.com' --node-id 1 --api-key '<server_token>'
```

### Manage Service (aligned with `v2node`)

```bash
weft-node                # interactive management menu
weft-node start          # start service
weft-node stop           # stop service
weft-node restart        # restart service
weft-node status         # show service status
weft-node log            # follow logs (or pass journalctl args, e.g. weft-node log -n 50)
weft-node enable         # enable start on boot
weft-node disable        # disable start on boot
weft-node config         # edit /etc/weft-node/config.yaml
weft-node generate       # regenerate /etc/weft-node/config.yaml
weft-node update         # upgrade to latest release (or: weft-node update v0.1.0)
weft-node update_shell   # upgrade management CLI script
weft-node version        # print installed binary version
weft-node uninstall      # uninstall service & binary (add --purge to remove /etc/weft-node)
```

Direct daemon flags (e.g. `weft-node -c /etc/weft-node/config.yaml`, `weft-node --version`) continue to forward directly to `/usr/local/weft-node/weft-node`.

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
