package app

import (
	"path/filepath"
	"testing"

	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
)

func TestSchedulerFromLimits(t *testing.T) {
	got := schedulerFromLimits(core.Limits{MaxTasks: 3, MaxStreams: 64, MaxPacket: 1 << 20})
	if got.MaxConcurrent != 3 {
		t.Fatalf("MaxConcurrent = %d, want the caps MaxTasks 3", got.MaxConcurrent)
	}
	if got.MaxQueue != 0 || got.CPU != 0 || got.Mem != 0 {
		t.Fatalf("invented a limit caps does not state: %+v", got)
	}
}

// TestComputeSchedulerUsesCapsTaskLimit builds the manager the way the daemon
// does and checks that the caps task limit reaches its scheduler, so the
// advertised limit is the one that actually runs.
func TestComputeSchedulerUsesCapsTaskLimit(t *testing.T) {
	dir := t.TempDir()
	catalog, err := compute.LoadCatalog(filepath.Join(dir, "recipes.json"), dir, false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := compute.NewManagerConfig(catalog, &compute.Runner{}, filepath.Join(dir, "logs"), compute.Config{
		Scheduler: schedulerFromLimits(core.DefaultLimits()),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if got, want := m.Scheduler().Config().MaxConcurrent, core.DefaultLimits().MaxTasks; got != want {
		t.Fatalf("scheduler MaxConcurrent = %d, want the caps MaxTasks %d", got, want)
	}
}
