package service

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mhsanaei/3x-ui/v2/config"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
	"github.com/mhsanaei/3x-ui/v2/logger"
	"github.com/mhsanaei/3x-ui/v2/xray"

	"go.uber.org/atomic"
)

const (
	tsubasaMaxClients         = 64
	defaultTsubasaReleaseRepo = "scssw/3xs"
	upstreamTsubasaRepo       = "AFK-in-RL/tsubasa"
)

// TsubasaStatus describes installation and runtime status of the Tsubasa service.
type TsubasaStatus struct {
	Installed       bool   `json:"installed"`
	BinaryPath      string `json:"binaryPath"`
	Version         string `json:"version"`
	RunningInbounds int    `json:"runningInbounds"`
	Installing      bool   `json:"installing"`
	LastError       string `json:"lastError"`
}

// TsubasaClient holds the client fields needed by Tsubasa config generation,
// intentionally omitting loosely-typed UI fields such as tgId (which frontends may send as "").
type TsubasaClient struct {
	Email      string `json:"email"`
	Password   string `json:"password"`
	TunnelIP   string `json:"tunnelIp,omitempty"`
	Enable     bool   `json:"enable"`
	TotalGB    int64  `json:"totalGB"`
	ExpiryTime int64  `json:"expiryTime"`
	SubID      string `json:"subId"`
}

// TsubasaInboundSettings is the JSON settings schema stored inside Inbound.Settings for protocol="tsubasa".
type TsubasaInboundSettings struct {
	Clients    []TsubasaClient `json:"clients"`
	TunAddr    string          `json:"tunAddr"`
	TunName    string          `json:"tunName"`
	TunMTU     int             `json:"tunMtu"`
	Gateway    *bool           `json:"gateway"`
	Streams    *bool           `json:"streams"`
	FEC        *bool           `json:"fec"`
	Obfs       *bool           `json:"obfs"`
	ObfsPrefix string          `json:"obfsPrefix"`
	Look       string          `json:"look"`
	LookSite   string          `json:"lookSite"`
	Transport  string          `json:"transport"`
	PortRange   string          `json:"portRange"`
	MaxRate     string          `json:"maxRate"`
	ConnWindow  string          `json:"connWindow,omitempty"`
	TCPFallback *bool           `json:"tcpFallback"`
	TCPListen   string          `json:"tcpListen"`
	TCPCert     string          `json:"tcpCert"`
	TCPKey      string          `json:"tcpKey"`
	Idle        string          `json:"idle"`
}

type tsubasaPeerTraffic struct {
	Name     string `json:"name"`
	Up       uint64 `json:"up"`
	Down     uint64 `json:"down"`
	LastSeen int64  `json:"last_seen"`
	Online   bool   `json:"online"`
}

type tsubasaTrafficSnapshot struct {
	TotalUp   uint64               `json:"total_up"`
	TotalDown uint64               `json:"total_down"`
	Peers     []tsubasaPeerTraffic `json:"peers"`
}

type tsubasaInstance struct {
	inboundId int
	tag       string
	portSpec  string
	exitHash  string
	peersHash string
	sockPath  string
	cmd       *exec.Cmd
	done      chan struct{}
	running   atomic.Bool
}

var (
	tsubasaMgrMu      sync.Mutex
	tsubasaInstances  = map[int]*tsubasaInstance{}
	tsubasaInstallMu  sync.Mutex
	tsubasaInstalling atomic.Bool
	tsubasaLastErrMu  sync.RWMutex
	tsubasaLastErr    string
	tsubasaOnlineMu   sync.RWMutex
	tsubasaOnlineList []string
)

// TsubasaService manages the external tsubasa-tun binary, one-click installation,
// per-inbound process lifecycle, and per-client traffic accounting.
type TsubasaService struct{}

func setTsubasaLastError(err error) {
	tsubasaLastErrMu.Lock()
	if err == nil {
		tsubasaLastErr = ""
	} else {
		tsubasaLastErr = err.Error()
	}
	tsubasaLastErrMu.Unlock()
}

func getTsubasaLastError() string {
	tsubasaLastErrMu.RLock()
	defer tsubasaLastErrMu.RUnlock()
	return tsubasaLastErr
}

// FindTsubasaBinary returns the path to an executable tsubasa-tun binary, or "" if not installed.
func FindTsubasaBinary() string {
	candidates := make([]string, 0, 5)
	if envBin := strings.TrimSpace(os.Getenv("TSUBASA_BIN")); envBin != "" {
		candidates = append(candidates, envBin)
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	if runtime.GOOS != "windows" {
		candidates = append(candidates, "/usr/local/bin/tsubasa-tun")
	}
	candidates = append(candidates, filepath.Join(config.GetBinFolderPath(), "tsubasa-tun"+ext))
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "bin", "tsubasa-tun"+ext))
	}
	for _, p := range candidates {
		if isExecutableFile(p) {
			return p
		}
	}
	if p, err := exec.LookPath("tsubasa-tun" + ext); err == nil && isExecutableFile(p) {
		return p
	}
	return ""
}

func isExecutableFile(p string) bool {
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	if err != nil || st.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return st.Mode()&0o111 != 0
}

// IsInstalled reports whether tsubasa-tun is installed and executable.
func (s *TsubasaService) IsInstalled() bool {
	return FindTsubasaBinary() != ""
}

// GetStatus returns current installation status, binary version, and running inbound count.
func (s *TsubasaService) GetStatus() TsubasaStatus {
	bin := FindTsubasaBinary()
	st := TsubasaStatus{
		Installed:  bin != "",
		BinaryPath: bin,
		Installing: tsubasaInstalling.Load(),
		LastError:  getTsubasaLastError(),
	}
	if bin != "" {
		st.Version = probeTsubasaVersion(bin)
	}
	tsubasaMgrMu.Lock()
	for _, inst := range tsubasaInstances {
		if inst.running.Load() {
			st.RunningInbounds++
		}
	}
	tsubasaMgrMu.Unlock()
	return st
}

func probeTsubasaVersion(bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-version").CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	line := strings.TrimSpace(string(out))
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = strings.TrimSpace(line[:idx])
	}
	return line
}

func tsubasaInstallTargetDir() string {
	if envDir := strings.TrimSpace(os.Getenv("TSUBASA_BIN_DIR")); envDir != "" {
		return envDir
	}
	if runtime.GOOS != "windows" {
		if err := os.MkdirAll("/usr/local/bin", 0o755); err == nil {
			probe := "/usr/local/bin/.tsubasa-write-test"
			if f, err := os.Create(probe); err == nil {
				_ = f.Close()
				_ = os.Remove(probe)
				return "/usr/local/bin"
			}
		}
	}
	return config.GetBinFolderPath()
}

func tsubasaConfigDir() string {
	if envDir := strings.TrimSpace(os.Getenv("TSUBASA_CONF_DIR")); envDir != "" {
		return envDir
	}
	if runtime.GOOS != "windows" {
		dir := "/etc/tsubasa/xui"
		if err := os.MkdirAll(dir, 0o700); err == nil {
			return dir
		}
	}
	return filepath.Join(config.GetDBFolderPath(), "tsubasa")
}

func tsubasaRunDir() string {
	if envDir := strings.TrimSpace(os.Getenv("TSUBASA_RUN_DIR")); envDir != "" {
		return envDir
	}
	if runtime.GOOS != "windows" {
		dir := "/run/tsubasa-xui"
		if err := os.MkdirAll(dir, 0o700); err == nil {
			return dir
		}
	}
	return filepath.Join(os.TempDir(), "tsubasa-xui")
}

// Install downloads (or builds from local source as fallback) and installs tsubasa-tun.
func (s *TsubasaService) Install() (TsubasaStatus, error) {
	tsubasaInstallMu.Lock()
	defer tsubasaInstallMu.Unlock()

	tsubasaInstalling.Store(true)
	defer tsubasaInstalling.Store(false)

	targetDir := tsubasaInstallTargetDir()
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		setTsubasaLastError(err)
		return s.GetStatus(), fmt.Errorf("create install dir %s: %w", targetDir, err)
	}

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	arch := runtime.GOARCH
	if arch != "amd64" && arch != "arm64" {
		err := fmt.Errorf("unsupported CPU architecture for Tsubasa: %s (only amd64/arm64)", arch)
		setTsubasaLastError(err)
		return s.GetStatus(), err
	}

	var installErrs []string
	installed := false

	// 1. Try prebuilt release tarballs (custom URL or scssw/3xs release)
	if runtime.GOOS == "linux" {
		repo := strings.TrimSpace(os.Getenv("TSUBASA_RELEASE_REPO"))
		if repo == "" {
			repo = defaultTsubasaReleaseRepo
		}
		urls := make([]string, 0, 2)
		if custom := strings.TrimSpace(os.Getenv("TSUBASA_DOWNLOAD_URL")); custom != "" {
			urls = append(urls, custom)
		}
		urls = append(urls, fmt.Sprintf("https://github.com/%s/releases/latest/download/tsubasa-linux-%s.tar.gz", repo, arch))
		for _, u := range urls {
			logger.Infof("Tsubasa install: trying %s", u)
			if err := downloadAndExtractTsubasaTarGz(u, targetDir); err == nil {
				installed = true
				break
			} else {
				installErrs = append(installErrs, fmt.Sprintf("%s: %v", u, err))
			}
		}
	}

	// 2. Try building from local ./tsubasa source tree if Go toolchain is present
	if !installed {
		if err := buildTsubasaFromLocalSource(targetDir, ext); err == nil {
			installed = true
		} else {
			installErrs = append(installErrs, fmt.Sprintf("local source build: %v", err))
		}
	}

	// 3. Fallback to upstream AFK-in-RL/tsubasa release on Linux
	if !installed && runtime.GOOS == "linux" {
		if u, err := resolveUpstreamTsubasaAssetURL(arch); err == nil && u != "" {
			logger.Infof("Tsubasa install: falling back to upstream %s", u)
			if err := downloadAndExtractTsubasaTarGz(u, targetDir); err == nil {
				installed = true
			} else {
				installErrs = append(installErrs, fmt.Sprintf("upstream %s: %v", u, err))
			}
		} else if err != nil {
			installErrs = append(installErrs, fmt.Sprintf("upstream lookup: %v", err))
		}
	}

	if !installed {
		err := fmt.Errorf("Tsubasa 自动安装失败 (%s)", strings.Join(installErrs, "; "))
		setTsubasaLastError(err)
		return s.GetStatus(), err
	}

	if runtime.GOOS == "linux" {
		_ = exec.Command("modprobe", "tun").Run()
		_ = os.MkdirAll(tsubasaConfigDir(), 0o700)
		_ = os.MkdirAll(tsubasaRunDir(), 0o700)
	}

	bin := FindTsubasaBinary()
	if bin == "" {
		err := errors.New("Tsubasa 安装后未找到可执行文件 tsubasa-tun")
		setTsubasaLastError(err)
		return s.GetStatus(), err
	}

	setTsubasaLastError(nil)
	logger.Infof("Tsubasa installed successfully at %s (%s)", bin, probeTsubasaVersion(bin))
	_ = s.SyncAll()
	return s.GetStatus(), nil
}

func downloadAndExtractTsubasaTarGz(url string, targetDir string) error {
	client := &http.Client{Timeout: 120 * time.Second}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "3x-ui-tsubasa-installer")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return err
	}
	defer gz.Close()

	wantBins := map[string]bool{
		"tsubasa-tun":    true,
		"tsubasa-server": true,
		"tsubasa-client": true,
		"tsubasa-middle": true,
	}
	extractedTun := false
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := filepath.Base(hdr.Name)
		if !wantBins[base] {
			continue
		}
		dst := filepath.Join(targetDir, base)
		tmp := dst + ".tmp"
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, io.LimitReader(tr, 128<<20)); err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return err
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if err := os.Chmod(tmp, 0o755); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			return err
		}
		if base == "tsubasa-tun" {
			extractedTun = true
		}
	}
	if !extractedTun {
		return errors.New("tarball did not contain tsubasa-tun")
	}
	return nil
}

func buildTsubasaFromLocalSource(targetDir, ext string) error {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return errors.New("go toolchain not found")
	}
	candidates := []string{"tsubasa"}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "tsubasa"))
	}
	candidates = append(candidates, "/usr/local/x-ui/tsubasa")

	srcDir := ""
	for _, c := range candidates {
		if _, err := os.Stat(filepath.Join(c, "go.mod")); err == nil {
			if _, err := os.Stat(filepath.Join(c, "cmd", "tsubasa-tun", "main.go")); err == nil {
				srcDir = c
				break
			}
		}
	}
	if srcDir == "" {
		return errors.New("local tsubasa source directory not found")
	}

	outBin := filepath.Join(targetDir, "tsubasa-tun"+ext)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, goBin, "build", "-trimpath", "-ldflags", "-s -w -X github.com/AFK-in-RL/tsubasa/version.Version=310.34", "-o", outBin, "./cmd/tsubasa-tun")
	cmd.Dir = srcDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(outBin, 0o755)
	}
	return nil
}

func resolveUpstreamTsubasaAssetURL(arch string) (string, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("https://api.github.com/repos/%s/releases/latest", upstreamTsubasaRepo), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "3x-ui-tsubasa-installer")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Assets []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	suffix := fmt.Sprintf("linux-%s.tar.gz", arch)
	for _, a := range payload.Assets {
		if strings.HasSuffix(a.Name, suffix) {
			return a.BrowserDownloadURL, nil
		}
	}
	return "", fmt.Errorf("no %s asset found in upstream release", suffix)
}

func boolDefault(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}

// ParseTsubasaSettings decodes TsubasaInboundSettings with sensible defaults.
func ParseTsubasaSettings(raw string, inboundId int) (TsubasaInboundSettings, error) {
	var cfg TsubasaInboundSettings
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, err
		}
	}
	if strings.TrimSpace(cfg.TunAddr) == "" {
		octet := 0
		if inboundId > 0 {
			octet = (inboundId - 1) % 240
		}
		cfg.TunAddr = fmt.Sprintf("10.9.%d.1/24", octet)
	}
	if strings.TrimSpace(cfg.TunName) == "" {
		idx := 0
		if inboundId > 0 {
			idx = inboundId
		}
		cfg.TunName = fmt.Sprintf("tsub%d", idx)
	}
	if cfg.TunMTU <= 0 {
		cfg.TunMTU = 1380
	}
	if strings.TrimSpace(cfg.Transport) == "" {
		cfg.Transport = "udp"
	}
	if strings.TrimSpace(cfg.ObfsPrefix) == "" {
		cfg.ObfsPrefix = "none"
	}
	if strings.TrimSpace(cfg.Idle) == "" {
		cfg.Idle = "2m"
	}
	return cfg, nil
}

// NormalizeTsubasaInboundSettings validates Tsubasa clients (unique non-empty passwords, max 64 clients)
// and auto-assigns unique tunnelIp addresses inside tunAddr subnet for any client without one.
func NormalizeTsubasaInboundSettings(inbound *model.Inbound) error {
	if inbound == nil || inbound.Protocol != model.Tsubasa {
		return nil
	}
	var rawMap map[string]any
	if err := json.Unmarshal([]byte(inbound.Settings), &rawMap); err != nil {
		return fmt.Errorf("invalid tsubasa settings JSON: %w", err)
	}
	if rawMap == nil {
		rawMap = map[string]any{}
	}

	cfg, err := ParseTsubasaSettings(inbound.Settings, inbound.Id)
	if err != nil {
		return err
	}
	// If this inbound already has a DB id, ensure tunName/tunAddr do not collide with other Tsubasa inbounds.
	if inbound.Id > 0 {
		origTunName, _ := rawMap["tunName"].(string)
		origTunAddr, _ := rawMap["tunAddr"].(string)
		cfg.TunName, cfg.TunAddr = ensureUniqueTsubasaTun(inbound.Id, strings.TrimSpace(origTunName), strings.TrimSpace(origTunAddr), cfg.TunName, cfg.TunAddr)
	}
	pfx, err := netip.ParsePrefix(cfg.TunAddr)
	if err != nil {
		return fmt.Errorf("invalid tsubasa tunAddr %q: %w", cfg.TunAddr, err)
	}
	serverAddr := pfx.Addr()
	if !serverAddr.Is4() {
		return fmt.Errorf("tsubasa tunAddr must be IPv4 CIDR (e.g. 10.9.0.1/24), got %q", cfg.TunAddr)
	}

	rawClients, _ := rawMap["clients"].([]any)
	if len(rawClients) > tsubasaMaxClients {
		return fmt.Errorf("tsubasa supports at most %d clients per inbound", tsubasaMaxClients)
	}

	usedIPs := map[netip.Addr]bool{serverAddr: true}
	seenPw := map[string]bool{}
	for i, item := range rawClients {
		cm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		pw, _ := cm["password"].(string)
		pw = strings.TrimSpace(pw)
		if pw == "" {
			return fmt.Errorf("tsubasa client #%d password cannot be empty", i+1)
		}
		if seenPw[pw] {
			return fmt.Errorf("duplicate tsubasa client password detected")
		}
		seenPw[pw] = true
		cm["password"] = pw

		// Coerce string tgId (e.g. "" from frontend modal) to int64 so strict Go unmarshalers never fail.
		if rawTg, exists := cm["tgId"]; exists {
			switch v := rawTg.(type) {
			case string:
				trimmed := strings.TrimSpace(v)
				if trimmed == "" {
					cm["tgId"] = int64(0)
				} else if parsed, perr := strconv.ParseInt(trimmed, 10, 64); perr == nil {
					cm["tgId"] = parsed
				} else {
					cm["tgId"] = int64(0)
				}
			case nil:
				cm["tgId"] = int64(0)
			}
		}

		ipStr, _ := cm["tunnelIp"].(string)
		ipStr = strings.TrimSpace(ipStr)
		if ipStr != "" {
			addr, perr := parseClientIP(ipStr)
			if perr != nil {
				return fmt.Errorf("invalid tsubasa client tunnelIp %q: %w", ipStr, perr)
			}
			if !pfx.Contains(addr) {
				// tunAddr subnet changed (e.g. ensureUniqueTsubasaTun reassigned 10.9.0.1/24 -> 10.9.1.1/24);
				// clear stale out-of-subnet tunnelIp so the auto-assign pass assigns a valid IP inside pfx.
				cm["tunnelIp"] = ""
			} else {
				if usedIPs[addr] {
					return fmt.Errorf("duplicate tsubasa client tunnelIp %q", addr.String())
				}
				usedIPs[addr] = true
				cm["tunnelIp"] = addr.String()
			}
		}
	}

	// Auto-assign tunnelIp for any client with empty tunnelIp
	base4 := pfx.Masked().Addr().As4()
	nextHost := 2
	for _, item := range rawClients {
		cm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ipStr, _ := cm["tunnelIp"].(string)
		if strings.TrimSpace(ipStr) != "" {
			continue
		}
		var chosen netip.Addr
		for nextHost < 255 {
			cand := netip.AddrFrom4([4]byte{base4[0], base4[1], base4[2], byte(nextHost)})
			nextHost++
			if pfx.Contains(cand) && !usedIPs[cand] {
				chosen = cand
				usedIPs[cand] = true
				break
			}
		}
		if !chosen.IsValid() {
			return errors.New("no available IP addresses left in tsubasa tunAddr subnet")
		}
		cm["tunnelIp"] = chosen.String()
	}

	rawMap["tunAddr"] = cfg.TunAddr
	if inbound.Id > 0 {
		rawMap["tunName"] = cfg.TunName
	}
	rawMap["tunMtu"] = cfg.TunMTU
	rawMap["transport"] = cfg.Transport
	rawMap["obfsPrefix"] = cfg.ObfsPrefix
	rawMap["idle"] = cfg.Idle
	rawMap["clients"] = rawClients

	bs, err := json.MarshalIndent(rawMap, "", "  ")
	if err != nil {
		return err
	}
	inbound.Settings = string(bs)
	return nil
}

func ensureUniqueTsubasaTun(inboundId int, rawTunName, rawTunAddr, curTunName, curTunAddr string) (string, string) {
	db := database.GetDB()
	if db == nil {
		return curTunName, curTunAddr
	}
	var others []model.Inbound
	if err := db.Model(&model.Inbound{}).Select("id, settings").Where("protocol = ? AND id != ?", model.Tsubasa, inboundId).Find(&others).Error; err != nil {
		return curTunName, curTunAddr
	}
	usedNames := map[string]bool{}
	usedSubnets := map[string]bool{}
	for _, o := range others {
		ocfg, err := ParseTsubasaSettings(o.Settings, o.Id)
		if err != nil {
			continue
		}
		if ocfg.TunName != "" {
			usedNames[ocfg.TunName] = true
		}
		if p, perr := netip.ParsePrefix(ocfg.TunAddr); perr == nil {
			usedSubnets[p.Masked().String()] = true
		}
	}

	tunName := curTunName
	if rawTunName == "" || usedNames[tunName] {
		cand := fmt.Sprintf("tsub%d", inboundId)
		if !usedNames[cand] {
			tunName = cand
		} else {
			for i := 0; i < 256; i++ {
				c := fmt.Sprintf("tsub%d", i)
				if !usedNames[c] {
					tunName = c
					break
				}
			}
		}
	}

	tunAddr := curTunAddr
	curPfx, perr := netip.ParsePrefix(tunAddr)
	if perr != nil || usedSubnets[curPfx.Masked().String()] {
		if rawTunAddr == "" || rawTunAddr == "10.9.0.1/24" || usedSubnets[curPfx.Masked().String()] {
			for octet := 0; octet < 240; octet++ {
				cand := fmt.Sprintf("10.9.%d.1/24", octet)
				if cp, cerr := netip.ParsePrefix(cand); cerr == nil && !usedSubnets[cp.Masked().String()] {
					tunAddr = cand
					break
				}
			}
		}
	}
	return tunName, tunAddr
}

func parseClientIP(s string) (netip.Addr, error) {
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	return netip.ParseAddr(strings.TrimSpace(s))
}

// buildTsubasaTOMLs renders the server exit.toml and peers.toml contents for an inbound.
func buildTsubasaTOMLs(inbound *model.Inbound, peersPath string) (exitToml string, peersToml string, activeCount int, err error) {
	cfg, err := ParseTsubasaSettings(inbound.Settings, inbound.Id)
	if err != nil {
		return "", "", 0, err
	}

	nowMs := time.Now().Unix() * 1000
	if inbound.ExpiryTime > 0 && inbound.ExpiryTime <= nowMs {
		return "", "", 0, nil
	}
	if inbound.Total > 0 && inbound.Up+inbound.Down >= inbound.Total {
		return "", "", 0, nil
	}

	statByEmail := make(map[string]xray.ClientTraffic, len(inbound.ClientStats))
	for _, st := range inbound.ClientStats {
		statByEmail[st.Email] = st
	}

	pfx, err := netip.ParsePrefix(cfg.TunAddr)
	if err != nil {
		return "", "", 0, fmt.Errorf("invalid tunAddr %q: %w", cfg.TunAddr, err)
	}
	usedIPs := map[netip.Addr]bool{pfx.Addr(): true}
	base4 := pfx.Masked().Addr().As4()
	nextHost := 2

	var pb strings.Builder
	pb.WriteString("# Auto-generated by 3x-ui. Do not edit manually.\n")
	for _, c := range cfg.Clients {
		if !c.Enable || strings.TrimSpace(c.Password) == "" {
			continue
		}
		if c.ExpiryTime > 0 && c.ExpiryTime <= nowMs {
			continue
		}
		if st, ok := statByEmail[c.Email]; ok {
			if !st.Enable {
				continue
			}
			if st.Total > 0 && st.Up+st.Down >= st.Total {
				continue
			}
			if st.ExpiryTime > 0 && st.ExpiryTime <= nowMs {
				continue
			}
		}

		var ip netip.Addr
		if strings.TrimSpace(c.TunnelIP) != "" {
			if parsed, perr := parseClientIP(c.TunnelIP); perr == nil && pfx.Contains(parsed) && !usedIPs[parsed] {
				ip = parsed
				usedIPs[ip] = true
			}
		}
		if !ip.IsValid() {
			for nextHost < 255 {
				cand := netip.AddrFrom4([4]byte{base4[0], base4[1], base4[2], byte(nextHost)})
				nextHost++
				if pfx.Contains(cand) && !usedIPs[cand] {
					ip = cand
					usedIPs[ip] = true
					break
				}
			}
		}
		if !ip.IsValid() {
			continue
		}

		email := strings.TrimSpace(c.Email)
		if email == "" {
			email = fmt.Sprintf("peer_%d", activeCount)
		}
		pb.WriteString(fmt.Sprintf("\n[p%d]\n", activeCount))
		pb.WriteString(fmt.Sprintf("email = %s\n", strconv.Quote(email)))
		pb.WriteString(fmt.Sprintf("password = %s\n", strconv.Quote(c.Password)))
		pb.WriteString(fmt.Sprintf("ips = [%s]\n", strconv.Quote(ip.String())))
		activeCount++
	}
	if activeCount == 0 {
		return "", "", 0, nil
	}

	listenHost := strings.TrimSpace(inbound.Listen)
	if listenHost == "0.0.0.0" || listenHost == "::" || listenHost == "::0" {
		listenHost = ""
	}
	listenSpec := fmt.Sprintf("%s:%d", listenHost, inbound.Port)
	if pr := strings.TrimSpace(cfg.PortRange); pr != "" {
		if strings.Contains(pr, ":") {
			listenSpec = pr
		} else {
			listenSpec = fmt.Sprintf("%s:%s", listenHost, pr)
		}
	}

	gateway := boolDefault(cfg.Gateway, true)
	streams := boolDefault(cfg.Streams, true)
	fec := boolDefault(cfg.FEC, true)
	obfs := boolDefault(cfg.Obfs, true)
	look := strings.TrimSpace(cfg.Look)
	serverTransport := strings.TrimSpace(cfg.Transport)
	if serverTransport == "" {
		serverTransport = "udp"
	}
	// "tcp" UI mode runs dual-stack UDP + TCP Chrome TLS on the server while emitting direct TCP Chrome TLS client links.
	pureTCPMode := serverTransport == "tcp"
	if pureTCPMode {
		serverTransport = "udp"
		if look == "" {
			look = "quic"
		}
	}
	if look != "" {
		// Tsubasa forbids combining look and obfs.
		obfs = false
	}

	var eb strings.Builder
	eb.WriteString("# Auto-generated by 3x-ui. Do not edit manually.\n")
	eb.WriteString("mode = \"server\"\n")
	eb.WriteString(fmt.Sprintf("listen = %s\n", strconv.Quote(listenSpec)))
	eb.WriteString(fmt.Sprintf("tun = %s\n", strconv.Quote(cfg.TunName)))
	eb.WriteString(fmt.Sprintf("tun-addr = %s\n", strconv.Quote(cfg.TunAddr)))
	eb.WriteString(fmt.Sprintf("tun-mtu = %d\n", cfg.TunMTU))
	eb.WriteString(fmt.Sprintf("gateway = %t\n", gateway))
	eb.WriteString(fmt.Sprintf("streams = %t\n", streams))
	eb.WriteString(fmt.Sprintf("fec = %t\n", fec))
	eb.WriteString(fmt.Sprintf("obfs = %t\n", obfs))
	if obfs && strings.TrimSpace(cfg.ObfsPrefix) != "" {
		eb.WriteString(fmt.Sprintf("obfs-prefix = %s\n", strconv.Quote(cfg.ObfsPrefix)))
	}
	if look != "" {
		eb.WriteString(fmt.Sprintf("look = %s\n", strconv.Quote(look)))
		ls := strings.TrimSpace(cfg.LookSite)
		if ls == "" {
			ls = "www.cloudflare.com:443"
		}
		eb.WriteString(fmt.Sprintf("look-site = %s\n", strconv.Quote(ls)))
	}
	eb.WriteString(fmt.Sprintf("transport = %s\n", strconv.Quote(serverTransport)))
	if mr := strings.TrimSpace(cfg.MaxRate); mr != "" {
		eb.WriteString(fmt.Sprintf("max-rate = %s\n", strconv.Quote(mr)))
	}
	cw := strings.TrimSpace(cfg.ConnWindow)
	if cw == "" {
		if totalMem := readHostTotalMemBytes(); totalMem > 0 && totalMem <= 1300*1024*1024 {
			cw = "8M"
		}
	}
	if cw != "" {
		eb.WriteString(fmt.Sprintf("conn-window = %s\n", strconv.Quote(cw)))
	}
	// Real TCP/TLS dual-listen fallback is supported only with serverTransport = "udp".
	if serverTransport == "udp" {
		tl := strings.TrimSpace(cfg.TCPListen)
		if tl == "" && (pureTCPMode || boolDefault(cfg.TCPFallback, true)) {
			tl = fmt.Sprintf("%s:%d", listenHost, inbound.Port)
		}
		if tl != "" {
			eb.WriteString(fmt.Sprintf("tcp-listen = %s\n", strconv.Quote(tl)))
			// Under a look (e.g. "quic"), the TCP listener automatically performs a Chrome TLS mimic handshake
			// and forbids -tcp-cert/-tcp-key. Only attach PEM certs when look is empty.
			if look == "" {
				certPath := strings.TrimSpace(cfg.TCPCert)
				keyPath := strings.TrimSpace(cfg.TCPKey)
				if certPath != "" && keyPath != "" {
					eb.WriteString(fmt.Sprintf("tcp-cert = %s\n", strconv.Quote(certPath)))
					eb.WriteString(fmt.Sprintf("tcp-key = %s\n", strconv.Quote(keyPath)))
				}
			}
		}
	}
	eb.WriteString(fmt.Sprintf("idle = %s\n", strconv.Quote(cfg.Idle)))
	eb.WriteString("multi = true\n")
	eb.WriteString("map-peer-ips = true\n")
	eb.WriteString(fmt.Sprintf("peers = %s\n", strconv.Quote(peersPath)))

	return eb.String(), pb.String(), activeCount, nil
}

// SyncAll reconciles all Tsubasa inbounds in the database with running tsubasa-tun processes.
func (s *TsubasaService) SyncAll() error {
	bin := FindTsubasaBinary()
	if bin == "" {
		s.StopAll()
		return nil
	}

	db := database.GetDB()
	if db == nil {
		return nil
	}
	var inbounds []*model.Inbound
	if err := db.Model(&model.Inbound{}).Preload("ClientStats").Where("protocol = ?", model.Tsubasa).Find(&inbounds).Error; err != nil {
		return err
	}
	// Also attach ClientTraffic rows matched by Email across other inbounds (e.g. a Tsubasa client sharing
	// the same email & quota pool with a VLESS/VMess client), so quota/expiry enforcement stays accurate.
	missingEmails := map[string]bool{}
	for _, in := range inbounds {
		have := make(map[string]bool, len(in.ClientStats))
		for _, st := range in.ClientStats {
			have[st.Email] = true
		}
		if cfg, cerr := ParseTsubasaSettings(in.Settings, in.Id); cerr == nil {
			for _, c := range cfg.Clients {
				em := strings.TrimSpace(c.Email)
				if em != "" && !have[em] {
					missingEmails[em] = true
				}
			}
		}
	}
	if len(missingEmails) > 0 {
		emails := make([]string, 0, len(missingEmails))
		for em := range missingEmails {
			emails = append(emails, em)
		}
		var sharedStats []xray.ClientTraffic
		if err := db.Model(&xray.ClientTraffic{}).Where("email IN (?)", emails).Find(&sharedStats).Error; err == nil && len(sharedStats) > 0 {
			byEmail := make(map[string]xray.ClientTraffic, len(sharedStats))
			for _, st := range sharedStats {
				byEmail[st.Email] = st
			}
			for _, in := range inbounds {
				have := make(map[string]bool, len(in.ClientStats))
				for _, st := range in.ClientStats {
					have[st.Email] = true
				}
				if cfg, cerr := ParseTsubasaSettings(in.Settings, in.Id); cerr == nil {
					for _, c := range cfg.Clients {
						em := strings.TrimSpace(c.Email)
						if em != "" && !have[em] {
							if st, ok := byEmail[em]; ok {
								in.ClientStats = append(in.ClientStats, st)
								have[em] = true
							}
						}
					}
				}
			}
		}
	}

	cfgDir := tsubasaConfigDir()
	runDir := tsubasaRunDir()
	_ = os.MkdirAll(cfgDir, 0o700)
	_ = os.MkdirAll(runDir, 0o700)

	seen := make(map[int]bool, len(inbounds))

	tsubasaMgrMu.Lock()
	defer tsubasaMgrMu.Unlock()

	for _, in := range inbounds {
		seen[in.Id] = true
		existing := tsubasaInstances[in.Id]
		if !in.Enable {
			if existing != nil {
				stopTsubasaInstanceLocked(existing)
				delete(tsubasaInstances, in.Id)
			}
			continue
		}

		// Auto-repair legacy/colliding tunAddr or out-of-subnet client tunnelIp in DB so links and peers.toml stay aligned.
		origSettings := in.Settings
		if nerr := NormalizeTsubasaInboundSettings(in); nerr == nil && in.Settings != origSettings {
			if uerr := db.Model(&model.Inbound{}).Where("id = ?", in.Id).Update("settings", in.Settings).Error; uerr != nil {
				logger.Warningf("Tsubasa inbound %d auto-repair persist failed: %v", in.Id, uerr)
			} else {
				logger.Infof("Auto-repaired Tsubasa inbound %d settings (subnet/tunnelIp alignment)", in.Id)
			}
		}

		peersPath := filepath.Join(cfgDir, fmt.Sprintf("peers-%d.toml", in.Id))
		exitPath := filepath.Join(cfgDir, fmt.Sprintf("inbound-%d.toml", in.Id))
		sockPath := filepath.Join(runDir, fmt.Sprintf("inbound-%d.sock", in.Id))

		exitToml, peersToml, activeCount, err := buildTsubasaTOMLs(in, peersPath)
		if err != nil {
			logger.Warningf("Tsubasa inbound %d config error: %v", in.Id, err)
			setTsubasaLastError(err)
			if existing != nil {
				stopTsubasaInstanceLocked(existing)
				delete(tsubasaInstances, in.Id)
			}
			continue
		}
		if activeCount == 0 {
			if existing != nil {
				stopTsubasaInstanceLocked(existing)
				delete(tsubasaInstances, in.Id)
			}
			continue
		}

		eh := sha256.Sum256([]byte(exitToml))
		ph := sha256.Sum256([]byte(peersToml))
		exitHashStr := hex.EncodeToString(eh[:])
		peersHashStr := hex.EncodeToString(ph[:])

		if existing != nil && existing.running.Load() && existing.exitHash == exitHashStr {
			existing.tag = in.Tag
			if existing.peersHash == peersHashStr {
				continue
			}
			// Tsubasa 310.29+ supports zero-downtime peer hot-reload via SIGHUP:
			// write updated peers.toml and signal the running process without dropping other clients.
			if err := os.WriteFile(peersPath, []byte(peersToml), 0o600); err != nil {
				logger.Warningf("Tsubasa write peers %s failed: %v", peersPath, err)
				setTsubasaLastError(err)
				continue
			}
			if runtime.GOOS != "windows" && existing.cmd != nil && existing.cmd.Process != nil {
				if err := sendTsubasaReloadSignal(existing.cmd.Process); err == nil {
					existing.peersHash = peersHashStr
					logger.Infof("Hot-reloaded Tsubasa inbound %d peers via SIGHUP (active=%d)", in.Id, activeCount)
					setTsubasaLastError(nil)
					continue
				}
			}
		}

		if existing != nil {
			stopTsubasaInstanceLocked(existing)
			delete(tsubasaInstances, in.Id)
		}

		if err := os.WriteFile(peersPath, []byte(peersToml), 0o600); err != nil {
			logger.Warningf("Tsubasa write peers %s failed: %v", peersPath, err)
			setTsubasaLastError(err)
			continue
		}
		if err := os.WriteFile(exitPath, []byte(exitToml), 0o600); err != nil {
			logger.Warningf("Tsubasa write config %s failed: %v", exitPath, err)
			setTsubasaLastError(err)
			continue
		}

		portSpec := tsubasaUDPPortSpec(in)
		inst, err := startTsubasaInstance(bin, in.Id, in.Tag, portSpec, exitPath, sockPath, exitHashStr, peersHashStr)
		if err != nil {
			logger.Warningf("Tsubasa start inbound %d failed: %v", in.Id, err)
			setTsubasaLastError(err)
			continue
		}
		tsubasaInstances[in.Id] = inst
		setTsubasaLastError(nil)
	}

	// Stop removed inbounds
	for id, inst := range tsubasaInstances {
		if !seen[id] {
			stopTsubasaInstanceLocked(inst)
			delete(tsubasaInstances, id)
		}
	}

	return nil
}

// RestartAll forces a clean restart of all running Tsubasa inbound processes.
func (s *TsubasaService) RestartAll() error {
	s.StopAll()
	return s.SyncAll()
}

// StopAll stops all running Tsubasa inbound processes cleanly.
func (s *TsubasaService) StopAll() {
	tsubasaMgrMu.Lock()
	defer tsubasaMgrMu.Unlock()
	for id, inst := range tsubasaInstances {
		stopTsubasaInstanceLocked(inst)
		delete(tsubasaInstances, id)
	}
	tsubasaOnlineMu.Lock()
	tsubasaOnlineList = nil
	tsubasaOnlineMu.Unlock()
}

func startTsubasaInstance(bin string, inboundId int, tag, portSpec, exitPath, sockPath, exitHash, peersHash string) (*tsubasaInstance, error) {
	installTsubasaPortBypass(inboundId, portSpec)
	args := []string{"-config", exitPath}
	if runtime.GOOS != "windows" && sockPath != "" {
		_ = os.Remove(sockPath)
		args = append(args, "-admin-listen", "unix://"+sockPath)
	}
	cmd := exec.Command(bin, args...)
	if memEnv := tsubasaMemoryEnv(readHostTotalMemBytes()); len(memEnv) > 0 {
		cmd.Env = append(os.Environ(), memEnv...)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		removeTsubasaPortBypass(inboundId)
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		removeTsubasaPortBypass(inboundId)
		return nil, err
	}

	inst := &tsubasaInstance{
		inboundId: inboundId,
		tag:       tag,
		portSpec:  portSpec,
		exitHash:  exitHash,
		peersHash: peersHash,
		sockPath:  sockPath,
		cmd:       cmd,
		done:      make(chan struct{}),
	}
	inst.running.Store(true)

	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			logger.Infof("[tsubasa-%d] %s", inboundId, sc.Text())
		}
	}()
	go func() {
		err := cmd.Wait()
		inst.running.Store(false)
		close(inst.done)
		if err != nil {
			logger.Debugf("[tsubasa-%d] exited: %v", inboundId, err)
		}
	}()
	logger.Infof("Started Tsubasa inbound %d (%s) pid=%d", inboundId, tag, cmd.Process.Pid)
	return inst, nil
}

// readHostTotalMemBytes reads MemTotal from /proc/meminfo on Linux (0 if unavailable).
func readHostTotalMemBytes() uint64 {
	if runtime.GOOS != "linux" {
		return 0
	}
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, perr := strconv.ParseUint(fields[1], 10, 64); perr == nil {
					return kb * 1024
				}
			}
			break
		}
	}
	return 0
}

// tsubasaMemoryEnv returns Go runtime GC/memory-limit env vars sized to the host's RAM
// so tsubasa-tun never triggers Linux OOM-killer on low-memory (e.g. 512MB–1GB) VPSes.
func tsubasaMemoryEnv(totalMemBytes uint64) []string {
	if totalMemBytes == 0 {
		return nil
	}
	const mib = 1024 * 1024
	switch {
	case totalMemBytes <= 700*mib:
		return []string{"GOMEMLIMIT=48MiB", "GOGC=25"}
	case totalMemBytes <= 1300*mib:
		return []string{"GOMEMLIMIT=128MiB", "GOGC=50"}
	case totalMemBytes <= 2600*mib:
		return []string{"GOMEMLIMIT=256MiB", "GOGC=75"}
	default:
		return []string{"GOMEMLIMIT=512MiB"}
	}
}

func stopTsubasaInstanceLocked(inst *tsubasaInstance) {
	if inst == nil || inst.cmd == nil || inst.cmd.Process == nil {
		return
	}
	if inst.running.Load() {
		if runtime.GOOS == "windows" {
			_ = inst.cmd.Process.Kill()
		} else {
			_ = inst.cmd.Process.Signal(syscall.SIGTERM)
		}
		select {
		case <-inst.done:
		case <-time.After(5 * time.Second):
			_ = inst.cmd.Process.Kill()
			<-inst.done
		}
	}
	if inst.sockPath != "" {
		_ = os.Remove(inst.sockPath)
	}
	removeTsubasaPortBypass(inst.inboundId)
}

func tsubasaUDPPortSpec(in *model.Inbound) string {
	cfg, err := ParseTsubasaSettings(in.Settings, in.Id)
	if err == nil {
		pr := strings.TrimSpace(cfg.PortRange)
		if idx := strings.LastIndexByte(pr, ':'); idx >= 0 {
			pr = pr[idx+1:]
		}
		if pr != "" {
			return pr
		}
	}
	if in.Port > 0 {
		return strconv.Itoa(in.Port)
	}
	return ""
}

// installTsubasaPortBypass inserts a top-priority RETURN rule into nftables `inet hui_porthopping prerouting`
// (if present on the host) so Hysteria2 UDP port-hopping ranges (e.g. 16666-58888) never hijack Tsubasa ports.
func installTsubasaPortBypass(inboundId int, portSpec string) {
	if runtime.GOOS != "linux" || inboundId <= 0 || strings.TrimSpace(portSpec) == "" {
		return
	}
	nftBin, err := exec.LookPath("nft")
	if err != nil {
		return
	}
	if err := exec.Command(nftBin, "list", "chain", "inet", "hui_porthopping", "prerouting").Run(); err != nil {
		return
	}
	removeTsubasaPortBypass(inboundId)
	comment := fmt.Sprintf("tsubasa-bypass-%d", inboundId)
	if out, err := exec.Command(nftBin, "insert", "rule", "inet", "hui_porthopping", "prerouting",
		"udp", "dport", portSpec, "return", "comment", comment).CombinedOutput(); err != nil {
		logger.Warningf("Tsubasa nftables porthopping bypass for port %s failed: %v (%s)", portSpec, err, strings.TrimSpace(string(out)))
	} else {
		logger.Infof("Installed hui_porthopping bypass for Tsubasa inbound %d (udp dport %s)", inboundId, portSpec)
	}
}

func removeTsubasaPortBypass(inboundId int) {
	if runtime.GOOS != "linux" || inboundId <= 0 {
		return
	}
	nftBin, err := exec.LookPath("nft")
	if err != nil {
		return
	}
	out, err := exec.Command(nftBin, "-a", "list", "chain", "inet", "hui_porthopping", "prerouting").Output()
	if err != nil {
		return
	}
	marker := fmt.Sprintf(`comment "tsubasa-bypass-%d"`, inboundId)
	for _, line := range strings.Split(string(out), "\n") {
		if !strings.Contains(line, marker) {
			continue
		}
		idx := strings.LastIndex(line, "# handle ")
		if idx < 0 {
			continue
		}
		handle := strings.TrimSpace(line[idx+len("# handle "):])
		if handle != "" {
			_ = exec.Command(nftBin, "delete", "rule", "inet", "hui_porthopping", "prerouting", "handle", handle).Run()
		}
	}
}

// GetTraffic polls every running Tsubasa inbound's local admin socket for delta traffic
// (reset=1) and returns inbound traffics, client traffics, and currently online client emails.
func (s *TsubasaService) GetTraffic() ([]*xray.Traffic, []*xray.ClientTraffic, []string) {
	tsubasaMgrMu.Lock()
	snapshotInsts := make([]*tsubasaInstance, 0, len(tsubasaInstances))
	for _, inst := range tsubasaInstances {
		if inst.running.Load() && inst.sockPath != "" {
			snapshotInsts = append(snapshotInsts, inst)
		}
	}
	tsubasaMgrMu.Unlock()

	var (
		inboundTraffics []*xray.Traffic
		clientTraffics  []*xray.ClientTraffic
		onlineSet       = map[string]bool{}
	)

	for _, inst := range snapshotInsts {
		snap, err := fetchTsubasaSocketStats(inst.sockPath, true)
		if err != nil {
			logger.Debugf("Tsubasa stats poll inbound %d failed: %v", inst.inboundId, err)
			continue
		}
		if snap.TotalUp > 0 || snap.TotalDown > 0 {
			inboundTraffics = append(inboundTraffics, &xray.Traffic{
				IsInbound: true,
				Tag:       inst.tag,
				Up:        int64(snap.TotalUp),
				Down:      int64(snap.TotalDown),
			})
		}
		for _, peer := range snap.Peers {
			if peer.Name == "" || peer.Name == "_shared" {
				continue
			}
			if peer.Up > 0 || peer.Down > 0 {
				clientTraffics = append(clientTraffics, &xray.ClientTraffic{
					Email: peer.Name,
					Up:    int64(peer.Up),
					Down:  int64(peer.Down),
				})
			}
			if peer.Online {
				onlineSet[peer.Name] = true
			}
		}
	}

	onlineList := make([]string, 0, len(onlineSet))
	for email := range onlineSet {
		onlineList = append(onlineList, email)
	}

	tsubasaOnlineMu.Lock()
	tsubasaOnlineList = onlineList
	tsubasaOnlineMu.Unlock()

	return inboundTraffics, clientTraffics, onlineList
}

// GetOnlineClients returns the latest cached online client emails from Tsubasa inbounds.
func (s *TsubasaService) GetOnlineClients() []string {
	tsubasaOnlineMu.RLock()
	defer tsubasaOnlineMu.RUnlock()
	if len(tsubasaOnlineList) == 0 {
		return nil
	}
	out := make([]string, len(tsubasaOnlineList))
	copy(out, tsubasaOnlineList)
	return out
}

func fetchTsubasaSocketStats(sockPath string, reset bool) (*tsubasaTrafficSnapshot, error) {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", sockPath)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 2 * time.Second}
	url := "http://unix/stats"
	if reset {
		url += "?reset=1"
	}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var snap tsubasaTrafficSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		return nil, err
	}
	return &snap, nil
}
