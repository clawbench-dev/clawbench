package service

import "clawbench/internal/uploadcleanup"

// The upload-retention worker lives in internal/uploadcleanup: it sweeps
// .clawbench/uploads against the rows that still reference a file. It reads the
// project registry and never touches a running session.

type UploadCleanupWorker = uploadcleanup.UploadCleanupWorker

var (
	NewUploadCleanupWorker   = uploadcleanup.NewUploadCleanupWorker
	StartUploadCleanupWorker = uploadcleanup.StartUploadCleanupWorker
	StopUploadCleanupWorker  = uploadcleanup.StopUploadCleanupWorker
	ReconfigureUploadCleanup = uploadcleanup.ReconfigureUploadCleanup
)
