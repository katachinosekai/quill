// Package artifactreview launches isolated online reviews with an empty workspace.
package artifactreview

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	AreaDir  = "/workspace"
	WorkDir  = "/workspace/project"
	StateDir = "/home/quill"
)

// Workspace is created by New in a Quill-owned storage directory.
// State is the writable, isolated home exposed to the provider and its tools.
type Workspace struct {
	Root     string
	Area     string
	Checkout string
	State    string
}

// New creates an empty isolated workspace for a provider login or a single
// review request. The caller owns the returned directory.
func New(storage string) (Workspace, error) {
	if runtime.GOOS != "linux" {
		return Workspace{}, fmt.Errorf("isolated artifact review requires Linux")
	}
	if !filepath.IsAbs(storage) {
		return Workspace{}, fmt.Errorf("isolated storage must be an absolute path")
	}
	if err := os.MkdirAll(storage, 0o700); err != nil {
		return Workspace{}, err
	}
	storage, err := filepath.EvalSymlinks(storage)
	if err != nil {
		return Workspace{}, err
	}
	root, err := os.MkdirTemp(storage, "workspace-")
	if err != nil {
		return Workspace{}, err
	}
	w := workspaceAt(root)
	for _, dir := range []string{w.Checkout, w.State} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			_ = os.RemoveAll(w.Root)
			return Workspace{}, err
		}
	}
	for name, contents := range sandboxFiles {
		if err := os.WriteFile(filepath.Join(w.Root, name), []byte(contents), 0o600); err != nil {
			_ = os.RemoveAll(w.Root)
			return Workspace{}, err
		}
	}
	return w, nil
}

func workspaceAt(root string) Workspace {
	area := filepath.Join(root, "workspace")
	return Workspace{Root: root, Area: area, Checkout: filepath.Join(area, "project"), State: filepath.Join(root, "home")}
}

// Open reopens a previously created Quill workspace or provider profile.
func Open(root string) (Workspace, error) {
	w := workspaceAt(root)
	if err := w.validate(); err != nil {
		return Workspace{}, err
	}
	return w, nil
}

var sandboxFiles = map[string]string{
	"resolv.conf":   "nameserver 10.0.2.3\noptions timeout:3 attempts:2\n",
	"hosts":         "127.0.0.1 localhost\n::1 localhost\n",
	"nsswitch.conf": "passwd: files\ngroup: files\nhosts: files dns\n",
	"passwd":        "root:x:0:0:root:/root:/bin/sh\nquill:x:1000:1000:Quill:/home/quill:/bin/sh\n",
	"group":         "root:x:0:\nquill:x:1000:\n",
}

// pasta configures the tap in a new network namespace. Install the packet
// rules there before Bubblewrap enters its own user namespace and removes
// capabilities. The sandbox can use its own loopback and public destinations.
// The synthetic DNS address is forwarded by pasta to the host's resolver.
const networkSetup = `"$1" -f - <<'QUILL_NET'
table inet quill {
	chain output {
		type filter hook output priority filter; policy accept;
		oifname "lo" accept
		ip daddr 10.0.2.3 udp dport 53 accept
		ip daddr 10.0.2.3 tcp dport 53 accept
		ip daddr { 0.0.0.0/8, 10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16, 198.18.0.0/15, 224.0.0.0/3 } reject
		icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert, nd-router-solicit } accept
		ip6 daddr { ::/96, ::ffff:0:0/96, fc00::/7, fe80::/10, ff00::/8 } reject
	}
}
QUILL_NET
shift
exec "$@"`

func systemTool(name string) (string, error) {
	for _, root := range []string{"/usr/bin", "/usr/sbin", "/usr/local/bin", "/usr/local/sbin", "/bin", "/sbin"} {
		location := filepath.Join(root, name)
		if info, err := os.Stat(location); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return location, nil
		}
	}
	return "", fmt.Errorf("isolated artifact review requires %s in a system executable directory", name)
}

const ProviderTarget = "/opt/quill/bin/codex"

// Launch starts only the staged review provider. The caller owns the workspace
// and provider stage for the duration of the process.
func (w Workspace) Launch(provider string, args []string) (string, []string, error) {
	if err := w.validate(); err != nil {
		return "", nil, err
	}
	contents, err := os.ReadDir(w.Checkout)
	if err != nil || len(contents) != 0 {
		return "", nil, fmt.Errorf("artifact review requires an empty workspace")
	}
	area, err := os.ReadDir(w.Area)
	if err != nil || len(area) != 1 || area[0].Name() != filepath.Base(w.Checkout) {
		return "", nil, fmt.Errorf("artifact review requires an empty task area")
	}
	if info, err := os.Lstat(provider); err != nil || !info.Mode().IsRegular() {
		return "", nil, fmt.Errorf("artifact review requires a regular provider executable")
	}
	pasta, err := systemTool("pasta")
	if err != nil {
		return "", nil, err
	}
	bwrap, err := systemTool("bwrap")
	if err != nil {
		return "", nil, err
	}
	nft, err := systemTool("nft")
	if err != nil {
		return "", nil, err
	}
	argv := []string{
		"--config-net", "--no-map-gw", "--dns-forward", "10.0.2.3",
		"-t", "none", "-u", "none", "-T", "none", "-U", "none",
		"--", "/bin/sh", "-eu", "-c", networkSetup, "quill-network", nft, bwrap,
		"--unshare-all", "--share-net", "--unshare-user", "--disable-userns", "--uid", "1000", "--gid", "1000",
		"--cap-drop", "ALL", "--new-session", "--die-with-parent",
		"--hostname", "quill-artifact-review",
		"--ro-bind", "/usr", "/usr",
		"--symlink", "usr/bin", "/bin",
		"--symlink", "usr/sbin", "/sbin",
		"--symlink", "usr/lib", "/lib",
		"--symlink", "usr/lib64", "/lib64",
		"--ro-bind-try", "/etc/pki", "/etc/pki",
		"--ro-bind-try", "/etc/ssl", "/etc/ssl",
		"--ro-bind-try", "/etc/ld.so.cache", "/etc/ld.so.cache",
		"--ro-bind-try", "/etc/alternatives", "/etc/alternatives",
		"--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp",
		"--ro-bind", w.Area, AreaDir, "--bind", w.State, StateDir,
		"--chdir", WorkDir, "--clearenv",
		"--setenv", "HOME", StateDir,
		"--setenv", "PATH", "/opt/quill/bin:/usr/bin:/bin",
		"--setenv", "USER", "quill",
		"--setenv", "LOGNAME", "quill",
		"--setenv", "SHELL", "/bin/sh",
		"--setenv", "LANG", "C.UTF-8",
		"--setenv", "TERM", "dumb",
		"--setenv", "TMPDIR", "/tmp",
		"--setenv", "XDG_CONFIG_HOME", StateDir + "/.config",
		"--setenv", "XDG_CACHE_HOME", StateDir + "/.cache",
		"--setenv", "XDG_DATA_HOME", StateDir + "/.local/share",
		"--setenv", "XDG_STATE_HOME", StateDir + "/.local/state",
	}
	for _, name := range []string{"resolv.conf", "hosts", "nsswitch.conf", "passwd", "group"} {
		argv = append(argv, "--ro-bind", filepath.Join(w.Root, name), "/etc/"+name)
	}
	argv = append(argv, "--ro-bind", provider, ProviderTarget, "--", ProviderTarget)
	return pasta, append(argv, args...), nil
}

// LauncherEnv avoids inherited host environment and loader injection.
func LauncherEnv() []string {
	return []string{"PATH=/usr/bin:/usr/sbin:/bin:/sbin", "LANG=C.UTF-8", "HOME=/nonexistent"}
}

func (w Workspace) validate() error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("isolated artifact review requires Linux")
	}
	expected := workspaceAt(w.Root)
	if w != expected {
		return fmt.Errorf("invalid isolated workspace")
	}
	for _, root := range []string{w.Root} {
		if !filepath.IsAbs(root) || !strings.HasPrefix(filepath.Base(root), "workspace-") {
			return fmt.Errorf("invalid isolated workspace root")
		}
		for name := range sandboxFiles {
			if info, err := os.Lstat(filepath.Join(root, name)); err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("missing isolated configuration: %s", name)
			}
		}
	}
	for _, dir := range []string{w.Root, w.Area, w.Checkout, w.State} {
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("isolated directory is not private: %s", dir)
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || resolved != dir {
			return fmt.Errorf("isolated directory must be canonical: %s", dir)
		}
	}
	return nil
}
