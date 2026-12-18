package service

import "clawbench/internal/ttsjob"

// In-flight TTS job bookkeeping lives in internal/ttsjob: a map of job id to
// channels, plus the on-disk cache eviction. No session state, no runtime.

type (
	TTSEvent = ttsjob.TTSEvent
	TTSJob   = ttsjob.TTSJob
)

var (
	RegisterTTSJob          = ttsjob.RegisterTTSJob
	RegisterStreamingTTSJob = ttsjob.RegisterStreamingTTSJob
	GetTTSJob               = ttsjob.GetTTSJob
	UnregisterTTSJob        = ttsjob.UnregisterTTSJob
	SendTTSEvent            = ttsjob.SendTTSEvent
	CloseTTSJobDone         = ttsjob.CloseTTSJobDone
	CancelTTSJob            = ttsjob.CancelTTSJob
	EvictTTSCache           = ttsjob.EvictTTSCache
)
