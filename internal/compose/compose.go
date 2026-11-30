// Package compose builds docker compose CLI invocations and parses their output.
//
// It contains only pure logic: project detection, argument construction and
// output parsing. The TUI layer owns execution and presentation.
package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	servicesTimeout = 10 * time.Second
	psTimeout       = 15 * time.Second
)

// candidateFiles lists the compose file names probed by Detect, in priority order.
var candidateFiles = []string{
	"compose.yaml",
	"compose.yml",
	"docker-compose.yaml",
	"docker-compose.yml",
}

// Project identifies a compose file and the directory containing it.
type Project struct {
	Dir  string // absolute directory of the compose file
	File string // absolute path to the compose file
}

// Detect locates the compose file for a project.
//
// An empty startDir means the current working directory. When override is
// empty, the four standard names are probed in order and the first regular
// file wins. A relative override is resolved against startDir. A missing or
// non-regular override is an error that names the offending path.
func Detect(startDir, override string) (Project, error) {
	if startDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return Project{}, fmt.Errorf("resolve working directory: %w", err)
		}
		startDir = wd
	}

	dir, err := filepath.Abs(startDir)
	if err != nil {
		return Project{}, fmt.Errorf("resolve start directory %q: %w", startDir, err)
	}

	if override != "" {
		return detectOverride(dir, override)
	}

	for _, name := range candidateFiles {
		file := filepath.Join(dir, name)
		info, err := os.Stat(file)
		switch {
		case err == nil && info.Mode().IsRegular():
			return Project{Dir: dir, File: file}, nil
		case err == nil:
			continue
		case errors.Is(err, fs.ErrNotExist):
			continue
		default:
			return Project{}, fmt.Errorf("stat compose file %q: %w", file, err)
		}
	}

	return Project{}, fmt.Errorf(
		"no compose file found in %s (looked for %s); set the compose_file config key to specify one",
		dir, strings.Join(candidateFiles, ", "))
}

func detectOverride(startDir, override string) (Project, error) {
	file := override
	if !filepath.IsAbs(file) {
		file = filepath.Join(startDir, file)
	}

	abs, err := filepath.Abs(file)
	if err != nil {
		return Project{}, fmt.Errorf("resolve compose file %q: %w", file, err)
	}

	info, err := os.Stat(abs)
	if err != nil {
		return Project{}, fmt.Errorf("compose file %q: %w", abs, err)
	}
	if !info.Mode().IsRegular() {
		return Project{}, fmt.Errorf("compose file %q is not a regular file", abs)
	}

	return Project{Dir: filepath.Dir(abs), File: abs}, nil
}

// Host is the Docker daemon target passed through to the compose plugin.
type Host struct {
	Endpoint string // empty lets the docker CLI resolve its default
	TLS      bool
	CACert   string
	Cert     string
	Key      string
}

// GlobalArgs returns the docker global flags for h, before the compose
// subcommand. They are empty for the local default daemon.
func GlobalArgs(h Host) []string {
	var args []string
	if h.Endpoint != "" {
		args = append(args, "--host", h.Endpoint)
	}
	if h.TLS {
		args = append(args, "--tlsverify")
		if h.CACert != "" {
			args = append(args, "--tlscacert", h.CACert)
		}
		if h.Cert != "" {
			args = append(args, "--tlscert", h.Cert)
		}
		if h.Key != "" {
			args = append(args, "--tlskey", h.Key)
		}
	}
	return args
}

func composeArgs(h Host, p Project, sub ...string) []string {
	args := GlobalArgs(h)
	args = append(args, "compose", "-f", p.File)
	return append(args, sub...)
}

// ServicesArgs returns the arguments for docker compose config --services.
func ServicesArgs(h Host, p Project) []string {
	return composeArgs(h, p, "config", "--services")
}

// PSArgs returns the arguments for docker compose ps --all --format json.
func PSArgs(h Host, p Project) []string {
	return composeArgs(h, p, "ps", "--all", "--format", "json")
}

// UpArgs returns the arguments for docker compose up -d.
func UpArgs(h Host, p Project) []string {
	return composeArgs(h, p, "up", "-d")
}

// DownArgs returns the arguments for docker compose down.
func DownArgs(h Host, p Project) []string {
	return composeArgs(h, p, "down")
}

// ServiceState is what a running project reports for one service.
type ServiceState struct {
	State string
	Image string
	Ports string
}

// Service is a service name merged with its optional runtime state.
// An empty State means the service has not been created yet.
type Service struct {
	Name  string
	State string
	Image string
	Ports string
}

// ParseServices parses docker compose config --services output.
// Lines are trimmed and blank lines are dropped.
func ParseServices(stdout string) []string {
	out := make([]string, 0)
	for _, line := range strings.Split(stdout, "\n") {
		if name := strings.TrimSpace(line); name != "" {
			out = append(out, name)
		}
	}
	return out
}

type publisher struct {
	TargetPort    int    `json:"TargetPort"`
	PublishedPort int    `json:"PublishedPort"`
	Protocol      string `json:"Protocol"`
}

type psEntry struct {
	Service    string      `json:"Service"`
	State      string      `json:"State"`
	Image      string      `json:"Image"`
	Publishers []publisher `json:"Publishers"`
}

// ParsePS parses docker compose ps --format json output.
//
// Compose versions emit either a JSON array or one JSON object per line
// (NDJSON); both are accepted. Duplicate containers for the same service are
// merged by state priority, keeping the first non-empty image and ports.
func ParsePS(stdout string) (map[string]ServiceState, error) {
	out := make(map[string]ServiceState)
	stdout = strings.TrimSpace(stdout)
	if stdout == "" {
		return out, nil
	}

	var entries []psEntry
	if err := json.Unmarshal([]byte(stdout), &entries); err == nil {
		for _, entry := range entries {
			addServiceState(out, entry)
		}
		return out, nil
	}

	dec := json.NewDecoder(strings.NewReader(stdout))
	for {
		var entry psEntry
		err := dec.Decode(&entry)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse docker compose ps output: %w", err)
		}
		addServiceState(out, entry)
	}
	return out, nil
}

func addServiceState(out map[string]ServiceState, entry psEntry) {
	if entry.Service == "" {
		return
	}

	state := ServiceState{
		State: entry.State,
		Image: entry.Image,
		Ports: formatPorts(entry.Publishers),
	}
	if existing, ok := out[entry.Service]; ok {
		state = mergeState(existing, state)
	}
	out[entry.Service] = state
}

// mergeState picks the highest-priority state and the first non-empty image
// and ports. Existing values come first in input order.
func mergeState(existing, candidate ServiceState) ServiceState {
	merged := existing
	if stateRank(candidate.State) < stateRank(existing.State) {
		merged.State = candidate.State
	}
	if merged.Image == "" {
		merged.Image = candidate.Image
	}
	if merged.Ports == "" {
		merged.Ports = candidate.Ports
	}
	return merged
}

// stateRanks orders container states for multi-container services.
// Unknown states rank last; ties keep the first entry seen.
var stateRanks = map[string]int{
	"running":    0,
	"restarting": 1,
	"paused":     2,
	"created":    3,
	"exited":     4,
	"dead":       5,
}

func stateRank(state string) int {
	if rank, ok := stateRanks[state]; ok {
		return rank
	}
	return len(stateRanks)
}

func formatPorts(publishers []publisher) string {
	parts := make([]string, 0, len(publishers))
	for _, p := range publishers {
		if p.TargetPort <= 0 && p.PublishedPort <= 0 {
			continue
		}
		protocol := p.Protocol
		if protocol == "" {
			protocol = "tcp"
		}
		if p.PublishedPort > 0 {
			parts = append(parts, fmt.Sprintf("%d->%d/%s", p.PublishedPort, p.TargetPort, protocol))
		} else {
			parts = append(parts, fmt.Sprintf("%d/%s", p.TargetPort, protocol))
		}
	}
	return strings.Join(parts, ", ")
}

// MergeServices joins service names with their runtime state in name order.
// Services missing from states are returned with empty fields, meaning they
// have not been created yet.
func MergeServices(names []string, states map[string]ServiceState) []Service {
	out := make([]Service, 0, len(names))
	for _, name := range names {
		service := Service{Name: name}
		if state, ok := states[name]; ok {
			service.State = state.State
			service.Image = state.Image
			service.Ports = state.Ports
		}
		out = append(out, service)
	}
	return out
}

// List returns the project's services merged with their container state.
//
// Failure to list service names is fatal. Failure to query container state
// (including unparseable output) is not: the names are still returned with an
// empty State so the UI can render them as not started.
func List(ctx context.Context, h Host, p Project) ([]Service, error) {
	stdout, err := runDocker(ctx, servicesTimeout, ServicesArgs(h, p)...)
	if err != nil {
		return nil, err
	}
	names := ParseServices(stdout)

	psStdout, psErr := runDocker(ctx, psTimeout, PSArgs(h, p)...)
	if psErr != nil {
		return MergeServices(names, nil), nil
	}

	states, err := ParsePS(psStdout)
	if err != nil {
		return MergeServices(names, nil), nil
	}
	return MergeServices(names, states), nil
}

func runDocker(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return stdout.String(), fmt.Errorf("未找到 docker CLI，请先安装 Docker: %w", err)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return stdout.String(), fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, msg)
		}
		return stdout.String(), fmt.Errorf("docker %s: %w", strings.Join(args, " "), err)
	}
	return stdout.String(), nil
}
