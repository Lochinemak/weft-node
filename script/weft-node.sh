#!/usr/bin/env bash
set -euo pipefail

REPO="${WEFT_NODE_REPO:-Lochinemak/weft-node}"
INSTALL_DIR="/usr/local/weft-node"
BIN_PATH="${INSTALL_DIR}/weft-node"
CLI_PATH="/usr/local/bin/weft-node"
CONFIG_DIR="/etc/weft-node"
CONFIG_FILE="${CONFIG_DIR}/config.yaml"
SERVICE_NAME="weft-node"
SERVICE_FILE="/etc/systemd/system/${SERVICE_NAME}.service"

# Preserve direct daemon flag invocations (e.g. weft-node -c ..., weft-node --version).
if [[ $# -gt 0 && "$1" == -* ]]; then
  if [[ -x "$BIN_PATH" ]]; then
    exec "$BIN_PATH" "$@"
  fi
  printf '[weft-node] ERROR: %s not found; install weft-node first.\n' "$BIN_PATH" >&2
  exit 1
fi

red='\033[0;31m'
green='\033[0;32m'
yellow='\033[0;33m'
plain='\033[0m'

require_root() {
  if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
    echo -e "${red}错误:${plain} 必须使用 root 用户运行此命令。" >&2
    exit 1
  fi
}

http_download() {
  local url="$1" dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 --connect-timeout 15 "$url" -o "$dest"
  elif command -v wget >/dev/null 2>&1; then
    wget -q --tries=3 --timeout=15 -O "$dest" "$url"
  else
    echo -e "${red}错误:${plain} 未安装 curl 或 wget。" >&2
    exit 1
  fi
}

confirm() {
  local prompt="$1" default="${2:-n}" temp
  if [[ "$default" == "y" ]]; then
    read -rp "${prompt} [默认y]: " temp
    temp="${temp:-y}"
  else
    read -rp "${prompt} [默认n]: " temp
    temp="${temp:-n}"
  fi
  [[ "$temp" == "y" || "$temp" == "Y" ]]
}

before_show_menu() {
  echo -e "\n${yellow}按回车返回主菜单...${plain}"
  read -r
  show_menu
}

# Return: 0=running, 1=stopped, 2=not installed
check_status() {
  if [[ ! -f "$SERVICE_FILE" || ! -x "$BIN_PATH" ]]; then
    return 2
  fi
  if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet "$SERVICE_NAME"; then
    return 0
  fi
  return 1
}

check_enabled() {
  if command -v systemctl >/dev/null 2>&1 && systemctl is-enabled --quiet "$SERVICE_NAME" 2>/dev/null; then
    return 0
  fi
  return 1
}

check_install() {
  local interactive="${1:-1}"
  check_status && status=0 || status=$?
  if [[ $status -eq 2 ]]; then
    echo -e "${red}请先安装 weft-node${plain}"
    if [[ "$interactive" == "1" ]]; then
      before_show_menu
    fi
    return 1
  fi
  return 0
}

check_uninstall() {
  local interactive="${1:-1}"
  check_status && status=0 || status=$?
  if [[ $status -ne 2 ]]; then
    echo -e "${red}weft-node 已安装，请不要重复安装${plain}"
    if [[ "$interactive" == "1" ]]; then
      before_show_menu
    fi
    return 1
  fi
  return 0
}

show_status() {
  check_status && status=0 || status=$?
  case $status in
    0)
      echo -e "weft-node 状态: ${green}已运行${plain}"
      if check_enabled; then
        echo -e "是否开机自启: ${green}是${plain}"
      else
        echo -e "是否开机自启: ${red}否${plain}"
      fi
      ;;
    1)
      echo -e "weft-node 状态: ${yellow}未运行${plain}"
      if check_enabled; then
        echo -e "是否开机自启: ${green}是${plain}"
      else
        echo -e "是否开机自启: ${red}否${plain}"
      fi
      ;;
    2)
      echo -e "weft-node 状态: ${red}未安装${plain}"
      ;;
  esac
}

start() {
  local interactive="${1:-1}"
  require_root
  check_status && status=0 || status=$?
  if [[ $status -eq 0 ]]; then
    echo -e "${green}weft-node 已运行，无需再次启动，如需重启请选择重启${plain}"
  else
    systemctl start "$SERVICE_NAME"
    sleep 1
    check_status && status=0 || status=$?
    if [[ $status -eq 0 ]]; then
      echo -e "${green}weft-node 启动成功，请使用 weft-node log 查看运行日志${plain}"
    else
      echo -e "${red}weft-node 启动失败，请使用 weft-node log 查看日志${plain}"
      journalctl -u "$SERVICE_NAME" -n 20 --no-pager >&2 || true
    fi
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

stop() {
  local interactive="${1:-1}"
  require_root
  systemctl stop "$SERVICE_NAME"
  sleep 1
  check_status && status=0 || status=$?
  if [[ $status -eq 1 ]]; then
    echo -e "${green}weft-node 停止成功${plain}"
  else
    echo -e "${red}weft-node 停止失败，请稍后检查状态${plain}"
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

restart() {
  local interactive="${1:-1}"
  require_root
  systemctl restart "$SERVICE_NAME"
  sleep 1
  check_status && status=0 || status=$?
  if [[ $status -eq 0 ]]; then
    echo -e "${green}weft-node 重启成功，请使用 weft-node log 查看运行日志${plain}"
  else
    echo -e "${red}weft-node 重启失败，请使用 weft-node log 查看日志${plain}"
    journalctl -u "$SERVICE_NAME" -n 20 --no-pager >&2 || true
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

status() {
  local interactive="${1:-1}"
  systemctl status "$SERVICE_NAME" -l --no-pager || true
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

enable() {
  local interactive="${1:-1}"
  require_root
  if systemctl enable "$SERVICE_NAME"; then
    echo -e "${green}weft-node 设置开机自启成功${plain}"
  else
    echo -e "${red}weft-node 设置开机自启失败${plain}"
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

disable() {
  local interactive="${1:-1}"
  require_root
  if systemctl disable "$SERVICE_NAME"; then
    echo -e "${green}weft-node 取消开机自启成功${plain}"
  else
    echo -e "${red}weft-node 取消开机自启失败${plain}"
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

show_log() {
  local interactive="${1:-1}"
  shift || true
  if [[ $# -gt 0 ]]; then
    journalctl -u "$SERVICE_NAME" --no-pager "$@"
  else
    journalctl -u "$SERVICE_NAME" -e --no-pager -f
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

show_version() {
  local interactive="${1:-1}"
  if [[ -x "$BIN_PATH" ]]; then
    echo -n "weft-node 版本："
    "$BIN_PATH" --version
  else
    echo -e "${red}weft-node 未安装${plain}"
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

edit_config() {
  local interactive="${1:-1}"
  require_root
  if [[ ! -f "$CONFIG_FILE" ]]; then
    echo -e "${red}配置文件不存在: ${CONFIG_FILE}${plain}"
    if [[ "$interactive" == "1" ]]; then
      before_show_menu
    fi
    return 1
  fi
  if [[ -t 0 ]]; then
    local editor="${EDITOR:-}"
    if [[ -z "$editor" ]]; then
      if command -v nano >/dev/null 2>&1; then
        editor="nano"
      elif command -v vi >/dev/null 2>&1; then
        editor="vi"
      fi
    fi
    if [[ -n "$editor" ]]; then
      "$editor" "$CONFIG_FILE"
      if confirm "是否立即重启 weft-node 使配置生效？" "y"; then
        restart 0
      fi
    else
      cat "$CONFIG_FILE"
    fi
  else
    cat "$CONFIG_FILE"
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

yaml_single_quote() {
  local s="$1"
  s="${s//\'/\'\'}"
  printf "'%s'" "$s"
}

generate_config_file() {
  local interactive="${1:-1}"
  require_root
  local api_host node_id api_key max_users log_level
  read -rp "面板 API 地址 [例: https://panel.example.com]: " api_host
  read -rp "Weft 节点 ID: " node_id
  read -rp "节点通讯密钥 (server_token): " api_key
  read -rp "最大用户数 [默认 64]: " max_users
  max_users="${max_users:-64}"
  read -rp "日志级别 debug|info|warn|error [默认 info]: " log_level
  log_level="${log_level:-info}"

  if [[ -z "$api_host" || ! "$node_id" =~ ^[0-9]+$ || "$node_id" -le 0 || -z "$api_key" || ! "$max_users" =~ ^[0-9]+$ || "$max_users" -le 0 ]]; then
    echo -e "${red}参数无效：api_host、node_id(正整数)、api_key 和 max_users(正整数) 均为必填有效项。${plain}" >&2
    if [[ "$interactive" == "1" ]]; then
      before_show_menu
    fi
    return 1
  fi

  mkdir -p "$CONFIG_DIR"
  chmod 0750 "$CONFIG_DIR"
  local tmpcfg
  tmpcfg="$(mktemp "${CONFIG_DIR}/.config.XXXXXX")"
  cat > "$tmpcfg" <<EOF
api_host: $(yaml_single_quote "$api_host")
token: $(yaml_single_quote "$api_key")
node_id: ${node_id}
max_users: ${max_users}
log_level: $(yaml_single_quote "$log_level")
allow_private: []
timeout_sec: 15
EOF
  chmod 0600 "$tmpcfg"
  mv -f "$tmpcfg" "$CONFIG_FILE"
  echo -e "${green}配置文件已写入 ${CONFIG_FILE}${plain}"
  if [[ -f "$SERVICE_FILE" ]]; then
    restart 0
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

run_installer() {
  require_root
  local tmp
  tmp="$(mktemp)"
  trap 'rm -f "${tmp:-}"' RETURN
  http_download "https://raw.githubusercontent.com/${REPO}/main/script/install.sh" "$tmp"
  bash "$tmp" "$@"
}

install_node() {
  local interactive="${1:-1}"
  run_installer
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

update_node() {
  local interactive="${1:-1}"
  local ver="${2:-}"
  require_root
  if [[ "$interactive" == "1" && -z "$ver" ]]; then
    echo -e "本功能会强制更新 weft-node 到最新版本，配置数据不会丢失。"
    if ! confirm "是否继续？" "n"; then
      echo -e "${red}已取消${plain}"
      before_show_menu
      return 0
    fi
  fi
  if [[ -n "$ver" ]]; then
    [[ "$ver" == v* ]] || ver="v${ver}"
    run_installer --update --version "$ver"
  else
    run_installer --update
  fi
  if [[ "$interactive" == "1" ]]; then
    before_show_menu
  fi
}

uninstall_node() {
  local interactive="${1:-1}"
  local extra="${2:-}"
  require_root
  if [[ "$interactive" == "1" ]]; then
    if ! confirm "确定要卸载 weft-node 吗？" "n"; then
      show_menu
      return 0
    fi
    if confirm "是否同时删除配置文件目录 ${CONFIG_DIR}？" "n"; then
      extra="--purge"
    fi
  fi
  if [[ "$extra" == "--purge" ]]; then
    run_installer --uninstall --purge
  else
    run_installer --uninstall
  fi
}

update_shell() {
  require_root
  local tmp
  tmp="$(mktemp)"
  trap 'rm -f "${tmp:-}"' RETURN
  http_download "https://raw.githubusercontent.com/${REPO}/main/script/weft-node.sh" "$tmp"
  install -m 0755 "$tmp" "$CLI_PATH"
  if [[ -d /usr/bin && ( ! -e /usr/bin/weft-node || -L /usr/bin/weft-node ) ]]; then
    ln -sf "$CLI_PATH" /usr/bin/weft-node
  fi
  echo -e "${green}升级管理脚本成功，请重新运行 weft-node${plain}"
  exit 0
}

show_usage() {
  cat <<'EOF'
weft-node 管理脚本使用方法:
------------------------------------------
weft-node                - 显示管理菜单
weft-node start          - 启动 weft-node
weft-node stop           - 停止 weft-node
weft-node restart        - 重启 weft-node
weft-node status         - 查看 weft-node 状态
weft-node enable         - 设置 weft-node 开机自启
weft-node disable        - 取消 weft-node 开机自启
weft-node log [args...]  - 查看 weft-node 日志
weft-node config         - 查看/修改 weft-node 配置
weft-node generate       - 重新生成 weft-node 配置文件
weft-node update         - 更新 weft-node
weft-node update vX.Y.Z  - 安装 weft-node 指定版本
weft-node update_shell   - 升级 weft-node 管理脚本
weft-node install        - 安装 weft-node
weft-node uninstall      - 卸载 weft-node (加 --purge 同时删除配置)
weft-node version        - 查看 weft-node 版本
------------------------------------------
EOF
}

show_menu() {
  echo -e "
  ${green}weft-node 后端管理脚本，${plain}${red}不适用于 Docker${plain}
--- https://github.com/${REPO} ---
  ${green}0.${plain} 修改配置
————————————————
  ${green}1.${plain} 安装 weft-node
  ${green}2.${plain} 更新 weft-node
  ${green}3.${plain} 卸载 weft-node
————————————————
  ${green}4.${plain} 启动 weft-node
  ${green}5.${plain} 停止 weft-node
  ${green}6.${plain} 重启 weft-node
  ${green}7.${plain} 查看 weft-node 状态
  ${green}8.${plain} 查看 weft-node 日志
————————————————
  ${green}9.${plain} 设置 weft-node 开机自启
  ${green}10.${plain} 取消 weft-node 开机自启
————————————————
  ${green}11.${plain} 查看 weft-node 版本
  ${green}12.${plain} 升级 weft-node 管理脚本
  ${green}13.${plain} 生成 weft-node 配置文件
  ${green}14.${plain} 退出脚本
"
  show_status
  echo
  local num
  read -rp "请输入选择 [0-14]: " num
  case "$num" in
    0) edit_config 1 || true ;;
    1) if check_uninstall 1; then install_node 1; fi ;;
    2) if check_install 1; then update_node 1; fi ;;
    3) if check_install 1; then uninstall_node 1; fi ;;
    4) if check_install 1; then start 1; fi ;;
    5) if check_install 1; then stop 1; fi ;;
    6) if check_install 1; then restart 1; fi ;;
    7) if check_install 1; then status 1; fi ;;
    8) if check_install 1; then show_log 1; fi ;;
    9) if check_install 1; then enable 1; fi ;;
    10) if check_install 1; then disable 1; fi ;;
    11) if check_install 1; then show_version 1; fi ;;
    12) update_shell ;;
    13) generate_config_file 1 || true ;;
    14) exit 0 ;;
    *) echo -e "${red}请输入正确的数字 [0-14]${plain}"; before_show_menu ;;
  esac
}

if [[ $# -gt 0 ]]; then
  case "$1" in
    start)        check_install 0 && start 0 ;;
    stop)         check_install 0 && stop 0 ;;
    restart)      check_install 0 && restart 0 ;;
    status)       check_install 0 && status 0 ;;
    enable)       check_install 0 && enable 0 ;;
    disable)      check_install 0 && disable 0 ;;
    log|logs)     shift; check_install 0 && show_log 0 "$@" ;;
    config)       edit_config 0 ;;
    generate)     generate_config_file 0 ;;
    update)       check_install 0 && update_node 0 "${2:-}" ;;
    update_shell) update_shell ;;
    install)      check_uninstall 0 && install_node 0 ;;
    uninstall)    check_install 0 && uninstall_node 0 "${2:-}" ;;
    version)      check_install 0 && show_version 0 ;;
    help)         show_usage ;;
    *)            show_usage ;;
  esac
else
  show_menu
fi
