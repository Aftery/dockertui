package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/aftery/dockertui/internal/dockerx"
)

// FormatPorts converts port bindings into a concise human-readable list.
// IPv4/IPv6 wildcard duplicates (e.g. 0.0.0.0 and :: for the same port) are collapsed.
func FormatPorts(ports []dockerx.PortBinding) string {
	if len(ports) == 0 {
		return "-"
	}

	seen := make(map[string]struct{}, len(ports))
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		proto := p.Type
		if proto == "" {
			proto = "tcp"
		}

		var entry string
		if p.PublicPort > 0 {
			hostPrefix := ""
			if p.IP != "" && p.IP != "0.0.0.0" && p.IP != "::" {
				hostPrefix = p.IP + ":"
			}
			entry = fmt.Sprintf("%s%d->%d/%s", hostPrefix, p.PublicPort, p.PrivatePort, proto)
		} else {
			entry = fmt.Sprintf("%d/%s", p.PrivatePort, proto)
		}

		if _, dup := seen[entry]; dup {
			continue
		}
		seen[entry] = struct{}{}
		parts = append(parts, entry)
	}
	return strings.Join(parts, ", ")
}

// FormatRelativeTime renders t relative to now as a compact, human-readable
// Chinese label (e.g. "3分钟前", "2天前"). A zero t, or a t in the future, is
// reported as "-" / "刚刚" respectively so tables never show nonsensical ages.
func FormatRelativeTime(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	if now.IsZero() {
		now = time.Now()
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return "刚刚"
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d小时前", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%d天前", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%d个月前", int(d.Hours()/(24*30)))
	default:
		return fmt.Sprintf("%d年前", int(d.Hours()/(24*365)))
	}
}

// FormatDuration formats a duration into a compact terminal-friendly string.
func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// Truncate shortens s to at most limit runes, appending "..." when truncated.
func Truncate(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	if limit <= 3 {
		return string(runes[:limit])
	}
	return string(runes[:limit-3]) + "..."
}

// FormatBytes formats a byte count into human-readable IEC units (B/KiB/MiB/GiB/TiB).
func FormatBytes(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
		tib = 1024 * gib
	)
	switch {
	case b < kib:
		return fmt.Sprintf("%d B", b)
	case b < mib:
		return fmt.Sprintf("%.1f KiB", float64(b)/kib)
	case b < gib:
		return fmt.Sprintf("%.1f MiB", float64(b)/mib)
	case b < tib:
		return fmt.Sprintf("%.1f GiB", float64(b)/gib)
	default:
		return fmt.Sprintf("%.1f TiB", float64(b)/tib)
	}
}

// FormatPercent formats a percentage value with one decimal place.
func FormatPercent(p float64) string {
	if math.IsNaN(p) || math.IsInf(p, 0) || p < 0 {
		p = 0
	}
	return fmt.Sprintf("%.1f%%", p)
}
