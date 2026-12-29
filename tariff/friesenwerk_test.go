package tariff

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/evcc-io/evcc/api"
	"github.com/evcc-io/evcc/util/templates"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFriesenWerkTemplate(t *testing.T) {
	tmpl, err := templates.ByName(templates.Tariff, "friesen-werk")
	require.NoError(t, err)
	_, token := tmpl.ParamByName("token")
	assert.True(t, token.IsMasked())
	assert.True(t, token.IsRequired())

	_, _, err = tmpl.RenderResult(templates.RenderModeUnitTest, map[string]any{"token": ""})
	require.ErrorContains(t, err, "token")

	cfg, err := templates.RenderInstance(templates.Tariff, map[string]any{
		"template": "friesen-werk",
		"token":    "test-key",
		"tax":      0,
		"average":  true,
	})
	require.NoError(t, err)
	assert.EqualValues(t, 0, cfg.Other["tax"])
	assert.Contains(t, cfg.Other["features"], "average")
}

func TestFriesenWerkForecast(t *testing.T) {
	cfg, err := templates.RenderInstance(templates.Tariff, map[string]any{
		"template": "friesen-werk",
		"token":    "test-key",
	})
	require.NoError(t, err)
	require.Equal(t, "custom", cfg.Type)
	assert.Equal(t, "15m", cfg.Other["interval"])
	assert.Contains(t, cfg.Other["features"], "cacheable")
	assert.NotContains(t, cfg.Other["features"], "average")
	assert.NotContains(t, cfg.Other, "charges")
	assert.NotContains(t, cfg.Other, "chargesZones")

	start := time.Now().UTC().Truncate(SlotDuration).Add(SlotDuration)
	prices := api.Rates{
		{Start: start, End: start.Add(SlotDuration), Value: 0.20},
		{Start: start.Add(SlotDuration), End: start.Add(2 * SlotDuration), Value: 0.1504},
		{Start: start.Add(2 * SlotDuration), End: start.Add(3 * SlotDuration), Value: -0.01},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(prices))
	}))
	defer server.Close()

	forecast, ok := cfg.Other["forecast"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "https://preis-api.friesen-werk.de/api/v1/prices/evcc", forecast["uri"])
	forecast["uri"] = server.URL

	tf, err := NewFromConfig(t.Context(), cfg.Type, cfg.Other)
	require.NoError(t, err)
	rates, err := tf.Rates()
	require.NoError(t, err)
	require.Len(t, rates, len(prices))
	for i, rate := range rates {
		assert.True(t, rate.Start.Equal(prices[i].Start))
		assert.True(t, rate.End.Equal(prices[i].End))
		assert.InDelta(t, prices[i].Value*1.19, rate.Value, 1e-9)
	}
}
