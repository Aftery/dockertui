package dockerx

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/go-connections/nat"
)

const defaultLogTail = "200"

// ListContainers returns Docker containers mapped into UI-friendly summaries.
func (c *sdkClient) ListContainers(ctx context.Context, all bool) ([]ContainerSummary, error) {
	raw, err := c.sdk.ContainerList(ctx, container.ListOptions{All: all})
	if err != nil {
		return nil, fmt.Errorf("list containers (%s): %w", c.endpoint, err)
	}

	out := make([]ContainerSummary, 0, len(raw))
	for _, item := range raw {
		out = append(out, mapContainerSummary(item))
	}
	return out, nil
}

// ContainerStart starts a stopped or created container.
func (c *sdkClient) ContainerStart(ctx context.Context, id string) error {
	if err := c.sdk.ContainerStart(ctx, id, container.StartOptions{}); err != nil {
		return fmt.Errorf("start container %s (%s): %w", id, c.endpoint, err)
	}
	return nil
}

// ContainerStop gracefully stops a running container using an optional timeout in seconds.
func (c *sdkClient) ContainerStop(ctx context.Context, id string, timeout *int) error {
	if err := c.sdk.ContainerStop(ctx, id, container.StopOptions{Timeout: timeout}); err != nil {
		return fmt.Errorf("stop container %s (%s): %w", id, c.endpoint, err)
	}
	return nil
}

// ContainerRestart restarts a container using an optional stop timeout in seconds.
func (c *sdkClient) ContainerRestart(ctx context.Context, id string, timeout *int) error {
	if err := c.sdk.ContainerRestart(ctx, id, container.StopOptions{Timeout: timeout}); err != nil {
		return fmt.Errorf("restart container %s (%s): %w", id, c.endpoint, err)
	}
	return nil
}

// ContainerRemove removes a container, optionally forcing removal if running.
func (c *sdkClient) ContainerRemove(ctx context.Context, id string, force bool) error {
	if err := c.sdk.ContainerRemove(ctx, id, container.RemoveOptions{Force: force}); err != nil {
		return fmt.Errorf("remove container %s (%s): %w", id, c.endpoint, err)
	}
	return nil
}

// ContainerInspect fetches detailed container metadata mapped to ContainerDetail.
func (c *sdkClient) ContainerInspect(ctx context.Context, id string) (ContainerDetail, error) {
	raw, err := c.sdk.ContainerInspect(ctx, id)
	if err != nil {
		return ContainerDetail{}, fmt.Errorf("inspect container %s (%s): %w", id, c.endpoint, err)
	}
	return mapContainerDetail(raw), nil
}

// ContainerCreate creates a container from an image without starting it.
// The Engine create endpoint only returns an ID, so the summary is completed
// with an inspect call to fill name/state/ports for the returned DTO.
func (c *sdkClient) ContainerCreate(ctx context.Context, opts ContainerCreateOptions) (ContainerSummary, error) {
	cfg := &container.Config{
		Image:      opts.ImageRef,
		Env:        opts.Env,
		Entrypoint: opts.Entrypoint,
	}
	hc := &container.HostConfig{
		RestartPolicy: parseRestartPolicy(opts.RestartPolicy),
	}
	if opts.Network != "" {
		hc.NetworkMode = container.NetworkMode(opts.Network)
	}
	for _, m := range opts.Mounts {
		bind := m.Source + ":" + m.Target
		if m.ReadOnly {
			bind += ":ro"
		}
		hc.Binds = append(hc.Binds, bind)
	}
	if len(opts.Ports) > 0 {
		cfg.ExposedPorts = nat.PortSet{}
		hc.PortBindings = nat.PortMap{}
		for _, p := range opts.Ports {
			port, err := nat.NewPort(protocolOrDefault(p.Protocol), p.ContainerPort)
			if err != nil {
				return ContainerSummary{}, fmt.Errorf("create container from image %s (%s): %w", opts.ImageRef, c.endpoint, err)
			}
			cfg.ExposedPorts[port] = struct{}{}
			hc.PortBindings[port] = append(hc.PortBindings[port], nat.PortBinding{HostPort: p.HostPort})
		}
	}

	resp, err := c.sdk.ContainerCreate(ctx,
		cfg,
		hc,
		nil,
		nil,
		opts.Name,
	)
	if err != nil {
		return ContainerSummary{}, fmt.Errorf("create container from image %s (%s): %w", opts.ImageRef, c.endpoint, err)
	}

	// Inspect gives the full summary (daemon-generated name, created state,
	// port bindings). If it fails, keep the identity from the create response
	// rather than losing the ID the caller needs in order to start the container.
	raw, err := c.sdk.ContainerInspect(ctx, resp.ID)
	if err != nil {
		return minimalContainerSummary(resp.ID, opts), nil
	}
	return mapInspectToSummary(resp.ID, raw, opts), nil
}

// protocolOrDefault maps an unset protocol to tcp.
func protocolOrDefault(protocol string) string {
	if protocol == "" {
		return "tcp"
	}
	return protocol
}

// parseRestartPolicy converts "on-failure:3" into the SDK shape. An empty
// value means "no", matching docker run's default.
func parseRestartPolicy(raw string) container.RestartPolicy {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return container.RestartPolicy{Name: container.RestartPolicyMode("no")}
	}
	name, maxRetries, found := strings.Cut(raw, ":")
	policy := container.RestartPolicy{Name: container.RestartPolicyMode(name)}
	if found {
		if n, err := strconv.Atoi(maxRetries); err == nil {
			policy.MaximumRetryCount = n
		}
	}
	return policy
}

// minimalContainerSummary builds a fallback summary from the create response
// alone, used when the follow-up inspect call fails.
func minimalContainerSummary(id string, opts ContainerCreateOptions) ContainerSummary {
	name := opts.Name
	if name == "" {
		name = truncateID(id)
	}
	return ContainerSummary{
		ID:      id,
		ShortID: truncateID(id),
		Name:    name,
		Image:   opts.ImageRef,
		State:   "created",
	}
}

// mapInspectToSummary converts an inspect response into the list-view DTO.
// Fields missing from the response fall back to the create request values so
// the caller always gets a usable row. createID is the ID returned by the
// create call and stays authoritative when the inspect body omits its own.
func mapInspectToSummary(createID string, raw container.InspectResponse, opts ContainerCreateOptions) ContainerSummary {
	summary := ContainerSummary{
		ID:      createID,
		ShortID: truncateID(createID),
		Image:   opts.ImageRef,
		State:   "created",
	}

	if raw.ContainerJSONBase != nil {
		if raw.ID != "" {
			summary.ID = raw.ID
			summary.ShortID = truncateID(raw.ID)
		}
		summary.Name = strings.TrimPrefix(raw.Name, "/")
		if raw.Image != "" {
			summary.Image = raw.Image
		}
		if raw.Created != "" {
			if ts, err := time.Parse(time.RFC3339Nano, raw.Created); err == nil {
				summary.Created = ts
			}
		}
		if raw.State != nil {
			summary.State = strings.ToLower(string(raw.State.Status))
			summary.Status = formatInspectStatus(raw.State)
		}
	}

	if summary.Name == "" {
		summary.Name = opts.Name
	}
	if summary.Name == "" {
		summary.Name = summary.ShortID
	}
	if raw.Config != nil && raw.Config.Image != "" {
		summary.Image = raw.Config.Image
	}
	if raw.NetworkSettings != nil {
		summary.Ports = mapPortMap(raw.NetworkSettings)
	}

	return summary
}

// ContainerLogs inspects the container to detect TTY mode and opens its log stream.
func (c *sdkClient) ContainerLogs(ctx context.Context, id string, opts LogOptions) (io.ReadCloser, bool, error) {
	info, err := c.sdk.ContainerInspect(ctx, id)
	if err != nil {
		return nil, false, fmt.Errorf("inspect container %s (%s): %w", id, c.endpoint, err)
	}
	isTTY := info.Config != nil && info.Config.Tty

	tail := opts.Tail
	if tail == "" {
		tail = defaultLogTail
	}

	rc, err := c.sdk.ContainerLogs(ctx, id, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     opts.Follow,
		Tail:       tail,
		Timestamps: opts.Timestamps,
	})
	if err != nil {
		return nil, false, fmt.Errorf("stream logs for container %s (%s): %w", id, c.endpoint, err)
	}
	return rc, isTTY, nil
}

// ContainerStats opens a container resource stats JSON stream.
func (c *sdkClient) ContainerStats(ctx context.Context, id string, stream bool) (io.ReadCloser, error) {
	resp, err := c.sdk.ContainerStats(ctx, id, stream)
	if err != nil {
		return nil, fmt.Errorf("stream stats for container %s (%s): %w", id, c.endpoint, err)
	}
	return resp.Body, nil
}

func truncateID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// shortID normalises a content-addressable ID ("sha256:abcd...") to the 12 hex
// character prefix the CLI displays. Container IDs have no algorithm prefix, so
// this is a superset of truncateID.
func shortID(id string) string {
	return truncateID(strings.TrimPrefix(id, "sha256:"))
}

func sortPorts(ports []PortBinding) {
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].PublicPort != ports[j].PublicPort {
			return ports[i].PublicPort < ports[j].PublicPort
		}
		if ports[i].PrivatePort != ports[j].PrivatePort {
			return ports[i].PrivatePort < ports[j].PrivatePort
		}
		if ports[i].IP != ports[j].IP {
			return ports[i].IP < ports[j].IP
		}
		return ports[i].Type < ports[j].Type
	})
}

func mapContainerSummary(item container.Summary) ContainerSummary {
	shortID := truncateID(item.ID)

	name := shortID
	if len(item.Names) > 0 {
		trimmed := make([]string, 0, len(item.Names))
		for _, n := range item.Names {
			n = strings.TrimPrefix(n, "/")
			if n != "" {
				trimmed = append(trimmed, n)
			}
		}
		if len(trimmed) > 0 {
			name = strings.Join(trimmed, ", ")
		}
	}

	ports := make([]PortBinding, 0, len(item.Ports))
	for _, p := range item.Ports {
		ports = append(ports, PortBinding{
			IP:          p.IP,
			PrivatePort: p.PrivatePort,
			PublicPort:  p.PublicPort,
			Type:        p.Type,
		})
	}
	sortPorts(ports)

	return ContainerSummary{
		ID:      item.ID,
		ShortID: shortID,
		Name:    name,
		Image:   item.Image,
		State:   strings.ToLower(item.State),
		Status:  item.Status,
		Ports:   ports,
		Created: time.Unix(item.Created, 0),
	}
}

func mapContainerDetail(raw container.InspectResponse) ContainerDetail {
	var detail ContainerDetail

	if raw.ContainerJSONBase != nil {
		detail.ID = raw.ID
		detail.ShortID = truncateID(raw.ID)
		detail.Name = strings.TrimPrefix(raw.Name, "/")
		if detail.Name == "" {
			detail.Name = detail.ShortID
		}
		detail.Image = raw.Image
		detail.Created = raw.Created
		detail.RestartCount = raw.RestartCount
		detail.Platform = raw.Platform

		if raw.State != nil {
			detail.State = strings.ToLower(string(raw.State.Status))
			detail.Status = formatInspectStatus(raw.State)
			detail.StartedAt = raw.State.StartedAt
		}
	}

	if raw.Config != nil {
		if raw.Config.Image != "" {
			detail.Image = raw.Config.Image
		}
		detail.Command = strings.Join(raw.Config.Cmd, " ")
		detail.Entrypoint = strings.Join(raw.Config.Entrypoint, " ")
		detail.WorkingDir = raw.Config.WorkingDir
		detail.TTY = raw.Config.Tty
		detail.Env = slices.Clone(raw.Config.Env)
		detail.Labels = maps.Clone(raw.Config.Labels)
	}

	if len(raw.Mounts) > 0 {
		detail.Mounts = make([]MountInfo, 0, len(raw.Mounts))
		for _, m := range raw.Mounts {
			detail.Mounts = append(detail.Mounts, MountInfo{
				Type:        string(m.Type),
				Source:      m.Source,
				Destination: m.Destination,
				Mode:        m.Mode,
				RW:          m.RW,
			})
		}
	}

	if raw.NetworkSettings != nil {
		detail.Ports = mapPortMap(raw.NetworkSettings)
		detail.IPAddress, detail.Networks = mapNetworkInfo(raw.NetworkSettings)
	}

	return detail
}

// formatInspectStatus renders a short status text, preferring the daemon's own
// human-readable description (e.g. "Up 19 minutes") when available.
func formatInspectStatus(st *container.State) string {
	if st == nil {
		return ""
	}
	status := strings.ToLower(string(st.Status))
	if st.Error != "" {
		if status == "" {
			return st.Error
		}
		return fmt.Sprintf("%s: %s", status, st.Error)
	}

	base := status
	switch {
	case st.Running:
		base = "up"
	case st.Paused:
		base = "paused"
	case st.Restarting:
		base = "restarting"
	case status == "exited":
		base = fmt.Sprintf("exited (%d)", st.ExitCode)
	case status == "created":
		base = "created"
	case st.Dead:
		base = "dead"
	}

	if st.Health != nil && st.Health.Status != "" {
		base = fmt.Sprintf("%s (%s)", base, strings.ToLower(string(st.Health.Status)))
	}

	// Append elapsed time so the detail view shows "up 19 minutes" style info
	// instead of only the bare state name.
	if startedAt, err := time.Parse(time.RFC3339Nano, st.StartedAt); err == nil && (st.Running || st.Paused) {
		if elapsed := time.Since(startedAt); elapsed > 0 {
			return fmt.Sprintf("%s %s", base, formatElapsed(elapsed))
		}
	}
	if finishedAt, err := time.Parse(time.RFC3339Nano, st.FinishedAt); err == nil && (status == "exited" || st.Dead) {
		if elapsed := time.Since(finishedAt); elapsed > 0 {
			return fmt.Sprintf("%s %s ago", base, formatElapsed(elapsed))
		}
	}
	return base
}

// formatElapsed renders a duration the way `docker ps` does (2 months, 12 days...).
func formatElapsed(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "Less than a minute"
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute")
	case d < 24*time.Hour:
		return plural(int(d.Hours()), "hour")
	case d < 30*24*time.Hour:
		return plural(int(d.Hours()/24), "day")
	case d < 365*24*time.Hour:
		return plural(int(d.Hours()/(24*30)), "month")
	default:
		return plural(int(d.Hours()/(24*365)), "year")
	}
}

func plural(n int, unit string) string {
	if n <= 0 {
		n = 1
	}
	if n == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

func mapPortMap(ns *container.NetworkSettings) []PortBinding {
	if len(ns.Ports) == 0 {
		return nil
	}
	ports := make([]PortBinding, 0, len(ns.Ports))
	for portKey, bindings := range ns.Ports {
		priv := uint16(portKey.Int())
		proto := portKey.Proto()
		if len(bindings) == 0 {
			ports = append(ports, PortBinding{
				PrivatePort: priv,
				Type:        proto,
			})
			continue
		}
		for _, b := range bindings {
			pub, _ := strconv.ParseUint(b.HostPort, 10, 16)
			ports = append(ports, PortBinding{
				IP:          b.HostIP,
				PrivatePort: priv,
				PublicPort:  uint16(pub),
				Type:        proto,
			})
		}
	}
	sortPorts(ports)
	return ports
}

func mapNetworkInfo(ns *container.NetworkSettings) (string, []string) {
	networks := make([]string, 0, len(ns.Networks))
	for name := range ns.Networks {
		networks = append(networks, name)
	}
	sort.Strings(networks)

	// NetworkSettings.IPAddress is deprecated (removed in Engine API v29);
	// the primary endpoint IP now lives in the per-network map.
	var ip string
	for _, name := range networks {
		if ep := ns.Networks[name]; ep != nil && ep.IPAddress != "" {
			ip = ep.IPAddress
			break
		}
	}
	return ip, networks
}
