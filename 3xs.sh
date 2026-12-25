#!/bin/bash

red='\033[0;31m'
green='\033[0;32m'
blue='\033[0;34m'
yellow='\033[0;33m'
plain='\033[0m'

cur_dir=$(pwd)

xui_folder="${XUI_MAIN_FOLDER:=/usr/local/x-ui}"
xui_service="${XUI_SERVICE:=/etc/systemd/system}"

# check root
[[ $EUID -ne 0 ]] && echo -e "${red}Fatal error: ${plain} Please run this script with root privilege \n " && exit 1

# Check OS and set release variable
if [[ -f /etc/os-release ]]; then
    source /etc/os-release
    release=$ID
elif [[ -f /usr/lib/os-release ]]; then
    source /usr/lib/os-release
    release=$ID
else
    echo "Failed to check the system OS, please contact the author!" >&2
    exit 1
fi
echo "The OS release is: $release"

arch() {
    case "$(uname -m)" in
        x86_64 | x64 | amd64) echo 'amd64' ;;
        armv8* | armv8 | arm64 | aarch64) echo 'arm64' ;;
        *) echo -e "${red}Unsupported CPU architecture! Only amd64 and arm64 are supported.${plain}" && exit 1 ;;
    esac
}

echo "Arch: $(arch)"

xray_asset_arch() {
    case "$(arch)" in
        amd64) echo '64' ;;
        arm64) echo 'arm64-v8a' ;;
        *) echo '' ;;
    esac
}

install_default_xray() {
    local xray_version="${XRAY_VERSION:-v26.4.25}"
    local asset_arch="$(xray_asset_arch)"
    local target_arch="$(arch)"
    local target_name="xray-linux-${target_arch}"

    if [[ -z "${asset_arch}" ]]; then
        echo -e "${yellow}Skipping Xray-core replacement for unsupported arch: ${target_arch}${plain}"
        return 0
    fi

    if [[ "${target_arch}" == "armv5" || "${target_arch}" == "armv6" || "${target_arch}" == "armv7" ]]; then
        target_name="xray-linux-arm"
    fi

    if [[ -f "bin/${target_name}" && -z "${XRAY_VERSION:-}" ]]; then
        echo -e "${green}Using bundled Xray-core binary: bin/${target_name}${plain}"
        chmod +x "bin/${target_name}"
        return 0
    fi

    echo -e "${green}Installing default Xray-core ${xray_version}...${plain}"
    mkdir -p bin
    curl -4fL -o /tmp/xray-core.zip "https://github.com/XTLS/Xray-core/releases/download/${xray_version}/Xray-linux-${asset_arch}.zip"
    if [[ $? -ne 0 ]]; then
        echo -e "${red}Failed to download Xray-core ${xray_version}${plain}"
        exit 1
    fi
    rm -rf /tmp/xray-core
    mkdir -p /tmp/xray-core
    unzip -o /tmp/xray-core.zip -d /tmp/xray-core >/dev/null
    if [[ $? -ne 0 || ! -f /tmp/xray-core/xray ]]; then
        echo -e "${red}Failed to extract Xray-core ${xray_version}${plain}"
        exit 1
    fi
    mv -f /tmp/xray-core/xray "bin/${target_name}"
    chmod +x "bin/${target_name}"
    rm -rf /tmp/xray-core /tmp/xray-core.zip
}

# Resilient download helper: retries transient GitHub/Fastly 503 errors and supports fallback URLs.
download_file_retry() {
    local dest="$1"
    shift
    local url attempt
    for url in "$@"; do
        for attempt in 1 2 3; do
            rm -f "${dest}.part"
            if curl -4fLsS --connect-timeout 15 --max-time 180 -o "${dest}.part" "${url}"; then
                if [[ -s "${dest}.part" ]]; then
                    mv -f "${dest}.part" "${dest}"
                    return 0
                fi
            fi
            sleep 2
        done
        rm -f "${dest}.part"
    done
    return 1
}

download_repo_file() {
    local rel_path="$1"
    local dest="$2"
    download_file_retry "${dest}" \
        "https://raw.githubusercontent.com/scssw/3xs/main/${rel_path}" \
        "https://cdn.jsdelivr.net/gh/scssw/3xs@main/${rel_path}" \
        "https://fastly.jsdelivr.net/gh/scssw/3xs@main/${rel_path}"
}

fetch_latest_release_tag() {
    local tag="" attempt
    for attempt in 1 2 3; do
        tag=$(curl -4fsSL --connect-timeout 10 --max-time 20 "https://api.github.com/repos/scssw/3xs/releases/latest" 2>/dev/null \
            | grep '"tag_name":' | sed -E 's/.*"([^"]+)".*/\1/' | head -n1 || true)
        if [[ -n "${tag}" ]]; then
            echo "${tag}"
            return 0
        fi
        # Fallback: resolve /releases/latest 302 Location header (avoids GitHub API rate limit / 503)
        tag=$(curl -4fsSI --connect-timeout 10 --max-time 20 "https://github.com/scssw/3xs/releases/latest" 2>/dev/null \
            | tr -d '\r' | awk -F'/tag/' 'tolower($0) ~ /^location:/ && NF>1 {print $2; exit}' || true)
        if [[ -n "${tag}" ]]; then
            echo "${tag}"
            return 0
        fi
        sleep 2
    done
    return 1
}

install_default_tsubasa() {
    local rel_tag="${1:-}"
    local target_arch="$(arch)"
    local tsubasa_url=""

    if [[ "${SKIP_TSUBASA_INSTALL:-0}" == "1" ]]; then
        echo -e "${yellow}SKIP_TSUBASA_INSTALL=1, skipping Tsubasa installation.${plain}"
        return 0
    fi

    if [[ "${target_arch}" != "amd64" && "${target_arch}" != "arm64" ]]; then
        echo -e "${yellow}Skipping Tsubasa installation for unsupported arch: ${target_arch}${plain}"
        return 0
    fi

    if [[ -n "${rel_tag}" ]]; then
        tsubasa_url="https://github.com/scssw/3xs/releases/download/${rel_tag}/tsubasa-linux-${target_arch}.tar.gz"
    else
        tsubasa_url="https://github.com/scssw/3xs/releases/latest/download/tsubasa-linux-${target_arch}.tar.gz"
    fi

    echo -e "${green}Installing Tsubasa service (${target_arch})...${plain}"
    rm -rf /tmp/tsubasa-install /tmp/tsubasa.tar.gz
    mkdir -p /tmp/tsubasa-install

    local fallback_url="https://github.com/scssw/3xs/releases/latest/download/tsubasa-linux-${target_arch}.tar.gz"
    if [[ "${fallback_url}" != "${tsubasa_url}" ]]; then
        download_file_retry /tmp/tsubasa.tar.gz "${tsubasa_url}" "${fallback_url}" || true
    else
        download_file_retry /tmp/tsubasa.tar.gz "${tsubasa_url}" || true
    fi

    if [[ ! -s /tmp/tsubasa.tar.gz ]] || ! tar -xzf /tmp/tsubasa.tar.gz -C /tmp/tsubasa-install 2>/dev/null; then
        echo -e "${yellow}Warning: Failed to download/extract Tsubasa archive; you can still install it later from 3x-ui panel or tsubasa.sh.${plain}"
        rm -rf /tmp/tsubasa-install /tmp/tsubasa.tar.gz
        return 0
    fi

    local found_tun
    found_tun="$(find /tmp/tsubasa-install -type f -name 'tsubasa-tun' | head -n1 || true)"
    if [[ -z "${found_tun}" ]]; then
        echo -e "${yellow}Warning: tsubasa-tun binary not found in archive; skipping.${plain}"
        rm -rf /tmp/tsubasa-install /tmp/tsubasa.tar.gz
        return 0
    fi

    local src_dir
    src_dir="$(dirname "${found_tun}")"
    mkdir -p /usr/local/bin /etc/tsubasa /etc/tsubasa/xui /run/tsubasa-xui
    chmod 700 /etc/tsubasa /etc/tsubasa/xui /run/tsubasa-xui

    for bin_name in tsubasa-tun tsubasa-server tsubasa-client tsubasa-middle; do
        if [[ -f "${src_dir}/${bin_name}" ]]; then
            install -m 0755 "${src_dir}/${bin_name}" "/usr/local/bin/${bin_name}"
        fi
    done

    if [[ ! -c /dev/net/tun ]]; then
        modprobe tun >/dev/null 2>&1 || true
        if [[ ! -c /dev/net/tun ]]; then
            mkdir -p /dev/net
            mknod /dev/net/tun c 10 200 >/dev/null 2>&1 || true
            chmod 666 /dev/net/tun >/dev/null 2>&1 || true
        fi
    fi

    rm -rf /tmp/tsubasa-install /tmp/tsubasa.tar.gz
    ensure_time_sync
    local tsubasa_ver
    tsubasa_ver="$(/usr/local/bin/tsubasa-tun -version 2>&1 | head -n1 || true)"
    echo -e "${green}Tsubasa installed successfully: ${tsubasa_ver:-/usr/local/bin/tsubasa-tun}${plain}"
}

ensure_time_sync() {
    # Tsubasa rejects handshakes when client/server clock skew exceeds 120 seconds.
    if command -v timedatectl >/dev/null 2>&1; then
        if [[ "$(timedatectl show -p NTPSynchronized --value 2>/dev/null || true)" == "yes" ]]; then
            return 0
        fi
    fi

    echo -e "${yellow}Checking system clock / NTP sync (required for Tsubasa <=120s skew)...${plain}"
    if command -v hwclock >/dev/null 2>&1; then
        hwclock -s >/dev/null 2>&1 || true
    fi

    if ! command -v chronyd >/dev/null 2>&1 && [[ ! -x /lib/systemd/systemd-timesyncd ]] && [[ ! -x /usr/lib/systemd/systemd-timesyncd ]]; then
        case "${release}" in
            ubuntu | debian | armbian)
                apt-get install -y -q chrony >/dev/null 2>&1 || true
                ;;
            fedora | amzn | virtuozzo | rhel | almalinux | rocky | ol | centos)
                (dnf install -y -q chrony || yum install -y -q chrony) >/dev/null 2>&1 || true
                ;;
            alpine)
                apk add chrony >/dev/null 2>&1 || true
                ;;
        esac
    fi

    if command -v systemctl >/dev/null 2>&1; then
        systemctl enable --now chrony >/dev/null 2>&1 \
            || systemctl enable --now chronyd >/dev/null 2>&1 \
            || systemctl enable --now systemd-timesyncd >/dev/null 2>&1 \
            || true
        timedatectl set-ntp true >/dev/null 2>&1 || true
    fi
    if command -v chronyc >/dev/null 2>&1; then
        chronyc -a makestep >/dev/null 2>&1 || true
    fi
}

# Simple helpers
is_ipv4() {
    [[ "$1" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] && return 0 || return 1
}
is_ipv6() {
    [[ "$1" =~ : ]] && return 0 || return 1
}
is_ip() {
    is_ipv4 "$1" || is_ipv6 "$1"
}
is_domain() {
    [[ "$1" =~ ^([A-Za-z0-9](-*[A-Za-z0-9])*\.)+(xn--[a-z0-9]{2,}|[A-Za-z]{2,})$ ]] && return 0 || return 1
}

# Port helpers
is_port_in_use() {
    local port="$1"
    if command -v ss > /dev/null 2>&1; then
        ss -ltn 2> /dev/null | awk -v p=":${port}$" '$4 ~ p {exit 0} END {exit 1}'
        return
    fi
    if command -v netstat > /dev/null 2>&1; then
        netstat -lnt 2> /dev/null | awk -v p=":${port} " '$4 ~ p {exit 0} END {exit 1}'
        return
    fi
    if command -v lsof > /dev/null 2>&1; then
        lsof -nP -iTCP:${port} -sTCP:LISTEN > /dev/null 2>&1 && return 0
    fi
    return 1
}

install_base() {
    case "${release}" in
        ubuntu | debian | armbian)
            apt-get update && apt-get install -y -q cron curl tar unzip tzdata socat ca-certificates openssl
            ;;
        fedora | amzn | virtuozzo | rhel | almalinux | rocky | ol)
            dnf -y update && dnf install -y -q cronie curl tar unzip tzdata socat ca-certificates openssl
            ;;
        centos)
            if [[ "${VERSION_ID}" =~ ^7 ]]; then
                yum -y update && yum install -y cronie curl tar unzip tzdata socat ca-certificates openssl
            else
                dnf -y update && dnf install -y -q cronie curl tar unzip tzdata socat ca-certificates openssl
            fi
            ;;
        arch | manjaro | parch)
            pacman -Syu && pacman -Syu --noconfirm cronie curl tar unzip tzdata socat ca-certificates openssl
            ;;
        opensuse-tumbleweed | opensuse-leap)
            zypper refresh && zypper -q install -y cron curl tar unzip timezone socat ca-certificates openssl
            ;;
        alpine)
            apk update && apk add dcron curl tar unzip tzdata socat ca-certificates openssl
            ;;
        *)
            apt-get update && apt-get install -y -q cron curl tar unzip tzdata socat ca-certificates openssl
            ;;
    esac
}

gen_random_string() {
    local length="$1"
    openssl rand -base64 $((length * 2)) \
        | tr -dc 'a-zA-Z0-9' \
        | head -c "$length"
}

install_acme() {
    echo -e "${green}Installing acme.sh for SSL certificate management...${plain}"
    cd ~ || return 1
    curl -s https://get.acme.sh | sh > /dev/null 2>&1
    if [ $? -ne 0 ]; then
        echo -e "${red}Failed to install acme.sh${plain}"
        return 1
    else
        echo -e "${green}acme.sh installed successfully${plain}"
    fi
    return 0
}

setup_ssl_certificate() {
    local domain="$1"
    local server_ip="$2"
    local existing_port="$3"
    local existing_webBasePath="$4"

    echo -e "${green}Setting up SSL certificate...${plain}"

    # Check if acme.sh is installed
    if ! command -v ~/.acme.sh/acme.sh &> /dev/null; then
        install_acme
        if [ $? -ne 0 ]; then
            echo -e "${yellow}Failed to install acme.sh, skipping SSL setup${plain}"
            return 1
        fi
    fi

    # Create certificate directory
    local certPath="/root/cert/${domain}"
    mkdir -p "$certPath"

    # Issue certificate
    echo -e "${green}Issuing SSL certificate for ${domain}...${plain}"
    echo -e "${yellow}Note: Port 80 must be open and accessible from the internet${plain}"

    ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force > /dev/null 2>&1
    ~/.acme.sh/acme.sh --issue -d ${domain} --listen-v6 --standalone --httpport 80 --force

    if [ $? -ne 0 ]; then
        echo -e "${yellow}Failed to issue certificate for ${domain}${plain}"
        echo -e "${yellow}Please ensure port 80 is open and try again later with: x-ui${plain}"
        rm -rf ~/.acme.sh/${domain} 2> /dev/null
        rm -rf "$certPath" 2> /dev/null
        return 1
    fi

    # Install certificate
    ~/.acme.sh/acme.sh --installcert -d ${domain} \
        --key-file /root/cert/${domain}/privkey.pem \
        --fullchain-file /root/cert/${domain}/fullchain.pem \
        --reloadcmd "systemctl restart x-ui" > /dev/null 2>&1

    if [ $? -ne 0 ]; then
        echo -e "${yellow}Failed to install certificate${plain}"
        return 1
    fi

    # Enable auto-renew
    ~/.acme.sh/acme.sh --upgrade --auto-upgrade > /dev/null 2>&1
    # Secure permissions: private key readable only by owner
    chmod 600 $certPath/privkey.pem 2> /dev/null
    chmod 644 $certPath/fullchain.pem 2> /dev/null

    # Set certificate for panel
    local webCertFile="/root/cert/${domain}/fullchain.pem"
    local webKeyFile="/root/cert/${domain}/privkey.pem"

    if [[ -f "$webCertFile" && -f "$webKeyFile" ]]; then
        ${xui_folder}/x-ui cert -webCert "$webCertFile" -webCertKey "$webKeyFile" > /dev/null 2>&1
        echo -e "${green}SSL certificate installed and configured successfully!${plain}"
        return 0
    else
        echo -e "${yellow}Certificate files not found${plain}"
        return 1
    fi
}

# Issue Let's Encrypt IP certificate with shortlived profile (~6 days validity)
# Requires acme.sh and port 80 open for HTTP-01 challenge
setup_ip_certificate() {
    local ipv4="$1"
    local ipv6="$2" # optional

    echo -e "${green}Setting up Let's Encrypt IP certificate (shortlived profile)...${plain}"
    echo -e "${yellow}Note: IP certificates are valid for ~6 days and will auto-renew.${plain}"
    echo -e "${yellow}Default listener is port 80. If you choose another port, ensure external port 80 forwards to it.${plain}"

    # Check for acme.sh
    if ! command -v ~/.acme.sh/acme.sh &> /dev/null; then
        install_acme
        if [ $? -ne 0 ]; then
            echo -e "${red}Failed to install acme.sh${plain}"
            return 1
        fi
    fi

    # Validate IP address
    if [[ -z "$ipv4" ]]; then
        echo -e "${red}IPv4 address is required${plain}"
        return 1
    fi

    if ! is_ipv4 "$ipv4"; then
        echo -e "${red}Invalid IPv4 address: $ipv4${plain}"
        return 1
    fi

    # Create certificate directory
    local certDir="/root/cert/ip"
    mkdir -p "$certDir"

    # Build domain arguments
    local domain_args="-d ${ipv4}"
    if [[ -n "$ipv6" ]] && is_ipv6 "$ipv6"; then
        domain_args="${domain_args} -d ${ipv6}"
        echo -e "${green}Including IPv6 address: ${ipv6}${plain}"
    fi

    # Set reload command for auto-renewal (add || true so it doesn't fail during first install)
    local reloadCmd="systemctl restart x-ui 2>/dev/null || rc-service x-ui restart 2>/dev/null || true"

    # Choose port for HTTP-01 listener (default 80, prompt override)
    local WebPort=""
    read -rp "Port to use for ACME HTTP-01 listener (default 80): " WebPort
    WebPort="${WebPort:-80}"
    if ! [[ "${WebPort}" =~ ^[0-9]+$ ]] || ((WebPort < 1 || WebPort > 65535)); then
        echo -e "${red}Invalid port provided. Falling back to 80.${plain}"
        WebPort=80
    fi
    echo -e "${green}Using port ${WebPort} for standalone validation.${plain}"
    if [[ "${WebPort}" -ne 80 ]]; then
        echo -e "${yellow}Reminder: Let's Encrypt still connects on port 80; forward external port 80 to ${WebPort}.${plain}"
    fi

    # Ensure chosen port is available
    while true; do
        if is_port_in_use "${WebPort}"; then
            echo -e "${yellow}Port ${WebPort} is in use.${plain}"

            local alt_port=""
            read -rp "Enter another port for acme.sh standalone listener (leave empty to abort): " alt_port
            alt_port="${alt_port// /}"
            if [[ -z "${alt_port}" ]]; then
                echo -e "${red}Port ${WebPort} is busy; cannot proceed.${plain}"
                return 1
            fi
            if ! [[ "${alt_port}" =~ ^[0-9]+$ ]] || ((alt_port < 1 || alt_port > 65535)); then
                echo -e "${red}Invalid port provided.${plain}"
                return 1
            fi
            WebPort="${alt_port}"
            continue
        else
            echo -e "${green}Port ${WebPort} is free and ready for standalone validation.${plain}"
            break
        fi
    done

    # Issue certificate with shortlived profile
    echo -e "${green}Issuing IP certificate for ${ipv4}...${plain}"
    ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force > /dev/null 2>&1

    ~/.acme.sh/acme.sh --issue \
        ${domain_args} \
        --standalone \
        --server letsencrypt \
        --certificate-profile shortlived \
        --days 6 \
        --httpport ${WebPort} \
        --force

    if [ $? -ne 0 ]; then
        echo -e "${red}Failed to issue IP certificate${plain}"
        echo -e "${yellow}Please ensure port ${WebPort} is reachable (or forwarded from external port 80)${plain}"
        # Cleanup acme.sh data for both IPv4 and IPv6 if specified
        rm -rf ~/.acme.sh/${ipv4} 2> /dev/null
        [[ -n "$ipv6" ]] && rm -rf ~/.acme.sh/${ipv6} 2> /dev/null
        rm -rf ${certDir} 2> /dev/null
        return 1
    fi

    echo -e "${green}Certificate issued successfully, installing...${plain}"

    # Install certificate
    # Note: acme.sh may report "Reload error" and exit non-zero if reloadcmd fails,
    # but the cert files are still installed. We check for files instead of exit code.
    ~/.acme.sh/acme.sh --installcert -d ${ipv4} \
        --key-file "${certDir}/privkey.pem" \
        --fullchain-file "${certDir}/fullchain.pem" \
        --reloadcmd "${reloadCmd}" 2>&1 || true

    # Verify certificate files exist (don't rely on exit code - reloadcmd failure causes non-zero)
    if [[ ! -f "${certDir}/fullchain.pem" || ! -f "${certDir}/privkey.pem" ]]; then
        echo -e "${red}Certificate files not found after installation${plain}"
        # Cleanup acme.sh data for both IPv4 and IPv6 if specified
        rm -rf ~/.acme.sh/${ipv4} 2> /dev/null
        [[ -n "$ipv6" ]] && rm -rf ~/.acme.sh/${ipv6} 2> /dev/null
        rm -rf ${certDir} 2> /dev/null
        return 1
    fi

    echo -e "${green}Certificate files installed successfully${plain}"

    # Enable auto-upgrade for acme.sh (ensures cron job runs)
    ~/.acme.sh/acme.sh --upgrade --auto-upgrade > /dev/null 2>&1

    # Secure permissions: private key readable only by owner
    chmod 600 ${certDir}/privkey.pem 2> /dev/null
    chmod 644 ${certDir}/fullchain.pem 2> /dev/null

    # Configure panel to use the certificate
    echo -e "${green}Setting certificate paths for the panel...${plain}"
    ${xui_folder}/x-ui cert -webCert "${certDir}/fullchain.pem" -webCertKey "${certDir}/privkey.pem"

    if [ $? -ne 0 ]; then
        echo -e "${yellow}Warning: Could not set certificate paths automatically${plain}"
        echo -e "${yellow}Certificate files are at:${plain}"
        echo -e "  Cert: ${certDir}/fullchain.pem"
        echo -e "  Key:  ${certDir}/privkey.pem"
    else
        echo -e "${green}Certificate paths configured successfully${plain}"
    fi

    echo -e "${green}IP certificate installed and configured successfully!${plain}"
    echo -e "${green}Certificate valid for ~6 days, auto-renews via acme.sh cron job.${plain}"
    echo -e "${yellow}acme.sh will automatically renew and reload x-ui before expiry.${plain}"
    return 0
}

# Comprehensive manual SSL certificate issuance via acme.sh
ssl_cert_issue() {
    local existing_webBasePath=$(${xui_folder}/x-ui setting -show true | grep 'webBasePath:' | awk -F': ' '{print $2}' | tr -d '[:space:]' | sed 's#^/##')
    local existing_port=$(${xui_folder}/x-ui setting -show true | grep 'port:' | awk -F': ' '{print $2}' | tr -d '[:space:]')

    # check for acme.sh first
    if ! command -v ~/.acme.sh/acme.sh &> /dev/null; then
        echo "acme.sh could not be found. Installing now..."
        cd ~ || return 1
        curl -s https://get.acme.sh | sh
        if [ $? -ne 0 ]; then
            echo -e "${red}Failed to install acme.sh${plain}"
            return 1
        else
            echo -e "${green}acme.sh installed successfully${plain}"
        fi
    fi

    # get the domain here, and we need to verify it
    local domain=""
    while true; do
        read -rp "Please enter your domain name: " domain
        domain="${domain// /}" # Trim whitespace

        if [[ -z "$domain" ]]; then
            echo -e "${red}Domain name cannot be empty. Please try again.${plain}"
            continue
        fi

        if ! is_domain "$domain"; then
            echo -e "${red}Invalid domain format: ${domain}. Please enter a valid domain name.${plain}"
            continue
        fi

        break
    done
    echo -e "${green}Your domain is: ${domain}, checking it...${plain}"
    SSL_ISSUED_DOMAIN="${domain}"

    # detect existing certificate and reuse it if present
    local cert_exists=0
    if ~/.acme.sh/acme.sh --list 2> /dev/null | awk '{print $1}' | grep -Fxq "${domain}"; then
        cert_exists=1
        local certInfo=$(~/.acme.sh/acme.sh --list 2> /dev/null | grep -F "${domain}")
        echo -e "${yellow}Existing certificate found for ${domain}, will reuse it.${plain}"
        [[ -n "${certInfo}" ]] && echo "$certInfo"
    else
        echo -e "${green}Your domain is ready for issuing certificates now...${plain}"
    fi

    # create a directory for the certificate
    certPath="/root/cert/${domain}"
    if [ ! -d "$certPath" ]; then
        mkdir -p "$certPath"
    else
        rm -rf "$certPath"
        mkdir -p "$certPath"
    fi

    # get the port number for the standalone server
    local WebPort=80
    read -rp "Please choose which port to use (default is 80): " WebPort
    if [[ ${WebPort} -gt 65535 || ${WebPort} -lt 1 ]]; then
        echo -e "${yellow}Your input ${WebPort} is invalid, will use default port 80.${plain}"
        WebPort=80
    fi
    echo -e "${green}Will use port: ${WebPort} to issue certificates. Please make sure this port is open.${plain}"

    # Stop panel temporarily
    echo -e "${yellow}Stopping panel temporarily...${plain}"
    systemctl stop x-ui 2> /dev/null || rc-service x-ui stop 2> /dev/null

    if [[ ${cert_exists} -eq 0 ]]; then
        # issue the certificate
        ~/.acme.sh/acme.sh --set-default-ca --server letsencrypt --force
        ~/.acme.sh/acme.sh --issue -d ${domain} --listen-v6 --standalone --httpport ${WebPort} --force
        if [ $? -ne 0 ]; then
            echo -e "${red}Issuing certificate failed, please check logs.${plain}"
            rm -rf ~/.acme.sh/${domain}
            systemctl start x-ui 2> /dev/null || rc-service x-ui start 2> /dev/null
            return 1
        else
            echo -e "${green}Issuing certificate succeeded, installing certificates...${plain}"
        fi
    else
        echo -e "${green}Using existing certificate, installing certificates...${plain}"
    fi

    # Setup reload command
    reloadCmd="systemctl restart x-ui || rc-service x-ui restart"
    echo -e "${green}Default --reloadcmd for ACME is: ${yellow}systemctl restart x-ui || rc-service x-ui restart${plain}"
    echo -e "${green}This command will run on every certificate issue and renew.${plain}"
    read -rp "Would you like to modify --reloadcmd for ACME? (y/n): " setReloadcmd
    if [[ "$setReloadcmd" == "y" || "$setReloadcmd" == "Y" ]]; then
        echo -e "\n${green}\t1.${plain} Preset: systemctl reload nginx ; systemctl restart x-ui"
        echo -e "${green}\t2.${plain} Input your own command"
        echo -e "${green}\t0.${plain} Keep default reloadcmd"
        read -rp "Choose an option: " choice
        case "$choice" in
            1)
                echo -e "${green}Reloadcmd is: systemctl reload nginx ; systemctl restart x-ui${plain}"
                reloadCmd="systemctl reload nginx ; systemctl restart x-ui"
                ;;
            2)
                echo -e "${yellow}It's recommended to put x-ui restart at the end${plain}"
                read -rp "Please enter your custom reloadcmd: " reloadCmd
                echo -e "${green}Reloadcmd is: ${reloadCmd}${plain}"
                ;;
            *)
                echo -e "${green}Keeping default reloadcmd${plain}"
                ;;
        esac
    fi

    # install the certificate
    local installOutput=""
    installOutput=$(~/.acme.sh/acme.sh --installcert -d ${domain} \
        --key-file /root/cert/${domain}/privkey.pem \
        --fullchain-file /root/cert/${domain}/fullchain.pem --reloadcmd "${reloadCmd}" 2>&1)
    local installRc=$?
    echo "${installOutput}"

    local installWroteFiles=0
    if echo "${installOutput}" | grep -q "Installing key to:" && echo "${installOutput}" | grep -q "Installing full chain to:"; then
        installWroteFiles=1
    fi

    if [[ -f "/root/cert/${domain}/privkey.pem" && -f "/root/cert/${domain}/fullchain.pem" && (${installRc} -eq 0 || ${installWroteFiles} -eq 1) ]]; then
        echo -e "${green}Installing certificate succeeded, enabling auto renew...${plain}"
    else
        echo -e "${red}Installing certificate failed, exiting.${plain}"
        if [[ ${cert_exists} -eq 0 ]]; then
            rm -rf ~/.acme.sh/${domain}
        fi
        systemctl start x-ui 2> /dev/null || rc-service x-ui start 2> /dev/null
        return 1
    fi

    # enable auto-renew
    ~/.acme.sh/acme.sh --upgrade --auto-upgrade
    if [ $? -ne 0 ]; then
        echo -e "${yellow}Auto renew setup had issues, certificate details:${plain}"
        ls -lah /root/cert/${domain}/
        # Secure permissions: private key readable only by owner
        chmod 600 $certPath/privkey.pem 2> /dev/null
        chmod 644 $certPath/fullchain.pem 2> /dev/null
    else
        echo -e "${green}Auto renew succeeded, certificate details:${plain}"
        ls -lah /root/cert/${domain}/
        # Secure permissions: private key readable only by owner
        chmod 600 $certPath/privkey.pem 2> /dev/null
        chmod 644 $certPath/fullchain.pem 2> /dev/null
    fi

    # start panel
    systemctl start x-ui 2> /dev/null || rc-service x-ui start 2> /dev/null

    # Prompt user to set panel paths after successful certificate installation
    read -rp "Would you like to set this certificate for the panel? (y/n): " setPanel
    if [[ "$setPanel" == "y" || "$setPanel" == "Y" ]]; then
        local webCertFile="/root/cert/${domain}/fullchain.pem"
        local webKeyFile="/root/cert/${domain}/privkey.pem"

        if [[ -f "$webCertFile" && -f "$webKeyFile" ]]; then
            ${xui_folder}/x-ui cert -webCert "$webCertFile" -webCertKey "$webKeyFile"
            echo -e "${green}Certificate paths set for the panel${plain}"
            echo -e "${green}Certificate File: $webCertFile${plain}"
            echo -e "${green}Private Key File: $webKeyFile${plain}"
            echo ""
            echo -e "${green}Access URL: https://${domain}:${existing_port}/${existing_webBasePath}${plain}"
            echo -e "${yellow}Panel will restart to apply SSL certificate...${plain}"
            systemctl restart x-ui 2> /dev/null || rc-service x-ui restart 2> /dev/null
        else
            echo -e "${red}Error: Certificate or private key file not found for domain: $domain.${plain}"
        fi
    else
        echo -e "${yellow}Skipping panel path setting.${plain}"
    fi

    return 0
}

# Reusable interactive SSL setup (domain or IP)
# Sets global `SSL_HOST` to the chosen domain/IP for Access URL usage
prompt_and_setup_ssl() {
    local panel_port="$1"
    local web_base_path="$2" # expected without leading slash
    local server_ip="$3"

    local ssl_choice=""

    echo -e "${yellow}Choose SSL certificate setup method:${plain}"
    echo -e "${green}1.${plain} Let's Encrypt for Domain (90-day validity, auto-renews)"
    echo -e "${green}2.${plain} Let's Encrypt for IP Address (6-day validity, auto-renews)"
    echo -e "${green}3.${plain} Custom SSL Certificate (Path to existing files)"
    echo -e "${blue}Note:${plain} Options 1 & 2 require port 80 open. Option 3 requires manual paths."
    read -rp "Choose an option (default 2 for IP): " ssl_choice
    ssl_choice="${ssl_choice// /}" # Trim whitespace

    # Default to 2 (IP cert) if input is empty or invalid (not 1 or 3)
    if [[ "$ssl_choice" != "1" && "$ssl_choice" != "3" ]]; then
        ssl_choice="2"
    fi

    case "$ssl_choice" in
        1)
            # User chose Let's Encrypt domain option
            echo -e "${green}Using Let's Encrypt for domain certificate...${plain}"
            if ssl_cert_issue; then
                local cert_domain="${SSL_ISSUED_DOMAIN}"
                if [[ -z "${cert_domain}" ]]; then
                    cert_domain=$(~/.acme.sh/acme.sh --list 2> /dev/null | tail -1 | awk '{print $1}')
                fi

                if [[ -n "${cert_domain}" ]]; then
                    SSL_HOST="${cert_domain}"
                    echo -e "${green}✓ SSL certificate configured successfully with domain: ${cert_domain}${plain}"
                else
                    echo -e "${yellow}SSL setup may have completed, but domain extraction failed${plain}"
                    SSL_HOST="${server_ip}"
                fi
            else
                echo -e "${red}SSL certificate setup failed for domain mode.${plain}"
                SSL_HOST="${server_ip}"
            fi
            ;;
        2)
            # User chose Let's Encrypt IP certificate option
            echo -e "${green}Using Let's Encrypt for IP certificate (shortlived profile)...${plain}"

            # Ask for optional IPv6
            local ipv6_addr=""
            read -rp "Do you have an IPv6 address to include? (leave empty to skip): " ipv6_addr
            ipv6_addr="${ipv6_addr// /}" # Trim whitespace

            # Stop panel if running (port 80 needed)
            if [[ $release == "alpine" ]]; then
                rc-service x-ui stop > /dev/null 2>&1
            else
                systemctl stop x-ui > /dev/null 2>&1
            fi

            setup_ip_certificate "${server_ip}" "${ipv6_addr}"
            if [ $? -eq 0 ]; then
                SSL_HOST="${server_ip}"
                echo -e "${green}✓ Let's Encrypt IP certificate configured successfully${plain}"
            else
                echo -e "${red}✗ IP certificate setup failed. Please check port 80 is open.${plain}"
                SSL_HOST="${server_ip}"
            fi
            ;;
        3)
            # User chose Custom Paths (User Provided) option
            echo -e "${green}Using custom existing certificate...${plain}"
            local custom_cert=""
            local custom_key=""
            local custom_domain=""

            # 3.1 Request Domain to compose Panel URL later
            read -rp "Please enter domain name certificate issued for: " custom_domain
            custom_domain="${custom_domain// /}" # Remove spaces

            # 3.2 Loop for Certificate Path
            while true; do
                read -rp "Input certificate path (keywords: .crt / fullchain): " custom_cert
                # Strip quotes if present
                custom_cert=$(echo "$custom_cert" | tr -d '"' | tr -d "'")

                if [[ -f "$custom_cert" && -r "$custom_cert" && -s "$custom_cert" ]]; then
                    break
                elif [[ ! -f "$custom_cert" ]]; then
                    echo -e "${red}Error: File does not exist! Try again.${plain}"
                elif [[ ! -r "$custom_cert" ]]; then
                    echo -e "${red}Error: File exists but is not readable (check permissions)!${plain}"
                else
                    echo -e "${red}Error: File is empty!${plain}"
                fi
            done

            # 3.3 Loop for Private Key Path
            while true; do
                read -rp "Input private key path (keywords: .key / privatekey): " custom_key
                # Strip quotes if present
                custom_key=$(echo "$custom_key" | tr -d '"' | tr -d "'")

                if [[ -f "$custom_key" && -r "$custom_key" && -s "$custom_key" ]]; then
                    break
                elif [[ ! -f "$custom_key" ]]; then
                    echo -e "${red}Error: File does not exist! Try again.${plain}"
                elif [[ ! -r "$custom_key" ]]; then
                    echo -e "${red}Error: File exists but is not readable (check permissions)!${plain}"
                else
                    echo -e "${red}Error: File is empty!${plain}"
                fi
            done

            # 3.4 Apply Settings via x-ui binary
            ${xui_folder}/x-ui cert -webCert "$custom_cert" -webCertKey "$custom_key" > /dev/null 2>&1

            # Set SSL_HOST for composing Panel URL
            if [[ -n "$custom_domain" ]]; then
                SSL_HOST="$custom_domain"
            else
                SSL_HOST="${server_ip}"
            fi

            echo -e "${green}✓ Custom certificate paths applied.${plain}"
            echo -e "${yellow}Note: You are responsible for renewing these files externally.${plain}"

            systemctl restart x-ui > /dev/null 2>&1 || rc-service x-ui restart > /dev/null 2>&1
            ;;
        *)
            echo -e "${red}Invalid option. Skipping SSL setup.${plain}"
            SSL_HOST="${server_ip}"
            ;;
    esac
}

config_after_install() {
    local existing_hasDefaultCredential=$(${xui_folder}/x-ui setting -show true | grep -Eo 'hasDefaultCredential: .+' | awk '{print $2}')
    local existing_webBasePath=$(${xui_folder}/x-ui setting -show true | grep -Eo 'webBasePath: .+' | awk '{print $2}' | sed 's#^/##')
    local existing_port=$(${xui_folder}/x-ui setting -show true | grep -Eo 'port: .+' | awk '{print $2}')
    # Properly detect empty cert by checking if cert: line exists and has content after it
    local existing_cert=$(${xui_folder}/x-ui setting -getCert true | grep 'cert:' | awk -F': ' '{print $2}' | tr -d '[:space:]')
    local URL_lists=(
        "https://api4.ipify.org"
        "https://ipv4.icanhazip.com"
        "https://v4.api.ipinfo.io/ip"
        "https://ipv4.myexternalip.com/raw"
        "https://4.ident.me"
        "https://check-host.net/ip"
    )
    local server_ip=""
    for ip_address in "${URL_lists[@]}"; do
        local response=$(curl -s -w "\n%{http_code}" --max-time 3 "${ip_address}" 2> /dev/null)
        local http_code=$(echo "$response" | tail -n1)
        local ip_result=$(echo "$response" | head -n-1 | tr -d '[:space:]"')
        if [[ "${http_code}" == "200" && "${ip_result}" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
            server_ip="${ip_result}"
            break
        fi
    done

    if [[ -z "$server_ip" ]]; then
        echo -e "${yellow}Could not auto-detect server IP from any provider.${plain}"
        while [[ -z "$server_ip" ]]; do
            read -rp "Please enter your server's public IPv4 address: " server_ip
            server_ip="${server_ip// /}"
            if [[ ! "$server_ip" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
                echo -e "${red}Invalid IPv4 address. Please try again.${plain}"
                server_ip=""
            fi
        done
    fi

    if [[ ${#existing_webBasePath} -lt 4 ]]; then
        if [[ "$existing_hasDefaultCredential" == "true" ]]; then
            local config_webBasePath=$(gen_random_string 18)
            local config_username=$(gen_random_string 10)
            local config_password=$(gen_random_string 10)

            read -rp "Would you like to customize the Panel Port settings? (If not, a random port will be applied) [y/n]: " config_confirm
            if [[ "${config_confirm}" == "y" || "${config_confirm}" == "Y" ]]; then
                read -rp "Please set up the panel port: " config_port
                echo -e "${yellow}Your Panel Port is: ${config_port}${plain}"
            else
                local config_port=$(shuf -i 1024-62000 -n 1)
                echo -e "${yellow}Generated random port: ${config_port}${plain}"
            fi

            ${xui_folder}/x-ui setting -username "${config_username}" -password "${config_password}" -port "${config_port}" -webBasePath "${config_webBasePath}"

            echo ""
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${green}     SSL Certificate Setup (MANDATORY)     ${plain}"
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${yellow}For security, SSL certificate is required for all panels.${plain}"
            echo -e "${yellow}Let's Encrypt now supports both domains and IP addresses!${plain}"
            echo ""

            prompt_and_setup_ssl "${config_port}" "${config_webBasePath}" "${server_ip}"

            # Display final credentials and access information
            echo ""
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${green}     Panel Installation Complete!         ${plain}"
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${green}Username:    ${config_username}${plain}"
            echo -e "${green}Password:    ${config_password}${plain}"
            echo -e "${green}Port:        ${config_port}${plain}"
            echo -e "${green}WebBasePath: ${config_webBasePath}${plain}"
            echo -e "${green}Access URL:  https://${SSL_HOST}:${config_port}/${config_webBasePath}${plain}"
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${yellow}⚠ IMPORTANT: Save these credentials securely!${plain}"
            echo -e "${yellow}⚠ SSL Certificate: Enabled and configured${plain}"
        else
            local config_webBasePath=$(gen_random_string 18)
            echo -e "${yellow}WebBasePath is missing or too short. Generating a new one...${plain}"
            ${xui_folder}/x-ui setting -webBasePath "${config_webBasePath}"
            echo -e "${green}New WebBasePath: ${config_webBasePath}${plain}"

            # If the panel is already installed but no certificate is configured, prompt for SSL now
            if [[ -z "${existing_cert}" ]]; then
                echo ""
                echo -e "${green}═══════════════════════════════════════════${plain}"
                echo -e "${green}     SSL Certificate Setup (RECOMMENDED)   ${plain}"
                echo -e "${green}═══════════════════════════════════════════${plain}"
                echo -e "${yellow}Let's Encrypt now supports both domains and IP addresses!${plain}"
                echo ""
                prompt_and_setup_ssl "${existing_port}" "${config_webBasePath}" "${server_ip}"
                echo -e "${green}Access URL:  https://${SSL_HOST}:${existing_port}/${config_webBasePath}${plain}"
            else
                # If a cert already exists, just show the access URL
                echo -e "${green}Access URL: https://${server_ip}:${existing_port}/${config_webBasePath}${plain}"
            fi
        fi
    else
        if [[ "$existing_hasDefaultCredential" == "true" ]]; then
            local config_username=$(gen_random_string 10)
            local config_password=$(gen_random_string 10)

            echo -e "${yellow}Default credentials detected. Security update required...${plain}"
            ${xui_folder}/x-ui setting -username "${config_username}" -password "${config_password}"
            echo -e "Generated new random login credentials:"
            echo -e "###############################################"
            echo -e "${green}Username: ${config_username}${plain}"
            echo -e "${green}Password: ${config_password}${plain}"
            echo -e "###############################################"
        else
            echo -e "${green}Username, Password, and WebBasePath are properly set.${plain}"
        fi

        # Existing install: if no cert configured, prompt user for SSL setup
        # Properly detect empty cert by checking if cert: line exists and has content after it
        existing_cert=$(${xui_folder}/x-ui setting -getCert true | grep 'cert:' | awk -F': ' '{print $2}' | tr -d '[:space:]')
        if [[ -z "$existing_cert" ]]; then
            echo ""
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${green}     SSL Certificate Setup (RECOMMENDED)   ${plain}"
            echo -e "${green}═══════════════════════════════════════════${plain}"
            echo -e "${yellow}Let's Encrypt now supports both domains and IP addresses!${plain}"
            echo ""
            prompt_and_setup_ssl "${existing_port}" "${existing_webBasePath}" "${server_ip}"
            echo -e "${green}Access URL:  https://${SSL_HOST}:${existing_port}/${existing_webBasePath}${plain}"
        else
            echo -e "${green}SSL certificate already configured. No action needed.${plain}"
        fi
    fi

    ${xui_folder}/x-ui migrate
}

configure_memory_optimization() {
    if [[ "${SKIP_MEM_OPT:-0}" == "1" ]]; then
        echo -e "${yellow}SKIP_MEM_OPT=1, skipping memory optimization.${plain}"
        return 0
    fi

    local mem_kb=0
    if [[ -r /proc/meminfo ]]; then
        mem_kb=$(awk '/^MemTotal:/ {print $2; exit}' /proc/meminfo 2>/dev/null || echo 0)
    fi
    if [[ -z "${mem_kb}" || "${mem_kb}" -le 0 ]]; then
        return 0
    fi
    local mem_mb=$((mem_kb / 1024))

    local target_memlimit=""
    local target_gogc=""
    local target_bufsize=""
    if [[ "${mem_mb}" -le 700 ]]; then
        target_memlimit="50MiB"
        target_gogc="25"
        target_bufsize="32"
    elif [[ "${mem_mb}" -le 1300 ]]; then
        target_memlimit="128MiB"
        target_gogc="40"
        target_bufsize="64"
    elif [[ "${mem_mb}" -le 2600 ]]; then
        target_memlimit="256MiB"
        target_gogc="60"
    else
        target_memlimit="512MiB"
    fi

    # 1. Configure Go GC / memory limit via systemd EnvironmentFile
    local env_file=""
    case "${release}" in
        ubuntu | debian | armbian)
            env_file="/etc/default/x-ui"
            ;;
        arch | manjaro | parch)
            env_file="/etc/conf.d/x-ui"
            ;;
        alpine)
            env_file=""
            ;;
        *)
            env_file="/etc/sysconfig/x-ui"
            ;;
    esac

    if [[ -n "${env_file}" ]]; then
        mkdir -p "$(dirname "${env_file}")"
        local managed_marker="# Managed by 3x-ui memory optimization"
        if [[ ! -f "${env_file}" ]] || grep -qF "${managed_marker}" "${env_file}" 2>/dev/null; then
            local tmp_env="${env_file}.tmp.$$"
            if [[ -f "${env_file}" ]]; then
                grep -vE '^(# Managed by 3x-ui memory optimization|GOMEMLIMIT=|GOGC=)' "${env_file}" > "${tmp_env}" 2>/dev/null || true
            else
                : > "${tmp_env}"
            fi
            {
                echo "${managed_marker} (${mem_mb}MiB RAM)"
                echo "GOMEMLIMIT=${target_memlimit}"
                [[ -n "${target_gogc}" ]] && echo "GOGC=${target_gogc}"
            } >> "${tmp_env}"
            mv -f "${tmp_env}" "${env_file}"
            chmod 644 "${env_file}"
            echo -e "${green}Configured Xray/x-ui memory limits in ${env_file} (GOMEMLIMIT=${target_memlimit}${target_gogc:+, GOGC=${target_gogc}})${plain}"
        else
            # Preserve existing custom EnvironmentFile; only append missing vars
            local appended=0
            if ! grep -qE '^GOMEMLIMIT=' "${env_file}" 2>/dev/null; then
                echo "GOMEMLIMIT=${target_memlimit}" >> "${env_file}"
                appended=1
            fi
            if [[ -n "${target_gogc}" ]] && ! grep -qE '^GOGC=' "${env_file}" 2>/dev/null; then
                echo "GOGC=${target_gogc}" >> "${env_file}"
                appended=1
            fi
            if [[ "${appended}" == "1" ]]; then
                echo -e "${green}Appended missing Go memory limits to ${env_file}${plain}"
            fi
        fi
    fi

    # 2. Low-memory VPS (<= 1.3GB) system tuning: THP madvise + existing DB template optimization
    if [[ "${mem_mb}" -le 1300 ]]; then
        if [[ -r /sys/kernel/mm/transparent_hugepage/enabled ]] && grep -q '\[always\]' /sys/kernel/mm/transparent_hugepage/enabled 2>/dev/null; then
            echo madvise > /sys/kernel/mm/transparent_hugepage/enabled 2>/dev/null || true
            if [[ -d /etc/tmpfiles.d ]]; then
                echo "w /sys/kernel/mm/transparent_hugepage/enabled - - - - madvise" > /etc/tmpfiles.d/99-thp-madvise.conf
            fi
            echo -e "${green}Switched Transparent HugePages from always to madvise${plain}"
        fi

        # Cap oversized socket buffers on <= 700MiB (512MB) VPSes to avoid kernel slab OOM
        if [[ "${mem_mb}" -le 700 ]] && command -v sysctl >/dev/null 2>&1; then
            local cur_rmem_max
            cur_rmem_max=$(sysctl -n net.core.rmem_max 2>/dev/null || echo 0)
            if [[ "${cur_rmem_max}" -gt 4194304 ]] && [[ -d /etc/sysctl.d ]]; then
                cat > /etc/sysctl.d/99-zzz-xui-lowmem.conf << 'EOF'
# Low-memory VPS socket buffer cap (managed by 3x-ui memory optimization)
net.core.rmem_default = 131072
net.core.wmem_default = 131072
net.core.rmem_max = 4194304
net.core.wmem_max = 4194304
net.ipv4.tcp_rmem = 4096 65536 4194304
net.ipv4.tcp_wmem = 4096 65536 4194304
EOF
                sysctl -p /etc/sysctl.d/99-zzz-xui-lowmem.conf >/dev/null 2>&1 || true
                echo -e "${green}Capped kernel TCP/UDP socket buffers to 4MiB for ${mem_mb}MiB VPS${plain}"
            fi
        fi

        # Smoothly optimize existing x-ui.db xrayTemplateConfig (bufferSize/connIdle + avoid geoip.dat for private-only rule)
        local db_path="/etc/x-ui/x-ui.db"
        if [[ -n "${target_bufsize}" && -f "${db_path}" ]] && command -v python3 >/dev/null 2>&1; then
            [[ ! -f "${db_path}.bak-memopt" ]] && cp -a "${db_path}" "${db_path}.bak-memopt" 2>/dev/null || true
            XUI_DB_PATH="${db_path}" XUI_TARGET_BUFSIZE="${target_bufsize}" python3 - << 'PYEOF' 2>/dev/null || true
import json, os, sqlite3

db_path = os.environ["XUI_DB_PATH"]
buf_size = int(os.environ["XUI_TARGET_BUFSIZE"])
PRIVATE_CIDRS = [
    "0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
    "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.168.0.0/16",
    "224.0.0.0/4", "240.0.0.0/4", "::1/128", "fc00::/7", "fe80::/10"
]

conn = sqlite3.connect(db_path)
cur = conn.cursor()
cur.execute("SELECT value FROM settings WHERE key='xrayTemplateConfig'")
row = cur.fetchone()
if row and row[0]:
    cfg = json.loads(row[0])
    changed = False
    policy = cfg.setdefault("policy", {})
    levels = policy.setdefault("levels", {})
    lvl0 = levels.setdefault("0", {})
    if "bufferSize" not in lvl0:
        lvl0.setdefault("handshake", 4)
        lvl0.setdefault("connIdle", 120)
        lvl0.setdefault("uplinkOnly", 1)
        lvl0.setdefault("downlinkOnly", 2)
        lvl0["bufferSize"] = buf_size
        changed = True

    routing = cfg.get("routing") or {}
    rules = routing.get("rules") or []
    uses_other_geo = False
    for rule in rules:
        for dom in (rule.get("domain") or []):
            if isinstance(dom, str) and (dom.startswith("geosite:") or dom.startswith("ext:")):
                uses_other_geo = True
        for ip in (rule.get("ip") or []):
            if isinstance(ip, str) and ip != "geoip:private" and (ip.startswith("geoip:") or ip.startswith("ext:")):
                uses_other_geo = True

    if not uses_other_geo:
        for rule in rules:
            ips = rule.get("ip")
            if isinstance(ips, list) and "geoip:private" in ips:
                new_ips = []
                for item in ips:
                    if item == "geoip:private":
                        for cidr in PRIVATE_CIDRS:
                            if cidr not in new_ips:
                                new_ips.append(cidr)
                    elif item not in new_ips:
                        new_ips.append(item)
                rule["ip"] = new_ips
                changed = True

    if changed:
        cur.execute("UPDATE settings SET value=? WHERE key='xrayTemplateConfig'", (json.dumps(cfg, indent=2, ensure_ascii=False),))
        conn.commit()
        print("OPTIMIZED_TEMPLATE")
conn.close()
PYEOF
        fi
    fi
}

install_x-ui() {
    cd ${xui_folder%/x-ui}/

    # Download resources
    if [ $# == 0 ]; then
        tag_version=$(fetch_latest_release_tag)
        if [[ ! -n "$tag_version" ]]; then
            echo -e "${red}Failed to fetch x-ui version, it may be due to GitHub API restrictions, please try it later${plain}"
            exit 1
        fi
        echo -e "Got x-ui latest version: ${tag_version}, beginning the installation..."
        if ! download_file_retry "${xui_folder}-linux-$(arch).tar.gz" "https://github.com/scssw/3xs/releases/download/${tag_version}/x-ui-linux-$(arch).tar.gz"; then
            echo -e "${red}Downloading x-ui failed, please be sure that your server can access GitHub ${plain}"
            exit 1
        fi
    else
        tag_version=$1
        tag_version_numeric=${tag_version#v}
        min_version="2.3.5"

        if [[ "$(printf '%s\n' "$min_version" "$tag_version_numeric" | sort -V | head -n1)" != "$min_version" ]]; then
            echo -e "${red}Please use a newer version (at least v2.3.5). Exiting installation.${plain}"
            exit 1
        fi

        url="https://github.com/scssw/3xs/releases/download/${tag_version}/x-ui-linux-$(arch).tar.gz"
        echo -e "Beginning to install x-ui $1"
        if ! download_file_retry "${xui_folder}-linux-$(arch).tar.gz" "${url}"; then
            echo -e "${red}Download x-ui $1 failed, please check if the version exists ${plain}"
            exit 1
        fi
    fi
    download_repo_file "x-ui.sh" "/usr/bin/x-ui-temp" || true

    # Stop x-ui service and remove old resources
    if [[ -e ${xui_folder}/ ]]; then
        if [[ $release == "alpine" ]]; then
            rc-service x-ui stop
        else
            systemctl stop x-ui
        fi
        rm ${xui_folder}/ -rf
    fi

    # Extract resources and set permissions
    tar zxvf x-ui-linux-$(arch).tar.gz
    rm x-ui-linux-$(arch).tar.gz -f

    cd x-ui
    chmod +x x-ui
    chmod +x x-ui.sh
    [[ -f tsubasa.sh ]] && chmod +x tsubasa.sh

    # Check the system's architecture and rename the file accordingly
    if [[ $(arch) == "armv5" || $(arch) == "armv6" || $(arch) == "armv7" ]]; then
        mv bin/xray-linux-$(arch) bin/xray-linux-arm
        chmod +x bin/xray-linux-arm
    fi
    install_default_xray
    install_default_tsubasa "${tag_version}"
    if [[ $(arch) == "armv5" || $(arch) == "armv6" || $(arch) == "armv7" ]]; then
        chmod +x x-ui bin/xray-linux-arm
    else
        chmod +x x-ui bin/xray-linux-$(arch)
    fi

    # Update x-ui cli and set permission (fallback to bundled x-ui.sh if raw/CDN download failed)
    if [[ -s /usr/bin/x-ui-temp ]] && ! head -n2 /usr/bin/x-ui-temp | grep -qiE '^<\?xml|<html'; then
        mv -f /usr/bin/x-ui-temp /usr/bin/x-ui
    elif [[ -f x-ui.sh ]]; then
        cp -f x-ui.sh /usr/bin/x-ui
        rm -f /usr/bin/x-ui-temp
    else
        echo -e "${red}Failed to install /usr/bin/x-ui${plain}"
        exit 1
    fi
    chmod +x /usr/bin/x-ui
    mkdir -p /var/log/x-ui
    config_after_install

    # Etckeeper compatibility
    if [ -d "/etc/.git" ]; then
        if [ -f "/etc/.gitignore" ]; then
            if ! grep -q "x-ui/x-ui.db" "/etc/.gitignore"; then
                echo "" >> "/etc/.gitignore"
                echo "x-ui/x-ui.db" >> "/etc/.gitignore"
                echo -e "${green}Added x-ui.db to /etc/.gitignore for etckeeper${plain}"
            fi
        else
            echo "x-ui/x-ui.db" > "/etc/.gitignore"
            echo -e "${green}Created /etc/.gitignore and added x-ui.db for etckeeper${plain}"
        fi
    fi

    if [[ $release == "alpine" ]]; then
        configure_memory_optimization
        if ! download_repo_file "x-ui.rc" "/etc/init.d/x-ui"; then
            echo -e "${red}Failed to download x-ui.rc${plain}"
            exit 1
        fi
        chmod +x /etc/init.d/x-ui
        rc-update add x-ui
        rc-service x-ui start
    else
        # Install systemd service file
        service_installed=false

        if [ -f "x-ui.service" ]; then
            echo -e "${green}Found x-ui.service in extracted files, installing...${plain}"
            cp -f x-ui.service ${xui_service}/ > /dev/null 2>&1
            if [[ $? -eq 0 ]]; then
                service_installed=true
            fi
        fi

        if [ "$service_installed" = false ]; then
            case "${release}" in
                ubuntu | debian | armbian)
                    if [ -f "x-ui.service.debian" ]; then
                        echo -e "${green}Found x-ui.service.debian in extracted files, installing...${plain}"
                        cp -f x-ui.service.debian ${xui_service}/x-ui.service > /dev/null 2>&1
                        if [[ $? -eq 0 ]]; then
                            service_installed=true
                        fi
                    fi
                    ;;
                arch | manjaro | parch)
                    if [ -f "x-ui.service.arch" ]; then
                        echo -e "${green}Found x-ui.service.arch in extracted files, installing...${plain}"
                        cp -f x-ui.service.arch ${xui_service}/x-ui.service > /dev/null 2>&1
                        if [[ $? -eq 0 ]]; then
                            service_installed=true
                        fi
                    fi
                    ;;
                *)
                    if [ -f "x-ui.service.rhel" ]; then
                        echo -e "${green}Found x-ui.service.rhel in extracted files, installing...${plain}"
                        cp -f x-ui.service.rhel ${xui_service}/x-ui.service > /dev/null 2>&1
                        if [[ $? -eq 0 ]]; then
                            service_installed=true
                        fi
                    fi
                    ;;
            esac
        fi

        # If service file not found in tar.gz, download from GitHub/jsDelivr
        if [ "$service_installed" = false ]; then
            echo -e "${yellow}Service files not found in tar.gz, downloading from GitHub...${plain}"
            case "${release}" in
                ubuntu | debian | armbian)
                    download_repo_file "x-ui.service.debian" "${xui_service}/x-ui.service"
                    ;;
                arch | manjaro | parch)
                    download_repo_file "x-ui.service.arch" "${xui_service}/x-ui.service"
                    ;;
                *)
                    download_repo_file "x-ui.service.rhel" "${xui_service}/x-ui.service"
                    ;;
            esac

            if [[ $? -ne 0 ]]; then
                echo -e "${red}Failed to install x-ui.service from GitHub${plain}"
                exit 1
            fi
            service_installed=true
        fi

        if [ "$service_installed" = true ]; then
            configure_memory_optimization
            echo -e "${green}Setting up systemd unit...${plain}"
            chown root:root ${xui_service}/x-ui.service > /dev/null 2>&1
            chmod 644 ${xui_service}/x-ui.service > /dev/null 2>&1
            systemctl daemon-reload
            systemctl enable x-ui
            systemctl start x-ui
        else
            echo -e "${red}Failed to install x-ui.service file${plain}"
            exit 1
        fi
    fi
    
    echo -e "${green}x-ui ${tag_version}${plain} installation finished, it is running now..."
    echo -e ""
    echo -e "┌───────────────────────────────────────────────────────┐
│  ${blue}x-ui 控制菜单用法（子命令）:${plain}                   │
│                                                       │
│  ${blue}x-ui${plain}              - 管理脚本                         │
│  ${blue}x-ui start${plain}        - 启动                             │
│  ${blue}x-ui stop${plain}         - 停止                             │
│  ${blue}x-ui restart${plain}      - 重启                             │
│  ${blue}x-ui status${plain}       - 当前状态                         │
│  ${blue}x-ui settings${plain}     - 当前设置                         │
│  ${blue}x-ui enable${plain}       - 开机启动时启用自启动             │
│  ${blue}x-ui disable${plain}      - 开机启动时禁用自启动             │
│  ${blue}x-ui log${plain}          - 查看日志                         │
│  ${blue}x-ui banlog${plain}       - 查看 Fail2ban 封禁日志           │
│  ${blue}x-ui update${plain}       - 更新                             │
│  ${blue}x-ui legacy${plain}       - 旧版本                           │
│  ${blue}x-ui install${plain}      - 安装                             │
│  ${blue}x-ui uninstall${plain}    - 卸载                             │
└───────────────────────────────────────────────────────┘"
}

echo -e "${green}Running...${plain}"
install_base
install_x-ui $1
