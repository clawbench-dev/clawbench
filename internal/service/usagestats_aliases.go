package service

import (
	"context"

	"clawbench/internal/usagestats"
)

// The usage query layer (dimensions, metrics, aggregation) lives in
// internal/usagestats: it is pure SQL over the chat_metadata ledger and owns no
// session state. These aliases keep the service.Xxx names the stats plugin, the
// handlers and the tests already use.
type (
	UsageDim         = usagestats.UsageDim
	UsageScope       = usagestats.UsageScope
	UsageMetric      = usagestats.UsageMetric
	UsageParams      = usagestats.UsageParams
	UsageRow         = usagestats.UsageRow
	UsageTotals      = usagestats.UsageTotals
	UsageStatsResult = usagestats.UsageStatsResult
	UsageStatsError  = usagestats.UsageStatsError
)

const (
	DimModel   = usagestats.DimModel
	DimBackend = usagestats.DimBackend
	DimAgent   = usagestats.DimAgent
	DimProject = usagestats.DimProject

	ScopeAll     = usagestats.ScopeAll
	ScopeProject = usagestats.ScopeProject

	MetricInput    = usagestats.MetricInput
	MetricOutput   = usagestats.MetricOutput
	MetricTotal    = usagestats.MetricTotal
	MetricCost     = usagestats.MetricCost
	MetricCredit   = usagestats.MetricCredit
	MetricDuration = usagestats.MetricDuration

	maxRangeDays      = usagestats.MaxRangeDays
	usageTotalSumExpr = usagestats.TotalSumExpr
)

// UsageStats aggregates the usage ledger.
func UsageStats(ctx context.Context, p UsageParams) (*UsageStatsResult, error) {
	return usagestats.UsageStats(ctx, p)
}
