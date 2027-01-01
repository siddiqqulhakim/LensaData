package jobs

import (
	"testing"
	"time"

	"github.com/riverqueue/river"
)

// River's client default JobTimeout is 1 minute; long-running ingestion jobs
// must override it or large Snowflake accounts fail with context deadline exceeded.
func TestIngestWorkerTimeoutsExceedRiverDefault(t *testing.T) {
	def := river.JobTimeoutDefault
	sf := (&SnowflakeIngestWorker{}).Timeout(&river.Job[SnowflakeIngestArgs]{})
	if sf <= def {
		t.Fatalf("SnowflakeIngestWorker timeout = %v, want > River default %v", sf, def)
	}
	if sf < 45*time.Minute {
		t.Fatalf("SnowflakeIngestWorker timeout = %v, want >= HTTP client timeout 45m", sf)
	}
	dbt := (&DbtUploadIngestWorker{}).Timeout(&river.Job[DbtUploadIngestArgs]{})
	if dbt <= def {
		t.Fatalf("DbtUploadIngestWorker timeout = %v, want > River default %v", dbt, def)
	}
	if dbt < 5*time.Minute {
		t.Fatalf("DbtUploadIngestWorker timeout = %v, want >= HTTP client timeout 5m", dbt)
	}
}
