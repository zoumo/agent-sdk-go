package pi

import (
	"github.com/zoumo/agent-sdk-go/internal/confighome"
	"github.com/zoumo/agent-sdk-go/internal/piconfig"
)

func PrepareIndependentConfigHome() (string, error) {
	return confighome.Prepare("pi-config-", piconfig.Import)
}
