package model

import (
	"strings"

	"github.com/aftery/dockertui/internal/dockerx"
	"github.com/aftery/dockertui/internal/ui"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// textInputState wraps a bubbles textinput so the model does not depend on the
// widget directly and every prompt (filter / pull) behaves identically.
type textInputState struct {
	input textinput.Model
}

func newTextInputState(placeholder, prompt string) textInputState {
	in := textinput.New()
	in.Prompt = prompt
	in.Placeholder = placeholder
	in.CharLimit = 256
	in.Width = 40
	return textInputState{input: in}
}

func (t *textInputState) setWidth(width int) {
	if width < 10 {
		width = 10
	}
	t.input.Width = width
}

// setCharLimit raises or lowers the number of runes the input accepts.
func (t *textInputState) setCharLimit(n int) {
	t.input.CharLimit = n
}

func (t *textInputState) focus() tea.Cmd {
	t.input.Focus()
	t.input.CursorEnd()
	return textinput.Blink
}

func (t *textInputState) blur() {
	t.input.Blur()
}

func (t *textInputState) value() string {
	return t.input.Value()
}

func (t *textInputState) setValue(v string) {
	t.input.SetValue(v)
	t.input.CursorEnd()
}

// clear empties the input without touching focus, so prompt edits can restart
// typing immediately (SetValue keeps the cursor at the end).
func (t *textInputState) clear() {
	t.input.SetValue("")
}

// reset empties the input and drops focus.
func (t *textInputState) reset() {
	t.input.SetValue("")
	t.input.Blur()
}

func (t *textInputState) update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	t.input, cmd = t.input.Update(msg)
	return cmd
}

func (t textInputState) View() string {
	return t.input.View()
}

// matchFilter reports whether any of fields contains filter, case-insensitively.
// An empty filter matches everything.
func matchFilter(filter string, fields ...string) bool {
	filter = strings.TrimSpace(strings.ToLower(filter))
	if filter == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), filter) {
			return true
		}
	}
	return false
}

// filteredContainers returns the containers matching the active filter.
// containers→name/image/state
func (m App) filteredContainers() []dockerx.ContainerSummary {
	out := make([]dockerx.ContainerSummary, 0, len(m.containers))
	for _, c := range m.containers {
		if matchFilter(m.filter, c.Name, c.Image, c.State) {
			out = append(out, c)
		}
	}
	return out
}

// filteredImages returns the images matching the active filter (repo tags).
func (m App) filteredImages() []dockerx.ImageSummary {
	out := make([]dockerx.ImageSummary, 0, len(m.images))
	for _, img := range m.images {
		fields := append([]string{img.ShortID}, img.RepoTags...)
		if matchFilter(m.filter, fields...) {
			out = append(out, img)
		}
	}
	return out
}

// filteredNetworks returns the networks matching the active filter (name/driver).
func (m App) filteredNetworks() []dockerx.NetworkSummary {
	out := make([]dockerx.NetworkSummary, 0, len(m.networks))
	for _, nw := range m.networks {
		if matchFilter(m.filter, nw.Name, nw.Driver) {
			out = append(out, nw)
		}
	}
	return out
}

// filteredVolumes returns the volumes matching the active filter
// (name/driver/mountpoint).
func (m App) filteredVolumes() []dockerx.VolumeSummary {
	out := make([]dockerx.VolumeSummary, 0, len(m.volumes))
	for _, vol := range m.volumes {
		if matchFilter(m.filter, vol.Name, vol.Driver, vol.Mountpoint) {
			out = append(out, vol)
		}
	}
	return out
}

// itemCount returns the number of rows visible on the active resource tab
// *after* filtering. Every cursor clamp and action uses this count so actions
// always target the filtered selection.
func (m App) itemCount() int {
	switch m.resource {
	case resImages:
		return len(m.filteredImages())
	case resNetworks:
		return len(m.filteredNetworks())
	case resVolumes:
		return len(m.filteredVolumes())
	default:
		return len(m.filteredContainers())
	}
}

// currentRows builds the display rows for the active resource tab.
func (m App) currentRows() ui.ResourceRows {
	switch m.resource {
	case resImages:
		return ui.ImageRows(m.filteredImages(), m.now())
	case resNetworks:
		return ui.NetworkRows(m.filteredNetworks())
	case resVolumes:
		return ui.VolumeRows(m.filteredVolumes())
	default:
		return ui.ContainerRows(m.filteredContainers(), m.now())
	}
}

// totalCount returns the unfiltered row count for the active resource.
func (m App) totalCount() int {
	switch m.resource {
	case resImages:
		return len(m.images)
	case resNetworks:
		return len(m.networks)
	case resVolumes:
		return len(m.volumes)
	default:
		return len(m.containers)
	}
}

func (m App) selectedContainer() (dockerx.ContainerSummary, bool) {
	list := m.filteredContainers()
	idx := m.cursor()
	if idx < 0 || idx >= len(list) {
		return dockerx.ContainerSummary{}, false
	}
	return list[idx], true
}

func (m App) selectedImage() (dockerx.ImageSummary, bool) {
	list := m.filteredImages()
	idx := m.cursor()
	if idx < 0 || idx >= len(list) {
		return dockerx.ImageSummary{}, false
	}
	return list[idx], true
}

func (m App) selectedNetwork() (dockerx.NetworkSummary, bool) {
	list := m.filteredNetworks()
	idx := m.cursor()
	if idx < 0 || idx >= len(list) {
		return dockerx.NetworkSummary{}, false
	}
	return list[idx], true
}

func (m App) selectedVolume() (dockerx.VolumeSummary, bool) {
	list := m.filteredVolumes()
	idx := m.cursor()
	if idx < 0 || idx >= len(list) {
		return dockerx.VolumeSummary{}, false
	}
	return list[idx], true
}
