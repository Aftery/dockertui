// Command dockertui is a cross-platform terminal UI for managing Docker
// containers, images, networks, and volumes.
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/alecthomas/kong"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/aftery/dockertui/internal/config"
	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/model"
)

type cliArgs struct {
	Config string `short:"c" help:"Path to dockertui YAML config file."`
	Host   string `short:"H" help:"Host name from config, or a local socket URL override."`
}

func main() {
	var args cliArgs
	kong.Parse(&args,
		kong.Name("dockertui"),
		kong.Description("Terminal UI for managing Docker containers, images, networks, and volumes."),
	)

	cfg, err := config.Load(args.Config)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}

	manager, err := newHostManager(cfg, args.Host)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error initializing Docker host(s): %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = manager.Close() }()

	m := model.NewAppWithHosts(cfg, manager)
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error running dockertui: %v\n", err)
		os.Exit(1)
	}
}

// newHostManager builds the multi-host manager. A --host override that names a
// configured host simply changes the default; a direct local endpoint (for
// example unix:///run/docker.sock) is registered as an extra host so switching
// still works and the override is not silently dropped.
func newHostManager(cfg config.Config, override string) (*dockerx.HostManager, error) {
	override = strings.TrimSpace(override)
	if override != "" {
		if _, ok := cfg.HostByName(override); ok {
			cfg.DefaultHost = override
		} else {
			host, _, err := cfg.ResolveHost(override)
			if err != nil {
				return nil, err
			}
			cfg.Hosts = append(cfg.Hosts, host)
			cfg.DefaultHost = host.Name
		}
	}

	return dockerx.NewHostManager(dockerx.HostManagerOptions{Config: cfg})
}
