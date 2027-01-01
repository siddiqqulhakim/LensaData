package catalog

import (
	"strings"
	"testing"
)

func TestFormatMissingMarketplaceAssetsWarning(t *testing.T) {
	msg := formatMissingMarketplaceAssetsWarning(
		"Operations Analytics",
		"LISTING001",
		[]string{
			"analytics_dw.details.asset_current_status",
			"analytics_dw.details.asset_history",
			"analytics_dw.mvp.sensor_tag_config",
			"analytics_dw.mvp.feature_metrics_1h",
		},
		map[string]struct{}{"analytics_dw": {}},
	)
	for _, want := range []string{
		`"Operations Analytics" (LISTING001)`,
		"4 member asset(s)",
		"database(s) [analytics_dw]",
		"analytics_dw.details.asset_current_status",
		"(+1 more)",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("warning %q missing expected substring %q", msg, want)
		}
	}
}
