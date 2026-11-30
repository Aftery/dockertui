package model

import (
	"context"
	"fmt"
	"time"

	"github.com/aftery/dockertui/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

// diskUsageResultMsg reports a /system/df result.
type diskUsageResultMsg struct {
	hostGen uint64
	report  DiskUsageReport
	err     error
}

// lastDiskUsage holds the most recent successful disk usage report so views can
// stay size-accurate after a backfill.
func (m App) requestDiskUsage() (tea.Model, tea.Cmd) {
	return m, diskUsageCmdHost(m.client, m.hostGen)
}

func diskUsageCmdHost(cli interface{}, hostGen uint64) tea.Cmd {
	return func() tea.Msg {
		p, ok := cli.(diskUsageProvider)
		if !ok {
			return diskUsageResultMsg{hostGen: hostGen, err: fmt.Errorf("backend DiskUsage not available")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		report, err := p.DiskUsage(ctx)
		return diskUsageResultMsg{hostGen: hostGen, report: report, err: err}
	}
}

func (m App) handleDiskUsageResult(msg diskUsageResultMsg) (tea.Model, tea.Cmd) {
	if m.staleHostGen(msg.hostGen) {
		return m, nil
	}
	if msg.err != nil {
		return m.toastModel(toastError, fmt.Sprintf("获取磁盘用量失败: %v", msg.err))
	}

	report := msg.report
	m.diskUsage = &report
	m.backfillDiskUsage(report)

	text := fmt.Sprintf("磁盘: 镜像 %d 层 / 卷 %d，LayersSize %s",
		len(report.Images), len(report.Volumes), ui.FormatBytes(uint64(report.LayersSize)),
	)
	return m.toastModel(toastSuccess, text)
}

// backfillDiskUsage updates volume and image sizes from a /system/df report,
// matching volumes by name and images by ID.
func (m *App) backfillDiskUsage(report DiskUsageReport) {
	volByName := make(map[string]int64, len(report.Volumes))
	for _, v := range report.Volumes {
		if v.SizeBytes > 0 {
			volByName[v.Name] = v.SizeBytes
		}
	}
	for i := range m.volumes {
		if size, ok := volByName[m.volumes[i].Name]; ok {
			m.volumes[i].SizeBytes = size
		}
	}

	imgByID := make(map[string]int64, len(report.Images))
	for _, img := range report.Images {
		if img.Size > 0 {
			imgByID[img.ID] = img.Size
			if img.ShortID != "" {
				imgByID[img.ShortID] = img.Size
			}
		}
	}
	for i := range m.images {
		if size, ok := imgByID[m.images[i].ID]; ok {
			m.images[i].Size = size
		} else if size, ok := imgByID[m.images[i].ShortID]; ok {
			m.images[i].Size = size
		}
	}
}
