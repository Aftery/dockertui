package model

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/aftery/dockertui/internal/dockerx"
)

// splitList splits a comma-separated field, trimming whitespace and dropping
// empty entries so "a, , b" behaves like "a, b".
func splitList(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// parsePorts parses "[host:]container[/proto]" entries. A single value is a
// container port with a random host port. Protocol defaults to tcp.
func parsePorts(raw string) ([]dockerx.PortMapping, error) {
	items := splitList(raw)
	if len(items) == 0 {
		return nil, nil
	}
	out := make([]dockerx.PortMapping, 0, len(items))
	for _, item := range items {
		m, err := parsePort(item)
		if err != nil {
			return nil, fmt.Errorf("端口: %w", err)
		}
		out = append(out, m)
	}
	return out, nil
}

func parsePort(raw string) (dockerx.PortMapping, error) {
	spec := raw
	protocol := "tcp"
	if before, after, found := strings.Cut(spec, "/"); found {
		spec = before
		protocol = strings.ToLower(strings.TrimSpace(after))
	}
	switch protocol {
	case "tcp", "udp", "sctp":
	default:
		return dockerx.PortMapping{}, fmt.Errorf("%q 的协议必须是 tcp/udp/sctp", raw)
	}

	parts := strings.Split(spec, ":")
	if len(parts) > 2 {
		return dockerx.PortMapping{}, fmt.Errorf("%q 格式错误（应为 [宿主端口:]容器端口[/协议]）", raw)
	}
	hostPort := ""
	containerPort := parts[0]
	if len(parts) == 2 {
		hostPort = parts[0]
		containerPort = parts[1]
	}
	if hostPort != "" {
		if err := validatePort(hostPort); err != nil {
			return dockerx.PortMapping{}, fmt.Errorf("%q 的宿主端口无效: %w", raw, err)
		}
	}
	if err := validatePort(containerPort); err != nil {
		return dockerx.PortMapping{}, fmt.Errorf("%q 的容器端口无效: %w", raw, err)
	}
	return dockerx.PortMapping{HostPort: hostPort, ContainerPort: containerPort, Protocol: protocol}, nil
}

func validatePort(raw string) error {
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("%q 不是数字", raw)
	}
	if n < 1 || n > 65535 {
		return fmt.Errorf("%q 超出 1-65535", raw)
	}
	return nil
}

// parseMounts parses "source:target[:ro|rw]" entries. Sources may be named
// volumes or host paths (including Windows drive paths); targets must be
// absolute Linux paths, which deliberately rejects Windows container targets.
func parseMounts(raw string) ([]dockerx.MountSpec, error) {
	items := splitList(raw)
	if len(items) == 0 {
		return nil, nil
	}
	out := make([]dockerx.MountSpec, 0, len(items))
	for _, item := range items {
		m, err := parseMount(item)
		if err != nil {
			return nil, fmt.Errorf("挂载: %w", err)
		}
		out = append(out, m)
	}
	return out, nil
}

func parseMount(raw string) (dockerx.MountSpec, error) {
	spec := raw
	readOnly := false
	if i := strings.LastIndex(spec, ":"); i >= 0 {
		switch spec[i+1:] {
		case "ro":
			readOnly = true
			spec = spec[:i]
		case "rw":
			spec = spec[:i]
		}
	}

	i := strings.LastIndex(spec, ":")
	if i < 0 {
		return dockerx.MountSpec{}, fmt.Errorf("%q 缺少 ':'（应为 源:目标[:ro|rw]）", raw)
	}
	source, target := spec[:i], spec[i+1:]
	if source == "" || target == "" {
		return dockerx.MountSpec{}, fmt.Errorf("%q 的源和目标不能为空", raw)
	}
	if !strings.HasPrefix(target, "/") {
		return dockerx.MountSpec{}, fmt.Errorf("%q 的目标必须是绝对路径（本版不支持 Windows 容器路径）", raw)
	}
	return dockerx.MountSpec{Source: source, Target: target, ReadOnly: readOnly}, nil
}

// parseEnv parses comma-separated KEY=VALUE entries. Values may be empty but
// keys may not.
func parseEnv(raw string) ([]string, error) {
	items := splitList(raw)
	if len(items) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		key, _, found := strings.Cut(item, "=")
		if !found || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("环境变量: %q 应为 KEY=VALUE", item)
		}
		out = append(out, item)
	}
	return out, nil
}

// parseRestart validates the restart policy, normalizing to lowercase. An
// empty value means "no", docker run's default.
func parseRestart(raw string) (string, error) {
	policy := strings.ToLower(strings.TrimSpace(raw))
	if policy == "" {
		return "no", nil
	}
	name, retries, hasRetries := strings.Cut(policy, ":")
	switch name {
	case "no", "always", "unless-stopped":
		if hasRetries {
			return "", fmt.Errorf("restart: %q 不支持重试次数", raw)
		}
		return name, nil
	case "on-failure":
		if !hasRetries {
			return "on-failure", nil
		}
		n, err := strconv.Atoi(retries)
		if err != nil || n < 0 {
			return "", fmt.Errorf("restart: %q 的重试次数必须是非负整数", raw)
		}
		return fmt.Sprintf("on-failure:%d", n), nil
	default:
		return "", fmt.Errorf("restart: 不支持 %q（可选 no / always / unless-stopped / on-failure[:N]）", raw)
	}
}

// parseEntrypoint splits the override on whitespace. Quotes are not
// interpreted; an empty value keeps the image default.
func parseEntrypoint(raw string) []string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	return fields
}
