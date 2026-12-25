package lifecycle

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/confighome"
)

func claudeCredentialScratch(fixtureDir, runID string) string {
	return filepath.Join(ResourceRoot(fixtureDir), "official", runID, "claude-credentials")
}

func (c RecordContext) SaveOfficialClaudeCredentials(values []string) error {
	if len(values) == 0 {
		return nil
	}
	origin := c.execution.Artifact.OfficialOrigin
	if origin == nil {
		return errors.New("missing official origin for Claude capture scan")
	}
	dir := claudeCredentialScratch(c.FixtureDir(), origin.RunID)
	if err := confighome.WriteJSON(dir, c.Connection()+".json", values); err != nil {
		return errors.New("cannot save private Claude capture scan values")
	}
	return nil
}

func (c RecordContext) OfficialClaudeCredentials() ([]string, error) {
	origin := c.execution.Artifact.OfficialOrigin
	if origin == nil {
		return nil, nil
	}
	return officialClaudeCredentials(c.FixtureDir(), origin.RunID, origin.Connections)
}

func (r *OfficialRun) ClaudeCredentials(connections []string) ([]string, error) {
	return officialClaudeCredentials(r.FixtureDir, r.ID, connections)
}

func (r *OfficialRun) ClearClaudeCredentials() error {
	return os.RemoveAll(claudeCredentialScratch(r.FixtureDir, r.ID))
}

func officialClaudeCredentials(fixtureDir, runID string, connections []string) ([]string, error) {
	dir := claudeCredentialScratch(fixtureDir, runID)
	var values []string
	for _, connection := range connections {
		var selected []string
		if err := confighome.ReadPrivateJSON(dir, connection+".json", &selected); err != nil {
			return nil, errors.New("cannot read private Claude capture scan values")
		}
		values = append(values, selected...)
	}
	return values, nil
}
