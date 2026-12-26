#!/usr/bin/env bash
set -euo pipefail

REPO="${WEFT_NODE_REPO:-Lochinemak/weft-node}"
INSTALL_DIR="/usr/local/weft-node"
INSTALL_BIN="${INSTALL_DIR}/weft-node"
CLI_BIN="/usr/local/bin/weft-node"
CLI_SYMLINK="/usr/bin/weft-node"
CONFIG_DIR="/etc/weft-node"
CONFIG_FILE="${CONFIG_DIR}/config.yaml"
SERVICE_FILE="/etc/systemd/system/weft-node.service"
SCRIPT_DIR=""
if [[ -n "${BASH_SOURCE[0]:-}" && -f "${BASH_SOURCE[0]}" ]]; then
  SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi

API_HOST=""
NODE_ID=""
API_KEY=""
MAX_USERS="64"
LOG_LEVEL="info"
VERSION="latest"
ACTION="install"
PURGE_CONFIG="0"

log()  { printf '[weft-node] %s\n' "$*"; }
warn() { printf '[weft-node] WARN: %s\n' "$*" >&2; }
die()  { printf '[weft-node] ERROR: %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
Usage:
  bash install.sh --api-host <url> --node-id <id> --api-key <token> [options]
  bash install.sh --update [--version vX.Y.Z]
  bash install.sh --uninstall [--purge]

Options:
  --api-host <url>     V2Board panel URL (e.g. https://panel.example.com)
  --node-id <id>       Weft node ID in V2Board
  --api-key <token>    V2Board server_token (alias: --token)
  --max-users <n>      Max active users (default: 64, tsubasa cap)
  --log-level <level>  Log level: debug|info|warn|error (default: info)
  --version <tag>      Release tag to install (default: latest)
  --update             Upgrade binary only and restart existing service
  --uninstall          Stop service and remove binary/unit file
  --purge              With --uninstall, also delete /etc/weft-node
  -h, --help           Show this help
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --api-host)
      [[ $# -ge 2 ]] || die "--api-host requires a value"
      API_HOST="$2"; shift 2 ;;
    --api-host=*)
      API_HOST="${1#*=}"; shift ;;
    --node-id)
      [[ $# -ge 2 ]] || die "--node-id requires a value"
      NODE_ID="$2"; shift 2 ;;
    --node-id=*)
      NODE_ID="${1#*=}"; shift ;;
    --api-key|--token)
      [[ $# -ge 2 ]] || die "$1 requires a value"
      API_KEY="$2"; shift 2 ;;
    --api-key=*|--token=*)
      API_KEY="${1#*=}"; shift ;;
    --max-users)
      [[ $# -ge 2 ]] || die "--max-users requires a value"
      MAX_USERS="$2"; shift 2 ;;
    --max-users=*)
      MAX_USERS="${1#*=}"; shift ;;
    --log-level)
      [[ $# -ge 2 ]] || die "--log-level requires a value"
      LOG_LEVEL="$2"; shift 2 ;;
    --log-level=*)
      LOG_LEVEL="${1#*=}"; shift ;;
    --version)
      [[ $# -ge 2 ]] || die "--version requires a value"
      VERSION="$2"; shift 2 ;;
    --version=*)
      VERSION="${1#*=}"; shift ;;
    --update)
      ACTION="update"; shift ;;
    --uninstall)
      ACTION="uninstall"; shift ;;
    --purge)
      PURGE_CONFIG="1"; shift ;;
    -h|--help)
      usage; exit 0 ;;
    *)
      die "unknown argument: $1 (use --help for usage)" ;;
  esac
done

require_root() {
  if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
    die "please run as root (e.g. sudo bash install.sh ...)"
  fi
}

detect_arch() {
  local os arch
  os="$(uname -s)"
  [[ "$os" == "Linux" ]] || die "unsupported OS: $os (Linux required)"
  arch="$(uname -m)"
  case "$arch" in
    x86_64|amd64)  echo "amd64" ;;
    aarch64|arm64) echo "arm64" ;;
    *) die "unsupported architecture: $arch (supported: amd64, arm64)" ;;
  esac
}

http_download() {
  local url="$1" dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 --connect-timeout 15 "$url" -o "$dest"
  elif command -v wget >/dev/null 2>&1; then
    wget -q --tries=3 --timeout=15 -O "$dest" "$url"
  else
    die "neither curl nor wget is installed"
  fi
}

resolve_latest_tag() {
  local tag=""
  if command -v curl >/dev/null 2>&1; then
    local eff
    eff="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/${REPO}/releases/latest" || true)"
    tag="${eff##*/}"
  elif command -v wget >/dev/null 2>&1; then
    tag="$(wget -qO- "https://api.github.com/repos/${REPO}/releases/latest" \
      | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1 || true)"
  fi
  if [[ -z "$tag" || "$tag" == "latest" || "$tag" == "releases" ]]; then
    die "failed to resolve latest release tag for ${REPO}; pass --version vX.Y.Z explicitly"
  fi
  printf '%s' "$tag"
}

yaml_single_quote() {
  local s="$1"
  s="${s//\'/\'\'}"
  printf "'%s'" "$s"
}

install_binary() {
  local arch="$1" tag="$2"
  local asset="weft-node-linux-${arch}.tar.gz"
  local base_url="https://github.com/${REPO}/releases/download/${tag}"
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap 'rm -rf "${tmpdir:-}"' RETURN

  log "Downloading ${asset} (${tag})..."
  http_download "${base_url}/${asset}" "${tmpdir}/${asset}"

  if command -v sha256sum >/dev/null 2>&1; then
    if http_download "${base_url}/SHA256SUMS" "${tmpdir}/SHA256SUMS" 2>/dev/null; then
      local expected actual
      expected="$(awk -v f="$asset" '$2 == f || $2 == ("*" f) { print $1; exit }' "${tmpdir}/SHA256SUMS")"
      if [[ -n "$expected" ]]; then
        actual="$(sha256sum "${tmpdir}/${asset}" | awk '{ print $1 }')"
        [[ "$actual" == "$expected" ]] || die "SHA256 mismatch for ${asset} (expected ${expected}, got ${actual})"
        log "SHA256 verified."
      fi
    else
      warn "SHA256SUMS not available for ${tag}, skipping checksum check."
    fi
  fi

  tar -xzf "${tmpdir}/${asset}" -C "$tmpdir"
  [[ -f "${tmpdir}/weft-node" ]] || die "archive did not contain weft-node binary"
  mkdir -p "$INSTALL_DIR"
  install -m 0755 "${tmpdir}/weft-node" "$INSTALL_BIN"
  log "Installed ${INSTALL_BIN} ($("$INSTALL_BIN" --version 2>/dev/null || echo "$tag"))"
}

install_cli() {
  local local_cli=""
  if [[ -n "$SCRIPT_DIR" ]]; then
    local_cli="${SCRIPT_DIR}/weft-node.sh"
  fi
  if [[ -n "$local_cli" && -f "$local_cli" ]]; then
    install -m 0755 "$local_cli" "$CLI_BIN"
  else
    local tmpcli
    tmpcli="$(mktemp)"
    trap 'rm -f "${tmpcli:-}"' RETURN
    http_download "https://raw.githubusercontent.com/${REPO}/main/script/weft-node.sh" "$tmpcli"
    install -m 0755 "$tmpcli" "$CLI_BIN"
  fi
  if [[ -d /usr/bin && ( ! -e "$CLI_SYMLINK" || -L "$CLI_SYMLINK" ) ]]; then
    ln -sf "$CLI_BIN" "$CLI_SYMLINK"
  fi
  log "Installed management CLI ${CLI_BIN}"
}

write_config() {
  mkdir -p "$CONFIG_DIR"
  chmod 0750 "$CONFIG_DIR"
  local tmpcfg
  tmpcfg="$(mktemp "${CONFIG_DIR}/.config.XXXXXX")"
  cat > "$tmpcfg" <<EOF
api_host: $(yaml_single_quote "$API_HOST")
token: $(yaml_single_quote "$API_KEY")
node_id: ${NODE_ID}
max_users: ${MAX_USERS}
log_level: $(yaml_single_quote "$LOG_LEVEL")
allow_private: []
timeout_sec: 15
EOF
  chmod 0600 "$tmpcfg"
  mv -f "$tmpcfg" "$CONFIG_FILE"
  log "Wrote ${CONFIG_FILE}"
}

write_service() {
  cat > "$SERVICE_FILE" <<'EOF'
[Unit]
Description=Weft UniProxy Node for V2Board
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/weft-node/weft-node -c /etc/weft-node/config.yaml
Restart=on-failure
RestartSec=5s
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF
  chmod 0644 "$SERVICE_FILE"
}

restart_service() {
  if ! command -v systemctl >/dev/null 2>&1; then
    warn "systemctl not found; start manually: ${INSTALL_BIN} -c ${CONFIG_FILE}"
    return
  fi
  systemctl daemon-reload
  systemctl enable weft-node >/dev/null
  systemctl restart weft-node
  sleep 1
  if systemctl is-active --quiet weft-node; then
    log "weft-node service is active."
  else
    warn "weft-node failed to stay active; recent logs:"
    journalctl -u weft-node -n 25 --no-pager >&2 || true
    exit 1
  fi
}

do_uninstall() {
  require_root
  if command -v systemctl >/dev/null 2>&1; then
    systemctl stop weft-node 2>/dev/null || true
    systemctl disable weft-node 2>/dev/null || true
  fi
  rm -rf "$INSTALL_DIR"
  rm -f "$SERVICE_FILE" "$CLI_BIN"
  if [[ -L "$CLI_SYMLINK" ]]; then
    rm -f "$CLI_SYMLINK"
  fi
  if command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload || true
  fi
  if [[ "$PURGE_CONFIG" == "1" ]]; then
    rm -rf "$CONFIG_DIR"
    log "Uninstalled weft-node and removed ${CONFIG_DIR}."
  else
    log "Uninstalled weft-node (kept ${CONFIG_DIR}; pass --purge to delete config)."
  fi
}

do_update() {
  require_root
  local arch tag
  arch="$(detect_arch)"
  tag="$VERSION"
  [[ "$tag" == "latest" ]] && tag="$(resolve_latest_tag)"
  install_binary "$arch" "$tag"
  install_cli
  if [[ -f "$SERVICE_FILE" ]]; then
    write_service
    restart_service
  else
    log "Binary and CLI updated. No systemd unit installed yet."
  fi
}

do_install() {
  require_root
  if [[ -z "$API_HOST" && -t 0 ]]; then
    read -r -p "V2Board API Host (e.g. https://panel.example.com): " API_HOST
  fi
  if [[ -z "$NODE_ID" && -t 0 ]]; then
    read -r -p "Weft Node ID: " NODE_ID
  fi
  if [[ -z "$API_KEY" && -t 0 ]]; then
    read -r -p "V2Board Server Token (api-key): " API_KEY
  fi

  [[ -n "$API_HOST" ]] || die "--api-host is required"
  [[ "$NODE_ID" =~ ^[0-9]+$ && "$NODE_ID" -gt 0 ]] || die "--node-id must be a positive integer"
  [[ -n "$API_KEY" ]] || die "--api-key is required"
  [[ "$MAX_USERS" =~ ^[0-9]+$ && "$MAX_USERS" -gt 0 ]] || die "--max-users must be a positive integer"

  local arch tag
  arch="$(detect_arch)"
  tag="$VERSION"
  [[ "$tag" == "latest" ]] && tag="$(resolve_latest_tag)"

  install_binary "$arch" "$tag"
  install_cli
  write_config
  write_service
  restart_service

  cat <<EOF

weft-node installed and running!
  Config  : ${CONFIG_FILE}
  Menu    : weft-node
  Status  : weft-node status
  Restart : weft-node restart
  Logs    : weft-node log
  Update  : weft-node update
EOF
}

case "$ACTION" in
  install)   do_install ;;
  update)    do_update ;;
  uninstall) do_uninstall ;;
esac
