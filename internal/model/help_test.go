package model

import (
	"testing"

	"github.com/aftery/dockertui/internal/ui"
	"github.com/stretchr/testify/assert"
)

// TestHelpDocumentsContextDependentRKey pins the three meanings of the `r`
// key: restart on the container tab, run on the Images tab, and retry on the
// daemon error page. Each meaning must be spelled out with its context.
func TestHelpDocumentsContextDependentRKey(t *testing.T) {
	km := ui.DefaultKeyMap(nil)
	view := helpOverlay{}.View(0, 0, km, ui.DefaultTheme(nil))

	assert.Contains(t, view, "容器列表：重启选中容器")
	assert.Contains(t, view, "镜像列表：运行选中镜像")
	assert.Contains(t, view, "错误页：重试连接探测")
}
