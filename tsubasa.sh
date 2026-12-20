#!/usr/bin/env bash
set -euo pipefail

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[0;33m'
BLUE='\033[0;34m'
PLAIN='\033[0m'

TSUBASA_BIN_DIR="${TSUBASA_BIN_DIR:-/usr/local/bin}"
TSUBASA_CONF_DIR="${TSUBASA_CONF_DIR:-/etc/tsubasa}"
TSUBASA_RUN_DIR="${TSUBASA_RUN_DIR:-/run/tsubasa-xui}"
TSUBASA_SERVICE_FILE="/etc/systemd/system/tsubasa-tun.service"
TSUBASA_RELEASE_REPO="${TSUBASA_RELEASE_REPO:-scssw/3xs}"
TSUBASA_UPSTREAM_REPO="AFK-in-RL/tsubasa"

log_info() { echo -e "${GREEN}[tsubasa]${PLAIN} $*"; }
log_warn() { echo -e "${YELLOW}[tsubasa]${PLAIN} $*"; }
log_err()  { echo -e "${RED}[tsubasa]${PLAIN} $*" >&2; }

require_root() {
    if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
        log_err "请使用 root 权限运行此脚本 (sudo bash $0)"
        exit 1
    fi
}

detect_arch() {
    case "$(uname -m)" in
        x86_64|x64|amd64) echo "amd64" ;;
        aarch64|arm64|armv8*) echo "arm64" ;;
        *)
            log_err "不支持的 CPU 架构: $(uname -m) (仅支持 amd64 / arm64)"
            exit 1
            ;;
    esac
}

ensure_deps() {
    local missing=()
    for cmd in curl tar; do
        command -v "$cmd" >/dev/null 2>&1 || missing+=("$cmd")
    done
    if [[ ${#missing[@]} -eq 0 ]]; then
        return 0
    fi
    log_info "安装基础依赖: ${missing[*]}"
    if command -v apt-get >/dev/null 2>&1; then
        apt-get update -y >/dev/null 2>&1 || true
        apt-get install -y "${missing[@]}" ca-certificates iproute2 iptables >/dev/null 2>&1 || true
    elif command -v dnf >/dev/null 2>&1; then
        dnf install -y "${missing[@]}" ca-certificates iproute iptables >/dev/null 2>&1 || true
    elif command -v yum >/dev/null 2>&1; then
        yum install -y "${missing[@]}" ca-certificates iproute iptables >/dev/null 2>&1 || true
    elif command -v apk >/dev/null 2>&1; then
        apk add --no-cache "${missing[@]}" ca-certificates iproute2 iptables >/dev/null 2>&1 || true
    fi
}

ensure_tun_device() {
    if [[ ! -c /dev/net/tun ]]; then
        modprobe tun >/dev/null 2>&1 || true
        if [[ ! -c /dev/net/tun ]]; then
            mkdir -p /dev/net
            mknod /dev/net/tun c 10 200 >/dev/null 2>&1 || true
            chmod 666 /dev/net/tun >/dev/null 2>&1 || true
        fi
    fi
}

extract_binaries_from_tarball() {
    local tarball="$1"
    local tmpdir="$2"
    tar -xzf "$tarball" -C "$tmpdir"
    local found_tun
    found_tun="$(find "$tmpdir" -type f -name 'tsubasa-tun' | head -n1 || true)"
    if [[ -z "$found_tun" ]]; then
        return 1
    fi
    local src_dir
    src_dir="$(dirname "$found_tun")"
    mkdir -p "$TSUBASA_BIN_DIR"
    for bin in tsubasa-tun tsubasa-server tsubasa-client tsubasa-middle; do
        if [[ -f "${src_dir}/${bin}" ]]; then
            install -m 0755 "${src_dir}/${bin}" "${TSUBASA_BIN_DIR}/${bin}"
        fi
    done
    return 0
}

install_from_local_source() {
    local script_dir
    script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
    local src=""
    for candidate in "${script_dir}/tsubasa" "/usr/local/x-ui/tsubasa" "$(pwd)/tsubasa"; do
        if [[ -f "${candidate}/go.mod" && -f "${candidate}/cmd/tsubasa-tun/main.go" ]]; then
            src="$candidate"
            break
        fi
    done
    if [[ -z "$src" ]] || ! command -v go >/dev/null 2>&1; then
        return 1
    fi
    log_info "从本地源码编译 Tsubasa (${src})..."
    mkdir -p "$TSUBASA_BIN_DIR"
    (
        cd "$src"
        for bin in tsubasa-tun tsubasa-server tsubasa-client tsubasa-middle; do
            CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "${TSUBASA_BIN_DIR}/${bin}" "./cmd/${bin}"
            chmod 0755 "${TSUBASA_BIN_DIR}/${bin}"
        done
    )
    return 0
}

install_systemd_unit() {
    if ! command -v systemctl >/dev/null 2>&1 || [[ ! -d /etc/systemd/system ]]; then
        return 0
    fi
    cat > "$TSUBASA_SERVICE_FILE" <<'EOF'
[Unit]
Description=Tsubasa VPN Server (tsubasa-tun)
Documentation=https://github.com/AFK-in-RL/tsubasa
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/tsubasa-tun -config /etc/tsubasa/exit.toml
Restart=on-failure
RestartSec=5s
KillSignal=SIGTERM
TimeoutStopSec=20s
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
EOF
    systemctl daemon-reload >/dev/null 2>&1 || true
}

install_tsubasa_binaries() {
    require_root
    ensure_deps
    ensure_tun_device

    local arch
    arch="$(detect_arch)"
    local tmpdir
    tmpdir="$(mktemp -d)"
    trap 'rm -rf "${tmpdir:-}"' RETURN

    local installed=0
    local urls=()
    if [[ -n "${TSUBASA_DOWNLOAD_URL:-}" ]]; then
        urls+=("${TSUBASA_DOWNLOAD_URL}")
    fi
    urls+=("https://github.com/${TSUBASA_RELEASE_REPO}/releases/latest/download/tsubasa-linux-${arch}.tar.gz")

    for url in "${urls[@]}"; do
        log_info "尝试下载: ${url}"
        if curl -fLsS --connect-timeout 15 --max-time 180 -o "${tmpdir}/tsubasa.tar.gz" "$url"; then
            if extract_binaries_from_tarball "${tmpdir}/tsubasa.tar.gz" "$tmpdir"; then
                installed=1
                break
            fi
        fi
    done

    if [[ "$installed" -eq 0 ]]; then
        if install_from_local_source; then
            installed=1
        fi
    fi

    if [[ "$installed" -eq 0 ]]; then
        log_warn "自定义发行包暂不可用，尝试回退到上游 ${TSUBASA_UPSTREAM_REPO} 发行版..."
        local upstream_url
        upstream_url="$(curl -fsSL "https://api.github.com/repos/${TSUBASA_UPSTREAM_REPO}/releases/latest" \
            | grep -oE "https://github.com/${TSUBASA_UPSTREAM_REPO}/releases/download/[^\"]+linux-${arch}\.tar\.gz" \
            | head -n1 || true)"
        if [[ -n "$upstream_url" ]]; then
            log_info "下载上游发行包: ${upstream_url}"
            if curl -fLsS --connect-timeout 15 --max-time 180 -o "${tmpdir}/tsubasa-upstream.tar.gz" "$upstream_url"; then
                if extract_binaries_from_tarball "${tmpdir}/tsubasa-upstream.tar.gz" "$tmpdir"; then
                    installed=1
                fi
            fi
        fi
    fi

    if [[ "$installed" -eq 0 ]]; then
        log_err "Tsubasa 安装失败：无法下载预编译包且未找到本地 Go 编译环境。"
        exit 1
    fi

    mkdir -p "$TSUBASA_CONF_DIR" "${TSUBASA_CONF_DIR}/xui" "$TSUBASA_RUN_DIR"
    chmod 700 "$TSUBASA_CONF_DIR" "${TSUBASA_CONF_DIR}/xui" "$TSUBASA_RUN_DIR"
    install_systemd_unit
    ensure_time_sync

    local ver
    ver="$("${TSUBASA_BIN_DIR}/tsubasa-tun" -version 2>&1 | head -n1 || true)"
    log_info "Tsubasa 安装成功! 版本: ${ver:-unknown}"
    log_info "二进制位置: ${TSUBASA_BIN_DIR}/tsubasa-tun"
}

ensure_time_sync() {
    # Tsubasa 协议要求客户端与服务端时钟误差 <= 120 秒，未同步时钟会导致 UDP/TCP 握手全部被拒
    if command -v timedatectl >/dev/null 2>&1; then
        if [[ "$(timedatectl show -p NTPSynchronized --value 2>/dev/null || true)" == "yes" ]]; then
            return 0
        fi
    fi

    log_warn "检测到系统未开启 NTP 时间同步，正在自动校准时钟并启用 chrony..."
    command -v hwclock >/dev/null 2>&1 && hwclock -s >/dev/null 2>&1 || true

    if ! command -v chronyd >/dev/null 2>&1 && [[ ! -x /lib/systemd/systemd-timesyncd ]] && [[ ! -x /usr/lib/systemd/systemd-timesyncd ]]; then
        if command -v apt-get >/dev/null 2>&1; then
            apt-get update -qq >/dev/null 2>&1 || true
            apt-get install -y -qq chrony >/dev/null 2>&1 || true
        elif command -v dnf >/dev/null 2>&1; then
            dnf install -y -q chrony >/dev/null 2>&1 || true
        elif command -v yum >/dev/null 2>&1; then
            yum install -y -q chrony >/dev/null 2>&1 || true
        elif command -v apk >/dev/null 2>&1; then
            apk add --no-cache chrony >/dev/null 2>&1 || true
        fi
    fi

    if command -v systemctl >/dev/null 2>&1; then
        systemctl enable --now chrony >/dev/null 2>&1 \
            || systemctl enable --now chronyd >/dev/null 2>&1 \
            || systemctl enable --now systemd-timesyncd >/dev/null 2>&1 \
            || true
        timedatectl set-ntp true >/dev/null 2>&1 || true
    fi
    command -v chronyc >/dev/null 2>&1 && chronyc -a makestep >/dev/null 2>&1 || true
}

random_secret() {
    if command -v openssl >/dev/null 2>&1; then
        openssl rand -base64 18 | tr -d '/+=' | head -c 20
    else
        tr -dc 'A-Za-z0-9' </dev/urandom | head -c 20
    fi
}

get_public_ip() {
    curl -4fsS --max-time 5 https://api.ipify.org 2>/dev/null \
        || curl -4fsS --max-time 5 https://ifconfig.me 2>/dev/null \
        || echo "YOUR_SERVER_IP"
}

next_peer_ip() {
    local prefix="$1"
    local peers_file="$2"
    local i
    for ((i=2; i<=250; i++)); do
        local ip="${prefix}.${i}"
        if [[ ! -f "$peers_file" ]] || ! grep -q "\"${ip}\"" "$peers_file"; then
            echo "$ip"
            return 0
        fi
    done
    echo "${prefix}.251"
}

print_yamabiko_config() {
    local host="$1"
    local port="$2"
    local name="$3"
    local password="$4"
    local ip="$5"
    local fec="$6"
    local obfs="$7"

    echo ""
    echo -e "${BLUE}========== 客户端配置 (yamabiko.toml) [${name}] ==========${PLAIN}"
    cat <<EOF
password = "${password}"
exits    = ["vps=${host}:${port}"]
tun-addr = "${ip}/24"
# 如无管理员权限可改为 SOCKS5 模式:
# socks-listen = "127.0.0.1:1080"

[fec]
enabled = ${fec}

[obfs]
enabled = ${obfs}
EOF
    echo -e "${BLUE}===========================================================${PLAIN}"
    echo ""
}

standalone_deploy() {
    require_root
    if [[ ! -x "${TSUBASA_BIN_DIR}/tsubasa-tun" ]]; then
        install_tsubasa_binaries
    fi

    local port tun_subnet client_name client_pw fec obfs streams
    read -rp "监听 UDP 端口 [默认 15300]: " port
    port="${port:-15300}"
    read -rp "TUN 服务端地址 CIDR [默认 10.9.0.1/24]: " tun_subnet
    tun_subnet="${tun_subnet:-10.9.0.1/24}"
    read -rp "首个客户端名称 [默认 client1]: " client_name
    client_name="${client_name:-client1}"
    client_name="$(echo "$client_name" | tr -cd 'A-Za-z0-9_-')"
    [[ -z "$client_name" ]] && client_name="client1"

    local default_pw
    default_pw="$(random_secret)"
    read -rp "首个客户端密码 [回车自动生成: ${default_pw}]: " client_pw
    client_pw="${client_pw:-$default_pw}"

    fec="true"
    obfs="true"
    streams="true"

    local prefix
    prefix="$(echo "$tun_subnet" | cut -d'/' -f1 | awk -F. '{print $1"."$2"."$3}')"
    local client_ip="${prefix}.2"

    mkdir -p "$TSUBASA_CONF_DIR"
    chmod 700 "$TSUBASA_CONF_DIR"

    cat > "${TSUBASA_CONF_DIR}/exit.toml" <<EOF
mode     = "server"
listen   = ":${port}"
tun-addr = "${tun_subnet}"
gateway  = true
streams  = ${streams}
fec      = ${fec}
obfs     = ${obfs}
multi    = true
peers    = "${TSUBASA_CONF_DIR}/peers.toml"
EOF
    chmod 600 "${TSUBASA_CONF_DIR}/exit.toml"

    cat > "${TSUBASA_CONF_DIR}/peers.toml" <<EOF
[${client_name}]
password = "${client_pw}"
ips = ["${client_ip}"]
EOF
    chmod 600 "${TSUBASA_CONF_DIR}/peers.toml"

    install_systemd_unit
    if command -v systemctl >/dev/null 2>&1; then
        systemctl enable --now tsubasa-tun.service
        systemctl restart tsubasa-tun.service
        log_info "tsubasa-tun.service 已启动并设置开机自启"
    else
        log_warn "未检测到 systemd，请手动运行: ${TSUBASA_BIN_DIR}/tsubasa-tun -config ${TSUBASA_CONF_DIR}/exit.toml"
    fi

    local pub_ip
    pub_ip="$(get_public_ip)"
    print_yamabiko_config "$pub_ip" "$port" "$client_name" "$client_pw" "$client_ip" "$fec" "$obfs"
}

manage_clients_menu() {
    local peers_file="${TSUBASA_CONF_DIR}/peers.toml"
    local exit_file="${TSUBASA_CONF_DIR}/exit.toml"
    if [[ ! -f "$peers_file" || ! -f "$exit_file" ]]; then
        log_warn "未检测到独立配置文件 (${exit_file})，请先执行“独立部署 Tsubasa VPN 服务端”或通过 3x-ui 面板管理。"
        return 0
    fi
    local port prefix fec obfs pub_ip
    port="$(grep -E '^listen' "$exit_file" | sed -E 's/.*:([0-9]+).*/\1/' | head -n1 || echo 15300)"
    prefix="$(grep -E '^tun-addr' "$exit_file" | sed -E 's/.*"([0-9]+\.[0-9]+\.[0-9]+)\..*/\1/' | head -n1 || echo 10.9.0)"
    fec="$(grep -E '^fec' "$exit_file" | awk -F= '{gsub(/[[:space:]]/,"",$2); print $2}' | head -n1 || echo true)"
    obfs="$(grep -E '^obfs' "$exit_file" | awk -F= '{gsub(/[[:space:]]/,"",$2); print $2}' | head -n1 || echo true)"
    pub_ip="$(get_public_ip)"

    echo ""
    echo "1. 查看现有客户端"
    echo "2. 添加新客户端"
    echo "3. 修改客户端密码"
    echo "4. 删除客户端"
    echo "0. 返回上级"
    read -rp "请选择: " sub
    case "$sub" in
        1)
            cat "$peers_file"
            ;;
        2)
            local cname cpw cip
            read -rp "新客户端名称 (仅字母数字_-): " cname
            cname="$(echo "$cname" | tr -cd 'A-Za-z0-9_-')"
            [[ -z "$cname" ]] && { log_err "名称无效"; return 1; }
            if grep -q "^\[${cname}\]$" "$peers_file"; then
                log_err "客户端 ${cname} 已存在"
                return 1
            fi
            local dpw
            dpw="$(random_secret)"
            read -rp "密码 [回车自动生成: ${dpw}]: " cpw
            cpw="${cpw:-$dpw}"
            cip="$(next_peer_ip "$prefix" "$peers_file")"
            cat >> "$peers_file" <<EOF

[${cname}]
password = "${cpw}"
ips = ["${cip}"]
EOF
            chmod 600 "$peers_file"
            systemctl restart tsubasa-tun.service 2>/dev/null || true
            log_info "已添加客户端 ${cname} (${cip}) 并重启服务"
            print_yamabiko_config "$pub_ip" "$port" "$cname" "$cpw" "$cip" "$fec" "$obfs"
            ;;
        3)
            local cname newpw
            read -rp "要修改密码的客户端名称: " cname
            if ! grep -q "^\[${cname}\]$" "$peers_file"; then
                log_err "未找到客户端 ${cname}"
                return 1
            fi
            local dpw
            dpw="$(random_secret)"
            read -rp "新密码 [回车自动生成: ${dpw}]: " newpw
            newpw="${newpw:-$dpw}"
            awk -v sec="[${cname}]" -v pw="$newpw" '
                $0 == sec { in_sec=1; print; next }
                /^\[/ { in_sec=0 }
                in_sec && /^password[[:space:]]*=/ { print "password = \"" pw "\""; next }
                { print }
            ' "$peers_file" > "${peers_file}.tmp" && mv "${peers_file}.tmp" "$peers_file"
            chmod 600 "$peers_file"
            systemctl restart tsubasa-tun.service 2>/dev/null || true
            log_info "已更新 ${cname} 密码为: ${newpw} 并重启服务"
            ;;
        4)
            local cname
            read -rp "要删除的客户端名称: " cname
            if ! grep -q "^\[${cname}\]$" "$peers_file"; then
                log_err "未找到客户端 ${cname}"
                return 1
            fi
            awk -v sec="[${cname}]" '
                $0 == sec { skip=1; next }
                /^\[/ { skip=0 }
                !skip { print }
            ' "$peers_file" > "${peers_file}.tmp" && mv "${peers_file}.tmp" "$peers_file"
            chmod 600 "$peers_file"
            systemctl restart tsubasa-tun.service 2>/dev/null || true
            log_info "已删除客户端 ${cname} 并重启服务"
            ;;
        *) return 0 ;;
    esac
}

uninstall_tsubasa() {
    require_root
    local purge="${1:-false}"
    if command -v systemctl >/dev/null 2>&1; then
        systemctl stop tsubasa-tun.service 2>/dev/null || true
        systemctl disable tsubasa-tun.service 2>/dev/null || true
        rm -f "$TSUBASA_SERVICE_FILE"
        systemctl daemon-reload 2>/dev/null || true
    fi
    for bin in tsubasa-tun tsubasa-server tsubasa-client tsubasa-middle; do
        rm -f "${TSUBASA_BIN_DIR}/${bin}"
    done
    if [[ "$purge" == "true" ]]; then
        rm -rf "$TSUBASA_CONF_DIR" "$TSUBASA_RUN_DIR"
    fi
    log_info "Tsubasa 已卸载。"
}

show_status() {
    if [[ -x "${TSUBASA_BIN_DIR}/tsubasa-tun" ]]; then
        local ver
        ver="$("${TSUBASA_BIN_DIR}/tsubasa-tun" -version 2>&1 | head -n1 || true)"
        echo -e "安装状态: ${GREEN}已安装${PLAIN} (${ver:-unknown})"
        echo -e "二进制路径: ${TSUBASA_BIN_DIR}/tsubasa-tun"
    else
        echo -e "安装状态: ${YELLOW}未安装${PLAIN}"
    fi
    if command -v systemctl >/dev/null 2>&1 && systemctl list-unit-files | grep -q '^tsubasa-tun.service'; then
        echo -n "独立服务状态: "
        systemctl is-active tsubasa-tun.service || true
    fi
}

interactive_menu() {
    while true; do
        echo ""
        echo -e "${BLUE}========== Tsubasa 一键安装与管理脚本 ==========${PLAIN}"
        show_status
        echo "------------------------------------------------"
        echo "1. 安装 / 更新 Tsubasa 服务（供 3x-ui 或独立使用）"
        echo "2. 独立部署 Tsubasa VPN 服务端（生成配置并启动）"
        echo "3. 独立客户端管理（查看 / 添加 / 改密 / 删除）"
        echo "4. 查看独立服务日志"
        echo "5. 重启独立 Tsubasa 服务"
        echo "6. 停止独立 Tsubasa 服务"
        echo "7. 卸载 Tsubasa 服务"
        echo "0. 退出"
        echo "------------------------------------------------"
        read -rp "请输入选项 [0-7]: " choice
        case "$choice" in
            1) install_tsubasa_binaries ;;
            2) standalone_deploy ;;
            3) manage_clients_menu ;;
            4) journalctl -u tsubasa-tun.service -n 50 --no-pager 2>/dev/null || log_warn "无 systemd 日志" ;;
            5) systemctl restart tsubasa-tun.service 2>/dev/null && log_info "已重启" || log_warn "重启失败" ;;
            6) systemctl stop tsubasa-tun.service 2>/dev/null && log_info "已停止" || log_warn "停止失败" ;;
            7) uninstall_tsubasa false ;;
            0) exit 0 ;;
            *) log_warn "无效选项" ;;
        esac
    done
}

case "${1:-}" in
    --install-only)
        install_tsubasa_binaries
        ;;
    --uninstall)
        uninstall_tsubasa false
        ;;
    --purge)
        uninstall_tsubasa true
        ;;
    --status)
        show_status
        ;;
    --help|-h)
        echo "Usage: $0 [--install-only | --status | --uninstall | --purge]"
        ;;
    "")
        interactive_menu
        ;;
    *)
        log_err "未知参数: $1"
        exit 1
        ;;
esac
