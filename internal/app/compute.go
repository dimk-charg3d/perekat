package app

import (
	"github.com/charg3d/perekat/internal/compute"
	"github.com/charg3d/perekat/internal/core"
)

// schedulerFromLimits turns the capacities advertised in perekat.caps into the
// limits of the local compute scheduler. MaxTasks is the concurrent task limit,
// so it becomes MaxConcurrent; caps says nothing about queue length, CPU or
// memory shares, so those dimensions stay unbounded rather than invented.
func schedulerFromLimits(l core.Limits) compute.SchedulerConfig {
	return compute.SchedulerConfig{MaxConcurrent: l.MaxTasks}
}
