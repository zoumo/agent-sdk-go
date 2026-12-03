package catalog

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestCaseCatalogTiersIgnoreLegacyRequirements(t *testing.T) {
	source := fstest.MapFS{
		"index.json": {Data: []byte(`{"stories":["SDK-US-001"]}`)},
		"SDK-US-001.json": {Data: []byte(`{
			"id":"SDK-US-001",
			"cases":[
				{"id":"SDK-CASE-001","tier":"admission","required":false,"execution":{"mode":"live-selected-path"}},
				{"id":"SDK-CASE-002","tier":"capability","required":true,"execution":{"mode":"live-selected-path"}}
			]
		}`)},
		"bindings/codex.json": {Data: []byte(`{
			"provider":"codex",
			"cases":{"SDK-CASE-001":{"required":false},"SDK-CASE-002":{"required":true}}
		}`)},
	}
	cases, err := Cases(source, []string{"codex"})
	require.NoError(t, err)
	require.Len(t, cases, 2)
	require.Equal(t, "admission", cases[0].Tier)
	require.Equal(t, "capability", cases[1].Tier)
}

func TestCaseCatalogRequiresExplicitKnownProviderBindings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		binding string
		want    string
	}{
		{name: "inherits shared execution", binding: `"SDK-CASE-001":{}`},
		{name: "missing", want: "codex/SDK-CASE-001 has no provider binding"},
		{name: "null", binding: `"SDK-CASE-001":null`, want: "codex/SDK-CASE-001 has no provider binding"},
		{name: "unknown case", binding: `"SDK-CASE-999":{}`, want: "codex/SDK-CASE-999 binds an unknown case"},
		{name: "unknown mode", binding: `"SDK-CASE-001":{"execution":{"mode":"supported"}}`, want: "codex/SDK-CASE-001 has unknown binding mode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := fstest.MapFS{
				"index.json":          {Data: []byte(`{"stories":["SDK-US-001"]}`)},
				"SDK-US-001.json":     {Data: []byte(`{"id":"SDK-US-001","cases":[{"id":"SDK-CASE-001","tier":"admission","execution":{"mode":"live-selected-path"}}]}`)},
				"bindings/codex.json": {Data: []byte(`{"provider":"codex","cases":{` + tc.binding + `}}`)},
			}
			cases, err := Cases(source, []string{"codex"})
			if tc.want != "" {
				require.ErrorContains(t, err, tc.want)
				return
			}
			require.NoError(t, err)
			require.Equal(t, []Case{{
				ID: "SDK-CASE-001", Tier: "admission", Bindings: map[string]Binding{"codex": {Mode: "live-selected-path"}},
			}}, cases)
		})
	}
}
