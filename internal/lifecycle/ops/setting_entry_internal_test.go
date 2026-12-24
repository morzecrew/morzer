package ops

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// What the console says a setting takes is what it takes (RFC 0087 rows 18 and 32).
func TestEverySettingSaysWhatItTakes(t *testing.T) {
	d := &Deps{}
	for name, s := range settings {
		t.Run(name, func(t *testing.T) {
			var inst domain.Installation
			e := s.entry(name, inst)
			assert.False(t, e.Set, "nothing is set in an empty installation")
			assert.Equal(t, e.Value, e.Default)
			read := s.Read(inst)
			assert.Equal(t, read == "true" || read == "false", e.Type == domain.ParamBool, "reads %q", read)
			assert.Equal(t, e.Type == domain.ParamEnum, len(e.Values) > 0)
			refused := func(raw string) { assert.Error(t, s.Apply(t.Context(), d, &inst, raw), "%q", raw) }
			switch e.Type {
			case domain.ParamEnum:
				assert.Contains(t, e.Values, read)
				for _, v := range e.Values {
					var inst domain.Installation
					require.NoError(t, s.Apply(t.Context(), d, &inst, v))
					assert.Equal(t, v, s.Read(inst))
					assert.Equal(t, v != read, s.entry(name, inst).Set)
				}
				refused("nonsense")
			case domain.ParamBool:
				refused("nonsense")
			case domain.ParamDuration:
				refused("12")
				require.NoError(t, s.Apply(t.Context(), d, &inst, "17m"))
				e := s.entry(name, inst)
				assert.True(t, e.Set)
				assert.Equal(t, read, e.Default, "what it is where it is not set")
				assert.NotEqual(t, e.Default, e.Value)
			case domain.ParamInt:
				refused("30m")
				require.NoError(t, s.Apply(t.Context(), d, &inst, "7"))
				assert.Equal(t, "7", s.entry(name, inst).Value)
				assert.True(t, s.entry(name, inst).Set)
			default:
				assert.Equal(t, domain.ParamString, e.Type)
			}
		})
	}
}

// A value equal to the default is still set here once it is recorded.
func TestASettingSetToItsDefaultIsSetHere(t *testing.T) {
	inst := domain.Installation{Sync: domain.SyncConfig{Interval: "15m0s"}}
	e := settings["sync.interval"].entry("sync.interval", inst)
	assert.Equal(t, e.Default, e.Value)
	assert.True(t, e.Set)
}

// No JSON output gains what only the console draws.
func TestASettingsJSONIsItsNameValueAndDescription(t *testing.T) {
	out, err := json.Marshal(settings["sync.allow_release"].entry("sync.allow_release", domain.Installation{}))
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(out, &fields))
	assert.Len(t, fields, 3)
	for _, f := range []string{"name", "value", "description"} {
		assert.Contains(t, fields, f)
	}
}
