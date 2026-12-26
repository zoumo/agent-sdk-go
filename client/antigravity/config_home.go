package antigravity

import "github.com/zoumo/agent-sdk-go/internal/confighome"

func PrepareIndependentConfigHome() (string, error) {
	return confighome.Prepare("antigravity-home-", func(string) error { return nil })
}
