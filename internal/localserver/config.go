package localserver

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Config identifies an OpenAI-compatible server and the exact model it must serve.
// An empty Executable limits acquisition to a server that is already running.
type Config struct {
	URL, Model, APIKey, Executable string
	Args                           []string
}

type endpoint struct {
	Config
	modelsURL string
	address   string
	host      string
	port      string
}

// Validate checks the configuration without contacting or starting a server.
func Validate(cfg Config) error {
	_, err := parseConfig(cfg)
	return err
}

func parseConfig(cfg Config) (endpoint, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return endpoint{}, errors.New("a model ID is required")
	}
	if strings.ContainsFunc(cfg.APIKey, func(c rune) bool { return c < ' ' || c == 0x7f }) {
		return endpoint{}, errors.New("the server API key cannot contain control characters")
	}
	base, err := url.Parse(cfg.URL)
	if err != nil || base.Hostname() == "" || (base.Scheme != "http" && base.Scheme != "https") {
		return endpoint{}, errors.New("the server URL must be an absolute HTTP or HTTPS URL")
	}
	if base.User != nil || base.RawQuery != "" || base.ForceQuery || strings.Contains(cfg.URL, "#") {
		return endpoint{}, errors.New("the server URL cannot contain credentials, a query, or a fragment")
	}
	basePath := strings.TrimRight(base.Path, "/")
	escapedPath := strings.TrimRight(base.EscapedPath(), "/")
	if (basePath != "" && basePath != path.Clean(basePath)) || strings.Contains(basePath, "\\") ||
		strings.Contains(strings.ToLower(escapedPath), "%2f") {
		return endpoint{}, errors.New("the server URL requires a clean base path")
	}
	host := strings.ToLower(base.Hostname())
	port := base.Port()
	if port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return endpoint{}, errors.New("the server URL port must be between 1 and 65535")
		}
		port = strconv.FormatUint(number, 10)
	} else if strings.HasSuffix(base.Host, ":") {
		return endpoint{}, errors.New("the server URL contains an empty port")
	}
	ip, ipErr := netip.ParseAddr(host)
	if ipErr == nil {
		ip = ip.Unmap()
		host = ip.String()
	}
	if cfg.Executable != "" {
		if base.Scheme != "http" || port == "" || ipErr != nil || !ip.IsLoopback() || ip.Zone() != "" {
			return endpoint{}, errors.New("a managed server requires an HTTP URL with a literal loopback address and an explicit port")
		}
		switch base.EscapedPath() {
		case "", "/", "/v1", "/v1/":
		default:
			return endpoint{}, errors.New("the managed server URL path must be empty or /v1")
		}
		for _, arg := range cfg.Args {
			if conflictsWithBinding(arg) {
				return endpoint{}, errors.New("server arguments cannot override the managed host or port")
			}
		}
	} else if len(cfg.Args) != 0 {
		return endpoint{}, errors.New("server arguments require a server executable")
	}
	defaultPort := "80"
	if base.Scheme == "https" {
		defaultPort = "443"
	}
	if port == "" {
		port = defaultPort
	}
	address := net.JoinHostPort(host, port)
	base.Host = address
	if port == defaultPort {
		base.Host = strings.TrimSuffix(address, ":"+port)
	}
	if !strings.HasSuffix(basePath, "/v1") {
		basePath += "/v1"
		escapedPath += "/v1"
	}
	base.Path = basePath + "/models"
	base.RawPath = escapedPath + "/models"
	return endpoint{
		Config: Config{
			Model: cfg.Model, APIKey: cfg.APIKey, Executable: cfg.Executable,
			Args: slices.Clone(cfg.Args),
		},
		modelsURL: base.String(), address: address, host: host, port: port,
	}, nil
}

func conflictsWithBinding(arg string) bool {
	flag, _, _ := strings.Cut(arg, "=")
	switch flag {
	case "--", "--host", "--hostname", "--port", "--bind", "--bind-address", "--bind-port",
		"--listen", "--listen-address", "--listen-host", "--listen-port", "-host", "-port", "-h", "-H", "-p":
		return true
	}
	if port, short := strings.CutPrefix(flag, "-p"); short && len(port) > 0 && port[0] >= '0' && port[0] <= '9' {
		return true
	}
	if host, short := strings.CutPrefix(strings.ToLower(flag), "-h"); short {
		return host == "localhost" || strings.ContainsAny(host, ".:")
	}
	return false
}

func (e endpoint) matches(other endpoint) bool {
	return e.Model == other.Model && e.APIKey == other.APIKey && e.Executable == other.Executable &&
		slices.Equal(e.Args, other.Args)
}

func (e endpoint) checkPortAvailable() error {
	listener, err := net.Listen("tcp", e.address)
	if err != nil {
		return fmt.Errorf("cannot bind the local server to %s: %w", e.address, err)
	}
	return listener.Close()
}
