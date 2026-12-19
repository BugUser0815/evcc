package charger

import (
	"testing"

	"github.com/evcc-io/evcc/util"
	"github.com/evcc-io/evcc/util/templates"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStopOnFullTemplates(t *testing.T) {
	for _, name := range []string{"efacec-qc45", "keba-modbus"} {
		t.Run(name, func(t *testing.T) {
			cfg := map[string]any{
				"template": name,
				"modbus":   "tcpip",
				"host":     "192.0.2.1",
				"port":     502,
			}
			inst, err := templates.RenderInstance(templates.Charger, cfg)
			require.NoError(t, err)
			assert.NotContains(t, inst.Other, "stoponfull")

			want := []string{"0012345600000000", "abcdef1200000000"}
			cfg["stoponfull"] = want
			inst, err = templates.RenderInstance(templates.Charger, cfg)
			require.NoError(t, err)
			var cc struct {
				StopOnFull []string
				Other      map[string]any `mapstructure:",remain"`
			}
			require.NoError(t, util.DecodeOther(inst.Other, &cc))
			assert.Equal(t, want, cc.StopOnFull)
		})
	}
}
