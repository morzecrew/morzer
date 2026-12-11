package domain_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// sync.authority holds one key per suite (RFC 0078 D1). Every installation
// before it wrote one bare minisign line, and reads back the same.

const authorityMinisign = "RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3"

var authorityMLDSA = "mldsa65:" + base64.StdEncoding.EncodeToString(make([]byte, domain.MLDSA65PublicKeySize))

func TestABareLineAuthorityIsOneMinisignKey(t *testing.T) {
	var fromJSON domain.SyncConfig
	require.NoError(t, json.Unmarshal([]byte(`{"authority":"`+authorityMinisign+`"}`), &fromJSON))
	var fromYAML domain.SyncConfig
	require.NoError(t, yaml.Unmarshal([]byte("authority: "+authorityMinisign+"\n"), &fromYAML))

	for _, got := range []domain.AuthorityKeys{fromJSON.Authority, fromYAML.Authority} {
		assert.Equal(t, domain.AuthorityKeys{authorityMinisign}, got)
		assert.Equal(t, authorityMinisign, got.Minisign())
		assert.Equal(t, domain.MinisignKeyID(authorityMinisign), got.KeyID())
		assert.Empty(t, got.PostQuantum())
		require.NoError(t, got.Check())
	}

	// Written back as the line it was, so the state reads as before.
	out, err := json.Marshal(fromJSON)
	require.NoError(t, err)
	assert.Contains(t, string(out), `"authority":"`+authorityMinisign+`"`)
	out, err = yaml.Marshal(fromYAML)
	require.NoError(t, err)
	assert.Contains(t, string(out), "authority: "+authorityMinisign+"\n")
}

func TestAPerSuiteAuthorityRoundTrips(t *testing.T) {
	keys := domain.AuthorityKeys{authorityMinisign, authorityMLDSA}
	require.NoError(t, keys.Check())
	assert.Equal(t, authorityMinisign, keys.Minisign())
	assert.Equal(t, []string{authorityMLDSA}, keys.PostQuantum())

	out, err := json.Marshal(domain.SyncConfig{Authority: keys})
	require.NoError(t, err)
	var fromJSON domain.SyncConfig
	require.NoError(t, json.Unmarshal(out, &fromJSON))
	assert.Equal(t, keys, fromJSON.Authority)

	out, err = yaml.Marshal(domain.SyncConfig{Authority: keys})
	require.NoError(t, err)
	assert.Contains(t, string(out), "authority:\n")
	var fromYAML domain.SyncConfig
	require.NoError(t, yaml.Unmarshal(out, &fromYAML))
	assert.Equal(t, keys, fromYAML.Authority)

	// The setting's form, comma-separated.
	assert.Equal(t, keys, domain.ParseAuthorityKeys(" "+keys.String()+", "))
	assert.Empty(t, domain.ParseAuthorityKeys(""))
}

func TestAnAuthorityNoMachineCanFollowIsRefused(t *testing.T) {
	for name, keys := range map[string]domain.AuthorityKeys{
		"a post-quantum key alone": {authorityMLDSA},
		"a blank key":              {"", authorityMLDSA},
		"two minisign keys":        {authorityMinisign, authorityMinisign},
		"two mldsa65 keys":         {authorityMinisign, authorityMLDSA, authorityMLDSA},
		"an mldsa87 key": {authorityMinisign,
			"mldsa87:" + base64.StdEncoding.EncodeToString(make([]byte, domain.MLDSA87PublicKeySize))},
	} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, keys.Check())
			inst := domain.Installation{
				SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
				Sync: domain.SyncConfig{Target: "file:///srv/state", Authority: keys},
			}
			err := inst.Validate()
			require.Error(t, err)
			assert.True(t, strings.Contains(err.Error(), "sync.authority"), err.Error())
		})
	}
}
