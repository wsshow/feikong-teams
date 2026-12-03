package ssh

import (
	"context"
	"math"
	"strconv"
	"strings"

	domain "fkteams/internal/domain/remote"
)

func (s *browserFiles) systemMetrics(ctx context.Context, w domain.Workspace) *domain.SystemMetrics {
	result := &domain.SystemMetrics{}
	if raw, cut, err := s.observeCommand(ctx, w, "cat /proc/loadavg", 1024); err == nil && !cut {
		result.Load = parseLoad(strings.Fields(string(raw)))
	}
	if raw, cut, err := s.observeCommand(ctx, w, "LC_ALL=C free -b", 4096); err == nil && !cut {
		result.Memory = parseMemory(string(raw))
	}
	return result
}

func parseLoad(fields []string) *[3]float64 {
	var values [3]float64
	if len(fields) < len(values) {
		return nil
	}
	for i := range values {
		n, err := strconv.ParseFloat(fields[i], 64)
		if err != nil || n < 0 || math.IsInf(n, 0) || math.IsNaN(n) {
			return nil
		}
		values[i] = n
	}
	return &values
}

func parseMemory(raw string) *domain.MemoryUsage {
	for line := range strings.SplitSeq(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 7 && fields[0] == "Mem:" {
			total, e1 := strconv.ParseUint(fields[1], 10, 64)
			available, e2 := strconv.ParseUint(fields[6], 10, 64)
			if e1 == nil && e2 == nil && total > 0 && available <= total {
				return &domain.MemoryUsage{Total: total, Available: available}
			}
		}
	}
	return nil
}
