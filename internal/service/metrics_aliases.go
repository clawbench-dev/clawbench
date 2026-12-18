package service

import "clawbench/internal/metricspusher"

// The system-metrics pusher lives in internal/metricspusher: it samples host
// resources and pushes them to whoever declared interest over WS.

type MetricsPusher = metricspusher.MetricsPusher

var (
	NewMetricsPusher   = metricspusher.NewMetricsPusher
	StartMetricsPusher = metricspusher.StartMetricsPusher
	StopMetricsPusher  = metricspusher.StopMetricsPusher
)
