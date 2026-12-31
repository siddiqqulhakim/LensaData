package catalog

import (
	"strings"
	"testing"
)

func TestFormatMissingMarketplaceAssetsWarning(t *testing.T) {
	msg := formatMissingMarketplaceAssetsWarning(
		"MORS Analytics",
		"GZ1MAZ8IT7S",
		[]string{
			"amman_edwh.details.sos_asset_current_status",
			"amman_edwh.details.sos_asset_history",
			"amman_edwh.mvp.aida_sensor_tag_config",
			"amman_edwh.mvp.feat_cc_refined_1h",
		},
		map[string]struct{}{"amman_edwh": {}},
	)
	for _, want := range []string{
		`"MORS Analytics" (GZ1MAZ8IT7S)`,
		"4 member asset(s)",
		"database(s) [amman_edwh]",
		"amman_edwh.details.sos_asset_current_status",
		"(+1 more)",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("warning %q missing expected substring %q", msg, want)
		}
	}
}
