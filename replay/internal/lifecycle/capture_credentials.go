package lifecycle

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/zoumo/agent-sdk-go/internal/confighome"
	"github.com/zoumo/agent-sdk-go/replay/internal/corpus"
)

func captureCredentialScratch(fixtureDir, runID, provider string) string {
	return filepath.Join(ResourceRoot(fixtureDir), "official", runID, provider+"-credentials")
}

type fileCredentialSnapshot struct {
	Credentials corpus.FileCredentials
	Unavailable bool
}

func (c RecordContext) SaveOfficialFileCredentials(values corpus.FileCredentials, unavailable bool) error {
	if !unavailable && len(values.Values) == 0 && len(values.Headers) == 0 && len(values.PiModelAliases) == 0 {
		return nil
	}
	origin := c.execution.Artifact.OfficialOrigin
	if origin == nil {
		return errors.New("missing official origin for capture scan")
	}
	dir := captureCredentialScratch(c.FixtureDir(), origin.RunID, c.Fixture().AgentType)
	snapshot := fileCredentialSnapshot{Credentials: values, Unavailable: unavailable}
	if err := confighome.WriteJSON(dir, c.Connection()+".json", snapshot); err != nil {
		return errors.New("cannot save private capture scan values")
	}
	return nil
}

func (c RecordContext) OfficialFileCredentials() (corpus.FileCredentials, error) {
	origin := c.execution.Artifact.OfficialOrigin
	if origin == nil {
		return corpus.FileCredentials{}, nil
	}
	return officialFileCredentials(c.FixtureDir(), origin.RunID, c.Fixture().AgentType, origin.Connections)
}

func (r *OfficialRun) FileCredentials(connections []string) (corpus.FileCredentials, error) {
	return officialFileCredentials(r.FixtureDir, r.ID, r.Fixture.AgentType, connections)
}

func (r *OfficialRun) ClearFileCredentials() error {
	return os.RemoveAll(captureCredentialScratch(r.FixtureDir, r.ID, r.Fixture.AgentType))
}

func officialFileCredentials(fixtureDir, runID, provider string, connections []string) (corpus.FileCredentials, error) {
	dir := captureCredentialScratch(fixtureDir, runID, provider)
	var values corpus.FileCredentials
	for _, connection := range connections {
		var snapshot fileCredentialSnapshot
		if err := confighome.ReadPrivateJSON(dir, connection+".json", &snapshot); err != nil || snapshot.Unavailable {
			return corpus.FileCredentials{}, errors.New("cannot read private capture scan values")
		}
		values.Add(snapshot.Credentials)
	}
	return values, nil
}
