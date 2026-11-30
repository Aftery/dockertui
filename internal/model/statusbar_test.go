package model

import (
	"strings"
	"testing"
	"time"

	"github.com/aftery/dockertui/internal/config"
	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/ui"
	"github.com/stretchr/testify/assert"
)

// TestStatusBarAlwaysKeepsHints is the narrow-width regression test requested by
// QA: at every terminal width the status bar must remain a single line AND keep
// at least the minimal hint set, so the UI never loses discoverability.
func TestStatusBarAlwaysKeepsHints(t *testing.T) {
	cfg := config.Default()
	host := config.HostConfig{Name: "local", URL: "unix:///var/run/docker.sock"}
	fc := &fakeClient{
		endpoint:   host.URL,
		containers: sampleContainers(),
		images:     []dockerx.ImageSummary{{ShortID: "abc", RepoTags: []string{"redis:latest"}}},
	}
	m := NewApp(cfg, host, fc)
	m.view = viewContainers
	m.containers = sampleContainers()
	m.images = fc.images
	m.lastUpdated = time.Now()

	resources := []resourceKind{resContainers, resImages, resNetworks, resVolumes}
	for _, res := range resources {
		for width := 20; width <= 200; width++ {
			m.resource = res
			m.width = width
			m.height = 24

			bar := m.renderStatusBar()
			lines := strings.Split(strings.TrimRight(bar, "\n"), "\n")
			assert.Len(t, lines, 1, "status bar must be a single line at width %d (resource %v)", width, res)
			assert.LessOrEqual(t, ui.PlainWidth(lines[0]), width,
				"status bar must not exceed the terminal width %d (resource %v)", width, res)

			// At least one hint must survive: every hint set contains a ":" separator.
			assert.Contains(t, bar, ":", "status bar must keep hints at width %d (resource %v), got %q", width, res, bar)
		}
	}
}
